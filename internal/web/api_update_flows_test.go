package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"

	"modularnost/internal/docker"
	"modularnost/internal/store"
	"modularnost/internal/updates"
)

type updateFlowTransport http.HandlerFunc

func (f updateFlowTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer r.Body.Close()
	}
	rec := httptest.NewRecorder()
	f(rec, r)
	return rec.Result(), nil
}

type updateFlowCall struct {
	service, image string
}

func TestUpdateFlows(t *testing.T) {
	delay := panelUpdateDelay
	panelUpdateDelay = 0
	t.Cleanup(func() { panelUpdateDelay = delay })
	for _, key := range []string{"DOCKER_HOST", "DOCKER_API_VERSION", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH"} {
		t.Setenv(key, "")
	}

	const panel, agent, admin = "panel_panel", "panel_agent", "admin"
	const tag, version = "v0.10.0", "0.10.0"
	const panelRepo, agentRepo = "ghcr.io/modularnost/panel", "ghcr.io/modularnost/agent"
	const oldPanel, oldAgent = panelRepo + ":0.9.0", agentRepo + ":0.9.0"
	const newPanel, newAgent = panelRepo + ":" + version, agentRepo + ":" + version

	type step struct {
		call                  updateFlowCall
		source, status, actor string
	}
	agentUpdate := step{updateFlowCall{agent, newAgent}, "update", "success", admin}
	panelUpdate := step{updateFlowCall{panel, newPanel}, "update", "success", admin}
	agentRollback := step{updateFlowCall{agent, oldAgent}, "rollback", "success", admin}
	panelRollback := step{updateFlowCall{panel, oldPanel}, "rollback", "success", admin}
	agentFailed, panelFailed, compensatingRollback := agentUpdate, panelUpdate, agentRollback
	agentFailed.status = "failed"
	panelFailed.status = "failed"
	compensatingRollback.actor = "panel"

	for _, tc := range []struct {
		name, action, failService string
		wantStatus                int
		wantSteps                 []step
	}{
		{"apply success", "apply", "", http.StatusAccepted, []step{agentUpdate, panelUpdate}},
		{"agent update fails", "apply", agent, http.StatusBadGateway, []step{agentFailed}},
		{"panel update fails", "apply", panel, http.StatusAccepted, []step{agentUpdate, panelFailed, compensatingRollback}},
		{"rollback success", "rollback", "", http.StatusAccepted, []step{agentRollback, panelRollback}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				db, err := store.Open(filepath.Join(t.TempDir(), "panel.db"))
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				user, err := db.CreateUser(admin, "update-test-pass", store.RoleAdmin)
				if err != nil {
					t.Fatal(err)
				}
				token, _, err := db.CreateToken(user.ID, "test", "", 0)
				if err != nil {
					t.Fatal(err)
				}

				s := &Server{DB: db, AgentService: agent}
				images := map[string]string{panel: oldPanel, agent: oldAgent}
				body, wantImage := `{"version":"`+tag+`"}`, version
				var rollbackBackup string
				if tc.action == "rollback" {
					body, wantImage = "{}", oldPanel
					images[panel], images[agent] = newPanel, newAgent
					rollbackBackup, err = db.CreateUpdateBackup(tag)
					if err != nil {
						t.Fatal(err)
					}
					err = db.SavePanelUpdate(t.Context(), store.PanelUpdate{
						Version: tag, Service: panel, Image: newPanel, OriginalImage: oldPanel,
						AgentOriginalImage: oldAgent, Backup: rollbackBackup,
					})
					if err != nil {
						t.Fatal(err)
					}
				} else {
					s.Updates = checkedUpdateRelease(t, tag)
				}

				var calls []updateFlowCall
				resumePanel := make(chan struct{})
				daemon := updateFlowTransport(func(w http.ResponseWriter, r *http.Request) {
					path := strings.TrimPrefix(r.URL.Path, "/v1.51")
					w.Header().Set("Content-Type", "application/json")
					servicePath, isService := strings.CutPrefix(path, "/services/")
					service, action, _ := strings.Cut(servicePath, "/")
					switch {
					case r.Method == http.MethodGet && strings.HasPrefix(path, "/containers/") && strings.HasSuffix(path, "/json"):
						fmt.Fprintf(w, `{"Config":{"Labels":{"com.docker.swarm.service.name":%q}},"NetworkSettings":{}}`, panel)
					case r.Method == http.MethodGet && (path == "/distribution/"+newPanel+"/json" || path == "/distribution/"+newAgent+"/json" ||
						path == "/distribution/"+oldPanel+"/json" || path == "/distribution/"+oldAgent+"/json"):
						fmt.Fprint(w, "{}")
					case r.Method == http.MethodGet && isService && action == "" && images[service] != "":
						fmt.Fprintf(w, `{"ID":%q,"Version":{"Index":1},"Spec":{"Name":%q,"TaskTemplate":{"ContainerSpec":{"Image":%q}}}}`, service, service, images[service])
					case r.Method == http.MethodPost && isService && action == "update" && images[service] != "":
						var spec swarm.ServiceSpec
						if err := json.NewDecoder(r.Body).Decode(&spec); err != nil || spec.TaskTemplate.ContainerSpec == nil {
							t.Errorf("invalid Docker service update: %v", err)
							http.Error(w, "invalid service spec", http.StatusBadRequest)
							return
						}
						image := spec.TaskTemplate.ContainerSpec.Image
						calls = append(calls, updateFlowCall{service, image})
						if service == panel {
							<-resumePanel
						}
						if service == tc.failService {
							w.WriteHeader(http.StatusInternalServerError)
							fmt.Fprint(w, `{"message":"service update failed"}`)
							return
						}
						images[service] = image
						fmt.Fprint(w, "{}")
					default:
						t.Errorf("unexpected Docker request: %s %s", r.Method, r.URL.Path)
						http.NotFound(w, r)
					}
				})
				s.Docker, err = docker.New(client.WithAPIVersion("1.51"), client.WithHTTPClient(&http.Client{Transport: daemon}))
				if err != nil {
					t.Fatal(err)
				}
				defer s.Docker.Close()

				rec := httptest.NewRecorder()
				req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/updates/"+tc.action, strings.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set("Content-Type", "application/json")
				responded := make(chan struct{})
				go func() {
					s.Routes().ServeHTTP(rec, req)
					close(responded)
				}()
				synctest.Wait()
				select {
				case <-responded:
				default:
					t.Error("response waited for the panel service update")
				}
				close(resumePanel)
				synctest.Wait()
				if s.updating.Load() {
					t.Fatal("update never finished")
				}
				if rec.Code != tc.wantStatus {
					t.Fatalf("response = %d %s, want %d", rec.Code, rec.Body, tc.wantStatus)
				}
				var response map[string]any
				if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
					t.Fatal(err)
				}
				attempt, err := db.LastPanelUpdate(t.Context())
				if err != nil || attempt == nil || attempt.Version != tag || attempt.Failed != (tc.failService != "") ||
					attempt.OriginalImage != oldPanel || attempt.AgentOriginalImage != oldAgent || attempt.Backup == "" {
					t.Fatalf("last update = %+v, %v", attempt, err)
				}
				if tc.wantStatus == http.StatusAccepted {
					if response["image"] != wantImage || response["backup"] != attempt.Backup ||
						(tc.action == "apply" && response["version"] != tag) {
						t.Fatalf("unexpected accepted response: %v", response)
					}
				} else if errorCode(response) != "docker_error" {
					t.Fatalf("unexpected failure response: %v", response)
				}
				if tc.action == "rollback" && attempt.Backup != rollbackBackup {
					t.Fatalf("rollback backup = %q, want %q", attempt.Backup, rollbackBackup)
				}
				checkUpdateFlowBackup(t, attempt.Backup, token, user)

				events, err := db.RecentDeploys(len(tc.wantSteps)+1, 0)
				if err != nil || len(events) != len(tc.wantSteps) || len(calls) != len(tc.wantSteps) {
					t.Fatalf("Docker calls = %+v, deploy events = %+v, error = %v", calls, events, err)
				}
				slices.Reverse(events)
				for i, want := range tc.wantSteps {
					if calls[i] != want.call {
						t.Errorf("Docker call %d = %+v, want %+v", i, calls[i], want.call)
					}
					event := events[i]
					if event.ServiceName != want.call.service || event.Source != want.source ||
						event.Status != want.status || event.TriggeredBy != want.actor || !event.FinishedAt.Valid {
						t.Errorf("deploy event %d = %+v, want %+v", i, event, want)
					}
				}
			})
		})
	}
}

func checkedUpdateRelease(t *testing.T, tag string) *updates.Checker {
	t.Helper()
	transport := http.DefaultTransport
	defer func() { http.DefaultTransport = transport }()
	http.DefaultTransport = updateFlowTransport(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Host != "api.github.com" {
			t.Errorf("unexpected release feed request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `[{"tag_name":%q}]`, tag)
	})
	checker := updates.New("v0.9.0", true)
	if err := checker.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	return checker
}

func checkUpdateFlowBackup(t *testing.T, path, token string, want store.User) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if user, err := db.UserByToken(token); err != nil || user != want {
		t.Fatalf("backup user = %+v, %v, want %+v", user, err, want)
	}
	if events, err := db.RecentDeploys(1, 0); err != nil || len(events) != 0 {
		t.Fatalf("backup deploy events = %+v, %v, want none", events, err)
	}
}
