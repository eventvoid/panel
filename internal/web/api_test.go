package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"modularnost/internal/docker"
	"modularnost/internal/modules"
	"modularnost/internal/store"
)

func apiClient(t *testing.T) (*http.Client, string) {
	c, base, _ := apiServer(t)
	return c, base
}

func apiServer(t *testing.T) (*http.Client, string, *store.DB) {
	t.Helper()
	return apiServerWith(t, nil)
}

func apiServerWith(t *testing.T, tweak func(*Server)) (*http.Client, string, *store.DB) {
	t.Helper()
	db, err := store.Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.CreateUser("ann", "s3cret-pass", store.RoleViewer); err != nil {
		t.Fatal(err)
	}
	s := &Server{DB: db}
	if tweak != nil {
		tweak(s)
	}
	srv := httptest.NewServer(s.Routes())
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar}, srv.URL, db
}

func send(t *testing.T, c *http.Client, method, url, contentType, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

func errorCode(body map[string]any) string {
	e, _ := body["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

func TestAPISession(t *testing.T) {
	c, base := apiClient(t)
	const j = "application/json"

	if status, body := send(t, c, "GET", base+"/api/v1/me", "", ""); status != 401 || errorCode(body) != "unauthorized" {
		t.Fatalf("anonymous /me: %d %v", status, body)
	}
	if status, body := send(t, c, "POST", base+"/api/v1/auth/login", j, `{"username":"ann","password":"nope"}`); status != 401 || errorCode(body) != "invalid_credentials" {
		t.Fatalf("wrong password: %d %v", status, body)
	}
	status, body := send(t, c, "POST", base+"/api/v1/auth/login", j, `{"username":"ann","password":"s3cret-pass"}`)
	if status != 200 || body["username"] != "ann" || body["role"] != store.RoleViewer {
		t.Fatalf("login: %d %v", status, body)
	}
	if status, body := send(t, c, "GET", base+"/api/v1/me", "", ""); status != 200 || body["username"] != "ann" {
		t.Fatalf("/me after login: %d %v", status, body)
	}
	if status, _ := send(t, c, "POST", base+"/api/v1/auth/logout", j, `{}`); status != 204 {
		t.Fatalf("logout: %d", status)
	}
	if status, _ := send(t, c, "GET", base+"/api/v1/me", "", ""); status != 401 {
		t.Fatalf("/me after logout: %d", status)
	}
}

func TestAPISessionCookieAttributes(t *testing.T) {
	_, _, db := apiServer(t)
	proxies, err := ParseProxies("192.0.2.10")
	if err != nil {
		t.Fatal(err)
	}
	handler := (&Server{DB: db, TrustedProxies: proxies}).Routes()
	for _, tc := range []struct {
		name, url, peer, proto string
		secure                 bool
	}{
		{"direct HTTP", "http://panel", "192.0.2.20:1234", "", false},
		{"untrusted forwarding", "http://panel", "192.0.2.20:1234", "https", false},
		{"trusted HTTPS proxy", "http://panel", "192.0.2.10:1234", "https", true},
		{"trusted HTTP proxy", "http://panel", "192.0.2.10:1234", "http", false},
		{"direct TLS", "https://panel", "192.0.2.20:1234", "http", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var session *http.Cookie
			for _, step := range []struct {
				action, body string
				status       int
			}{
				{"login", `{"username":"ann","password":"s3cret-pass"}`, http.StatusOK},
				{"logout", `{}`, http.StatusNoContent},
			} {
				req := httptest.NewRequest("POST", tc.url+"/api/v1/auth/"+step.action, strings.NewReader(step.body))
				req.RemoteAddr = tc.peer
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Forwarded-Proto", tc.proto)
				req.Header.Set("X-Forwarded-For", "192.0.2.10")
				if session != nil {
					req.AddCookie(session)
				}
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				res := rec.Result()
				res.Body.Close()
				cookies := res.Cookies()
				if res.StatusCode != step.status || len(cookies) != 1 {
					t.Fatalf("%s: status %d, cookies %d", step.action, res.StatusCode, len(cookies))
				}
				c := cookies[0]
				if c.Name != sessionCookie || c.Path != "/" || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Secure != tc.secure {
					t.Errorf("%s: unexpected cookie attributes", step.action)
				}
				if step.action == "logout" && (c.Value != "" || c.MaxAge >= 0) {
					t.Error("logout must expire the session cookie")
				}
				session = c
			}
		})
	}
}

func TestAPIRefusesNonJSONWrites(t *testing.T) {
	c, base := apiClient(t)
	// What a hostile page can do with a form: no JSON content type.
	for _, ct := range []string{"", "application/x-www-form-urlencoded", "text/plain"} {
		status, body := send(t, c, "POST", base+"/api/v1/auth/login", ct, `{"username":"ann","password":"s3cret-pass"}`)
		if status != 415 || errorCode(body) != "unsupported_media_type" {
			t.Errorf("content type %q: %d %v", ct, status, body)
		}
	}
}

func TestAPIUnknownEndpointIsJSON(t *testing.T) {
	c, base := apiClient(t)
	if status, body := send(t, c, "GET", base+"/api/v1/nothing", "", ""); status != 404 || errorCode(body) != "not_found" {
		t.Fatalf("%d %v", status, body)
	}
}

func TestAPIServicesNeedSignIn(t *testing.T) {
	c, base := apiClient(t)
	for _, path := range []string{"/api/v1/services", "/api/v1/services/web"} {
		if status, body := send(t, c, "GET", base+path, "", ""); status != 401 || errorCode(body) != "unauthorized" {
			t.Errorf("%s: %d %v", path, status, body)
		}
	}
}

func TestToAPIService(t *testing.T) {
	sv := docker.Service{
		ID: "abc", Name: "web", Image: "nginx:1", Mode: "replicated",
		Running: 2, Desired: 2, Labels: map[string]string{"a": "b"},
	}
	list := toAPIService(sv, false)
	if !list.Healthy || list.Labels != nil {
		t.Errorf("list entry: %+v", list)
	}
	if detail := toAPIService(sv, true); detail.Labels["a"] != "b" {
		t.Errorf("detail lost its labels: %+v", detail)
	}
	sv.Running = 1
	if toAPIService(sv, false).Healthy {
		t.Error("1 of 2 replicas must not be healthy")
	}
}

// api/openapi.json is generated from the handlers and committed, so a change to
// the API shows up in review. Regenerate with UPDATE_OPENAPI=1 go test ./internal/web.
func TestOpenAPIIsCommitted(t *testing.T) {
	rec := httptest.NewRecorder()
	(&Server{}).Routes().ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/openapi.json", nil))
	if rec.Code != 200 {
		t.Fatalf("spec: %d", rec.Code)
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, rec.Body.Bytes(), "", "  "); err != nil {
		t.Fatal(err)
	}
	buf.WriteByte('\n')

	const path = "../../api/openapi.json"
	if os.Getenv("UPDATE_OPENAPI") != "" {
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n")), buf.Bytes()) {
		t.Fatal("api/openapi.json is out of date: UPDATE_OPENAPI=1 go test ./internal/web")
	}
}

func TestOpenAPIOperationAuthDescriptions(t *testing.T) {
	rec := httptest.NewRecorder()
	(&Server{}).Routes().ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/openapi.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("spec: %d", rec.Code)
	}
	var spec struct {
		Paths map[string]map[string]struct {
			OperationID string                `json:"operationId"`
			Description string                `json:"description"`
			Security    []map[string][]string `json:"security"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &spec); err != nil {
		t.Fatal(err)
	}
	if len(spec.Paths) == 0 {
		t.Fatal("spec has no paths")
	}

	descriptions := make(map[string]string)
	for path, ops := range spec.Paths {
		for method, op := range ops {
			descriptions[op.OperationID] = op.Description
			if len(op.Security) == 0 {
				if op.Description != "No sign-in required." {
					t.Errorf("%s %s: want public access description, got %q", method, path, op.Description)
				}
			} else if !strings.HasPrefix(op.Description, "Requires the ") {
				t.Errorf("%s %s: missing required role in description %q", method, path, op.Description)
			}
		}
	}
	for _, tc := range []struct{ operation, description string }{
		{"login", "No sign-in required."},
		{"logout", "No sign-in required."},
		{"stream-service-logs", "Requires the viewer role."},
		{"run-module-action", "Requires the viewer role.\n\nThe module can require a higher role for the page or action."},
		{"redeploy-service", "Requires the operator role."},
		{"create-token", "Requires the admin role."},
	} {
		if got := descriptions[tc.operation]; got != tc.description {
			t.Errorf("%s: description = %q, want %q", tc.operation, got, tc.description)
		}
	}
}

func signIn(t *testing.T, c *http.Client, base string) {
	t.Helper()
	status, body := send(t, c, "POST", base+"/api/v1/auth/login", "application/json", `{"username":"ann","password":"s3cret-pass"}`)
	if status != 200 {
		t.Fatalf("sign in: %d %v", status, body)
	}
}

func TestSummarizeStacks(t *testing.T) {
	svcs := []docker.Service{
		{Name: "web", Stack: "shop", Running: 2, Desired: 2},
		{Name: "db", Stack: "shop", Running: 0, Desired: 1},
		{Name: "api", Stack: "blog", Running: 1, Desired: 1},
		{Name: "loner", Running: 1, Desired: 1},
	}
	got := summarizeStacks(svcs)
	if len(got) != 2 || got[0].Name != "blog" || got[1].Name != "shop" {
		t.Fatalf("want blog and shop, sorted: %+v", got)
	}
	if !got[0].Healthy || got[1].Healthy {
		t.Errorf("one failing service makes the stack unhealthy: %+v", got)
	}
	if shop := got[1]; shop.ServiceCount != 2 || shop.Running != 2 || shop.Desired != 3 {
		t.Errorf("shop totals: %+v", shop)
	}
}

func TestAPIDeploys(t *testing.T) {
	c, base, db := apiServer(t)
	finish, _ := db.StartDeploy(store.DeployEvent{ServiceName: "web", Source: "ui", TriggeredBy: "ann"})
	finish("sha256:old", "sha256:new", nil)

	if status, _ := send(t, c, "GET", base+"/api/v1/deploys", "", ""); status != 401 {
		t.Fatalf("anonymous: %d", status)
	}
	signIn(t, c, base)

	resp, err := c.Get(base + "/api/v1/deploys")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var list []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || len(list) != 1 || list[0]["service"] != "web" || list[0]["status"] != "success" || list[0]["new_digest"] != "sha256:new" {
		t.Fatalf("%d %v", resp.StatusCode, list)
	}
	if status, body := send(t, c, "GET", base+"/api/v1/deploys?limit=0", "", ""); status != 422 {
		t.Fatalf("limit=0 should fail validation: %d %v", status, body)
	}
}

func TestAPIDeployCursor(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	viewer, err := db.CreateUser("ann", "viewer-password", store.RoleViewer)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := db.CreateToken(viewer.ID, "test-viewer", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	_, oldest := db.StartDeploy(store.DeployEvent{ServiceName: "web", StackName: "app", Source: "api"})
	_, stack := db.StartDeploy(store.DeployEvent{StackName: "app", Source: "api"})
	_, other := db.StartDeploy(store.DeployEvent{ServiceName: "worker", Source: "api"})
	_, cursor := db.StartDeploy(store.DeployEvent{ServiceName: "web", StackName: "app", Source: "api"})
	_, _ = db.StartDeploy(store.DeployEvent{ServiceName: "web", StackName: "app", Source: "api"})

	check := func(t *testing.T, handler http.Handler, path string, want []int64) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path+"?limit=2&before_id="+strconv.FormatInt(cursor, 10), nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
		}
		var list []apiDeploy
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		ids := make([]int64, 0, len(list))
		for _, deploy := range list {
			ids = append(ids, deploy.ID)
		}
		if !slices.Equal(ids, want) {
			t.Errorf("deploy IDs = %v, want %v", ids, want)
		}
	}
	t.Run("all deploys", func(t *testing.T) {
		check(t, (&Server{DB: db}).Routes(), "/api/v1/deploys", []int64{other, stack})
	})
	t.Run("service deploys", func(t *testing.T) {
		daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/_ping":
				w.Header().Set("API-Version", "1.51")
			case "/v1.51/services/svc1":
				_, _ = io.WriteString(w, `{"ID":"svc1","Spec":{"Name":"web","Labels":{"com.docker.stack.namespace":"app"},"TaskTemplate":{"ContainerSpec":{"Image":"alpine"}}}}`)
			case "/v1.51/tasks":
				_, _ = io.WriteString(w, `[]`)
			default:
				t.Errorf("unexpected Docker request: %s %s", r.Method, r.URL.Path)
				http.NotFound(w, r)
			}
		}))
		defer daemon.Close()
		t.Setenv("DOCKER_HOST", daemon.URL)
		t.Setenv("DOCKER_API_VERSION", "")
		t.Setenv("DOCKER_TLS_VERIFY", "")
		t.Setenv("DOCKER_CERT_PATH", "")
		dk, err := docker.New()
		if err != nil {
			t.Fatal(err)
		}
		defer dk.Close()
		check(t, (&Server{DB: db, Docker: dk}).Routes(), "/api/v1/services/svc1/deploys", []int64{stack, oldest})
	})
}

func TestAPIClusterRoutesAreGated(t *testing.T) {
	c, base := apiClient(t)
	for _, path := range []string{"/api/v1/stats", "/api/v1/nodes", "/api/v1/nodes/join"} {
		if status, _ := send(t, c, "GET", base+path, "", ""); status != 401 {
			t.Errorf("%s anonymous: %d", path, status)
		}
	}
	signIn(t, c, base)
	// ann is a viewer: the node list and join tokens are for admins.
	for _, path := range []string{"/api/v1/nodes", "/api/v1/nodes/join"} {
		if status, body := send(t, c, "GET", base+path, "", ""); status != 403 || errorCode(body) != "forbidden" {
			t.Errorf("%s as viewer: %d %v", path, status, body)
		}
	}
	if status, body := send(t, c, "GET", base+"/api/v1/nodes/join?role=owner", "", ""); status != 403 && status != 422 {
		t.Errorf("an unknown role must not reach Docker: %d %v", status, body)
	}
}

func TestToAPITaskStatsKeepsNodeErrors(t *testing.T) {
	got := toAPITaskStats([]docker.TaskStats{
		{Node: "n1", Service: "web", Slot: 1, CPU: 12.5, Mem: 100, MemLimit: 200},
		{Node: "n2", Err: "agent unreachable"},
	})
	if len(got) != 2 || got[0].CPU != 12.5 || got[0].MemLimit != 200 || got[1].Error != "agent unreachable" {
		t.Fatalf("%+v", got)
	}
}

type statsAgentStub struct {
	agentClient
	stats func(context.Context, string) ([]docker.TaskStats, error)
}

func (s statsAgentStub) Stats(ctx context.Context, service string) ([]docker.TaskStats, error) {
	return s.stats(ctx, service)
}

func TestStatsEndpointsKeepPartialMarker(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	user, err := db.CreateUser("ann", "s3cret-pass", store.RoleViewer)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := db.CreateToken(user.ID, "stats", store.RoleViewer, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	reg := modules.NewRegistry(nil, "secret", nil)
	reg.Pin(modules.Module{Name: "m", Approved: []string{"stats:read"}, Manifest: modules.Manifest{Permissions: []string{"stats:read"}}})
	const discoveryError = "agent discovery failed: DNS unavailable"
	s := &Server{DB: db, Modules: reg, Metrics: statsAgentStub{stats: func(_ context.Context, service string) ([]docker.TaskStats, error) {
		return []docker.TaskStats{
			{Node: "manager", Service: service, Slot: 1, Mem: 128},
			{Node: "tasks.panel_agent", Err: discoveryError, Partial: true},
		}, nil
	}}}
	handler := s.Routes()
	for _, tc := range []struct{ name, path, errorField string }{
		{"public", "/api/v1/stats", "error"},
		{"module", "/internal/stats", "err"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path+"?service=web", nil)
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("X-Panel-Module", "m")
			req.Header.Set("X-Panel-Token", reg.Token("m"))
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			var rows []map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &rows); w.Code != http.StatusOK || err != nil || len(rows) != 2 {
				t.Fatalf("stats response: %d %s", w.Code, w.Body)
			}
			_, hasPartial := rows[0]["partial"]
			if rows[0]["node"] != "manager" || rows[0]["service"] != "web" || rows[0]["mem"] != float64(128) || hasPartial {
				t.Errorf("local stats: %v", rows[0])
			}
			if rows[1]["node"] != "tasks.panel_agent" || rows[1][tc.errorField] != discoveryError || rows[1]["partial"] != true {
				t.Errorf("discovery failure: %v", rows[1])
			}
		})
	}
}

func TestAPIWebhooksAreAdminOnly(t *testing.T) {
	c, base, db := apiServer(t)
	if _, err := db.CreateUser("root", "root-pass-1", store.RoleAdmin); err != nil {
		t.Fatal(err)
	}

	if status, _ := send(t, c, "GET", base+"/api/v1/webhooks", "", ""); status != 401 {
		t.Fatalf("anonymous: %d", status)
	}
	signIn(t, c, base) // ann, a viewer
	if status, body := send(t, c, "GET", base+"/api/v1/webhooks", "", ""); status != 403 || errorCode(body) != "forbidden" {
		t.Fatalf("viewer: %d %v", status, body)
	}

	if status, body := send(t, c, "POST", base+"/api/v1/auth/login", "application/json", `{"username":"root","password":"root-pass-1"}`); status != 200 {
		t.Fatalf("admin sign in: %d %v", status, body)
	}
	status, created := send(t, c, "POST", base+"/api/v1/webhooks", "application/json", `{"action":"force_update","service":"web"}`)
	path, _ := created["path"].(string)
	id, _ := created["id"].(float64)
	token, ok := strings.CutPrefix(path, "/hook/")
	if status != 201 || !ok || token == "" || id == 0 {
		t.Fatalf("create webhook: status %d, valid path %v", status, ok && token != "")
	}
	hook, err := db.WebhookByToken(token)
	if err != nil || hook.ID != int64(id) {
		t.Fatalf("created webhook URL must resolve to its ID: %v", err)
	}
	resp, err := c.Get(base + "/api/v1/webhooks")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var list []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || len(list) != 1 || list[0]["action"] != "force_update" {
		t.Fatalf("list webhooks: status %d, count %d", resp.StatusCode, len(list))
	}
	if _, exposed := list[0]["path"]; exposed {
		t.Fatal("list must not return the webhook path")
	}
}

func TestToAPIModules(t *testing.T) {
	got := toAPIModules([]modules.Module{
		{Name: "metrics", Version: "0.1.0", Service: "metrics_module", Manifest: modules.Manifest{
			Contributions: []modules.Contribution{{Slot: modules.SlotNav, Title: "Metrics", Path: "/", Role: "viewer"}},
			Permissions:   []string{"stats:read"},
		}},
		{Name: "broken", Err: "connection refused"},
	})
	if len(got) != 2 || !got[0].OK || got[0].Contributions[0].Title != "Metrics" || got[0].Permissions[0] != "stats:read" {
		t.Fatalf("working module: %+v", got)
	}
	if got[1].OK || got[1].Error != "could not load the module manifest" || got[1].Contributions == nil || got[1].Permissions == nil {
		t.Fatalf("broken module must show a safe error and empty arrays: %+v", got[1])
	}
}

func TestToAPIModulesShowsLabelError(t *testing.T) {
	const reason = "panel.module.port must be a decimal port in the range 1–65535 without leading zeros"
	got := toAPIModules([]modules.Module{{
		Name: "broken", State: modules.StateError, Err: reason, LabelError: reason,
	}})
	if len(got) != 1 || got[0].OK || got[0].State != modules.StateError || got[0].Error != reason {
		t.Fatalf("invalid module label should show its reason: %+v", got)
	}
}

func TestAPIUsersAndTokensNeverExposeSecrets(t *testing.T) {
	c, base, db := apiServer(t)
	root, err := db.CreateUser("root", "root-pass-1", store.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	secret, _, err := db.CreateToken(root.ID, "ci", store.RoleOperator, 0)
	if err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/api/v1/users", "/api/v1/tokens"} {
		if status, _ := send(t, c, "GET", base+path, "", ""); status != 401 {
			t.Errorf("%s anonymous: %d", path, status)
		}
	}
	signIn(t, c, base) // ann, a viewer
	for _, path := range []string{"/api/v1/users", "/api/v1/tokens"} {
		if status, body := send(t, c, "GET", base+path, "", ""); status != 403 || errorCode(body) != "forbidden" {
			t.Errorf("%s as viewer: %d %v", path, status, body)
		}
	}

	if status, body := send(t, c, "POST", base+"/api/v1/auth/login", "application/json", `{"username":"root","password":"root-pass-1"}`); status != 200 {
		t.Fatalf("admin sign in: %d %v", status, body)
	}
	get := func(path string) string {
		t.Helper()
		resp, err := c.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %d %s", path, resp.StatusCode, b)
		}
		return string(b)
	}

	users := get("/api/v1/users")
	if !strings.Contains(users, `"ann"`) || !strings.Contains(users, `"root"`) || strings.Contains(users, "pass") {
		t.Errorf("users: %s", users)
	}
	tokens := get("/api/v1/tokens")
	if !strings.Contains(tokens, `"ci"`) || !strings.Contains(tokens, `"operator"`) {
		t.Errorf("tokens: %s", tokens)
	}
	if strings.Contains(tokens, secret) {
		t.Errorf("the token value must never be listed: %s", tokens)
	}
}

func TestAPIServiceActionsAreGated(t *testing.T) {
	c, base, db := apiServer(t)
	if _, err := db.CreateUser("root", "root-pass-1", store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	const j = "application/json"
	actions := []struct{ method, path, body string }{
		{"POST", "/api/v1/services/web/redeploy", `{}`},
		{"DELETE", "/api/v1/services/web", ``},
		{"GET", "/api/v1/services/web/traefik", ``},
		{"PUT", "/api/v1/services/web/traefik", `{"host":"","port":0,"entrypoint":"","cert_resolver":""}`},
	}
	for _, a := range actions {
		if status, _ := send(t, c, a.method, base+a.path, j, a.body); status != 401 {
			t.Errorf("%s %s anonymous: %d", a.method, a.path, status)
		}
	}
	signIn(t, c, base) // ann, a viewer
	for _, a := range actions {
		if status, body := send(t, c, a.method, base+a.path, j, a.body); status != 403 || errorCode(body) != "forbidden" {
			t.Errorf("%s %s as viewer: %d %v", a.method, a.path, status, body)
		}
	}
}

func TestAPITraefikRejectsLabelInjection(t *testing.T) {
	c, base, db := apiServer(t)
	if _, err := db.CreateUser("root", "root-pass-1", store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if status, body := send(t, c, "POST", base+"/api/v1/auth/login", "application/json", `{"username":"root","password":"root-pass-1"}`); status != 200 {
		t.Fatalf("sign in: %d %v", status, body)
	}
	// Both would end up inside a Traefik rule or a label value.
	for _, body := range []string{
		`{"host":"a` + "`" + `) || Host(` + "`" + `b","port":80,"entrypoint":"web","cert_resolver":""}`,
		`{"host":"a.example.com","port":70000,"entrypoint":"web","cert_resolver":""}`,
		`{"host":"a.example.com","port":80,"entrypoint":"web,admin","cert_resolver":""}`,
	} {
		if status, resp := send(t, c, "PUT", base+"/api/v1/services/web/traefik", "application/json", body); status != 422 {
			t.Errorf("%s -> %d %v", body, status, resp)
		}
	}
}

func TestAPIStackActionsAreGated(t *testing.T) {
	c, base := apiClient(t)
	const j = "application/json"
	actions := []struct{ method, path, body string }{
		{"PUT", "/api/v1/stacks/shop", `{"compose":"services: {}"}`},
		{"POST", "/api/v1/stacks/shop/redeploy", `{}`},
		{"DELETE", "/api/v1/stacks/shop", ``},
	}
	for _, a := range actions {
		if status, _ := send(t, c, a.method, base+a.path, j, a.body); status != 401 {
			t.Errorf("%s %s anonymous: %d", a.method, a.path, status)
		}
	}
	signIn(t, c, base) // ann, a viewer: not even a redeploy
	for _, a := range actions {
		if status, body := send(t, c, a.method, base+a.path, j, a.body); status != 403 || errorCode(body) != "forbidden" {
			t.Errorf("%s %s as viewer: %d %v", a.method, a.path, status, body)
		}
	}
}

func TestAPIStackDeployValidatesBeforeDocker(t *testing.T) {
	c, base, db := apiServer(t)
	if _, err := db.CreateUser("root", "root-pass-1", store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if status, _ := send(t, c, "POST", base+"/api/v1/auth/login", "application/json", `{"username":"root","password":"root-pass-1"}`); status != 200 {
		t.Fatal("sign in")
	}
	for name, tc := range map[string]struct{ path, body string }{
		"a name that is a flag":  {"/api/v1/stacks/-rf", `{"compose":"services: {}"}`},
		"a name with a slash":    {"/api/v1/stacks/a%2Fb", `{"compose":"services: {}"}`},
		"an empty compose file":  {"/api/v1/stacks/shop", `{"compose":"   "}`},
		"an invalid environment": {"/api/v1/stacks/shop", `{"compose":"services: {}","environment":"TAG"}`},
	} {
		if status, body := send(t, c, "PUT", base+tc.path, "application/json", tc.body); status != 422 {
			t.Errorf("%s: %d %v", name, status, body)
		}
	}
}

func TestAPIStackActionsAbortOnStackReadError(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "deployed")
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\n: > \"$DEPLOY_MARKER\"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("DEPLOY_MARKER", marker)
	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	admin, err := db.CreateUser("admin", "admin-password", store.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := db.CreateToken(admin.ID, "test-admin", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DROP TABLE stacks"); err != nil {
		t.Fatal(err)
	}
	handler := (&Server{DB: db}).Routes()

	for _, tc := range []struct{ name, method, path, body string }{
		{"deploy", http.MethodPut, "/api/v1/stacks/shop", `{"compose":"services: {}"}`},
		{"redeploy", http.MethodPost, "/api/v1/stacks/shop/redeploy", `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if rec.Code != http.StatusInternalServerError || errorCode(body) != "internal" {
				t.Errorf("response: %d %v", rec.Code, body)
			}
			if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("expected no Docker CLI invocation, marker stat: %v", err)
			}
			if events, err := db.RecentDeploys(10, 0); err != nil || len(events) != 0 {
				t.Errorf("expected no deploy history: %v %+v", err, events)
			}
		})
	}
}

func adminSession(t *testing.T) (*http.Client, string) {
	t.Helper()
	c, base, db := apiServer(t)
	if _, err := db.CreateUser("root", "root-pass-1", store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if status, body := send(t, c, "POST", base+"/api/v1/auth/login", "application/json", `{"username":"root","password":"root-pass-1"}`); status != 200 {
		t.Fatalf("admin sign in: %d %v", status, body)
	}
	return c, base
}

func TestAPIManagementIsAdminOnly(t *testing.T) {
	c, base := apiClient(t)
	const j = "application/json"
	actions := []struct{ method, path, body string }{
		{"POST", "/api/v1/webhooks", `{"action":"force_update","service":"web"}`},
		{"DELETE", "/api/v1/webhooks/1", ``},
		{"POST", "/api/v1/modules", `{"name":"m","image":"img"}`},
		{"DELETE", "/api/v1/modules/m", ``},
	}
	for _, a := range actions {
		if status, _ := send(t, c, a.method, base+a.path, j, a.body); status != 401 {
			t.Errorf("%s %s anonymous: %d", a.method, a.path, status)
		}
	}
	signIn(t, c, base)
	for _, a := range actions {
		if status, body := send(t, c, a.method, base+a.path, j, a.body); status != 403 || errorCode(body) != "forbidden" {
			t.Errorf("%s %s as viewer: %d %v", a.method, a.path, status, body)
		}
	}
}

func TestAPIWebhookLifecycle(t *testing.T) {
	c, base := adminSession(t)
	const j = "application/json"

	for name, body := range map[string]string{
		"force_update without a service": `{"action":"force_update"}`,
		"force_update with a stack":      `{"action":"force_update","service":"web","stack":"shop"}`,
		"stack_redeploy without a stack": `{"action":"stack_redeploy"}`,
		"an unknown action":              `{"action":"delete_everything","service":"web"}`,
	} {
		if status, resp := send(t, c, "POST", base+"/api/v1/webhooks", j, body); status != 422 {
			t.Errorf("%s: %d %v", name, status, resp)
		}
	}

	status, created := send(t, c, "POST", base+"/api/v1/webhooks", j, `{"action":"force_update","service":"web"}`)
	path, _ := created["path"].(string)
	if status != 201 || !strings.HasPrefix(path, "/hook/") || len(path) < 20 {
		t.Fatalf("create: %d %v", status, created)
	}
	id := int64(created["id"].(float64))

	url := base + "/api/v1/webhooks/" + strconv.FormatInt(id, 10)
	if status, _ := send(t, c, "DELETE", url, j, ""); status != 204 {
		t.Fatalf("delete: %d", status)
	}
	if status, body := send(t, c, "DELETE", url, j, ""); status != 404 || errorCode(body) != "not_found" {
		t.Fatalf("delete again: %d %v", status, body)
	}
}

func TestModuleInstallValidation(t *testing.T) {
	ok := moduleInstall{Name: "metrics", Image: "ghcr.io/x/m:1", Port: "8080", Env: []string{"A=1", "B_2=x=y"}}
	if err := ok.validate(); err != nil {
		t.Fatalf("a valid install is refused: %v", err)
	}
	for name, m := range map[string]moduleInstall{
		"a name with a slash":  {Name: "a/b", Image: "i"},
		"a name like a flag":   {Name: "-rf", Image: "i"},
		"no image":             {Name: "m", Image: "  "},
		"a port out of range":  {Name: "m", Image: "i", Port: "70000"},
		"a port that is text":  {Name: "m", Image: "i", Port: "http"},
		"a bad service name":   {Name: "m", Image: "i", Service: "a b"},
		"a bad network name":   {Name: "m", Image: "i", Network: "x/y"},
		"an env without a key": {Name: "m", Image: "i", Env: []string{"=1"}},
		"an env without =":     {Name: "m", Image: "i", Env: []string{"JUSTAKEY"}},
	} {
		if err := m.validate(); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
}

func TestCorePort(t *testing.T) {
	for addr, want := range map[string]string{":9000": "9000", "0.0.0.0:8081": "8081", "": "8080", "9000": "8080"} {
		if got := corePort(addr); got != want {
			t.Errorf("corePort(%q) = %q, want %q", addr, got, want)
		}
	}
}

func TestAPIModuleInstallValidatesBeforeDocker(t *testing.T) {
	c, base := adminSession(t)
	status, body := send(t, c, "POST", base+"/api/v1/modules", "application/json", `{"name":"a/b","image":"img"}`)
	if status != 422 || errorCode(body) != "invalid_input" {
		t.Fatalf("%d %v", status, body)
	}
}

func TestAPIUserLifecycle(t *testing.T) {
	c, base := adminSession(t)
	const j = "application/json"

	status, created := send(t, c, "POST", base+"/api/v1/users", j, `{"username":"bob","password":"bob-password","role":"operator"}`)
	if status != 201 || created["username"] != "bob" || created["role"] != "operator" {
		t.Fatalf("create: %d %v", status, created)
	}
	id := strconv.FormatInt(int64(created["id"].(float64)), 10)

	if status, body := send(t, c, "POST", base+"/api/v1/users", j, `{"username":"bob","password":"another-pass","role":"viewer"}`); status != 409 || errorCode(body) != "username_taken" {
		t.Errorf("duplicate: %d %v", status, body)
	}
	for name, body := range map[string]string{
		"a short password": `{"username":"x","password":"short","role":"viewer"}`,
		"an unknown role":  `{"username":"x","password":"long-enough-1","role":"root"}`,
		"an empty name":    `{"username":"","password":"long-enough-1","role":"viewer"}`,
	} {
		if status, resp := send(t, c, "POST", base+"/api/v1/users", j, body); status != 422 {
			t.Errorf("%s: %d %v", name, status, resp)
		}
	}

	if status, body := send(t, c, "PATCH", base+"/api/v1/users/"+id, j, `{}`); status != 422 {
		t.Errorf("an empty patch: %d %v", status, body)
	}
	status, patched := send(t, c, "PATCH", base+"/api/v1/users/"+id, j, `{"role":"viewer"}`)
	if status != 200 || patched["role"] != "viewer" {
		t.Fatalf("patch: %d %v", status, patched)
	}
	if status, _ := send(t, c, "PATCH", base+"/api/v1/users/99999", j, `{"role":"viewer"}`); status != 404 {
		t.Errorf("unknown user: %d", status)
	}
	if status, _ := send(t, c, "DELETE", base+"/api/v1/users/"+id, j, ""); status != 204 {
		t.Errorf("delete: %d", status)
	}
}

func TestAPIKeepsTheLastAdmin(t *testing.T) {
	c, base := adminSession(t)
	const j = "application/json"
	_, me := send(t, c, "GET", base+"/api/v1/me", "", "")
	id := strconv.FormatInt(int64(me["id"].(float64)), 10)

	if status, body := send(t, c, "DELETE", base+"/api/v1/users/"+id, j, ""); status != 409 || errorCode(body) != "last_admin" {
		t.Errorf("deleting the last admin: %d %v", status, body)
	}
	if status, body := send(t, c, "PATCH", base+"/api/v1/users/"+id, j, `{"role":"viewer"}`); status != 409 || errorCode(body) != "last_admin" {
		t.Errorf("demoting the last admin: %d %v", status, body)
	}
}

func TestPasswordChangeEndsSessionsButKeepsTokens(t *testing.T) {
	c, base, db := apiServer(t)
	const j = "application/json"
	root, err := db.CreateUser("root", "root-pass-1", store.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	ci, _, err := db.CreateToken(root.ID, "ci", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := send(t, c, "POST", base+"/api/v1/auth/login", j, `{"username":"root","password":"root-pass-1"}`); status != 200 {
		t.Fatal("sign in")
	}
	if status, _ := send(t, c, "GET", base+"/api/v1/me", "", ""); status != 200 {
		t.Fatal("session should work before the change")
	}

	id := strconv.FormatInt(root.ID, 10)
	if status, body := send(t, c, "PATCH", base+"/api/v1/users/"+id, j, `{"password":"new-password-1"}`); status != 200 {
		t.Fatalf("change: %d %v", status, body)
	}
	if status, _ := send(t, c, "GET", base+"/api/v1/me", "", ""); status != 401 {
		t.Errorf("the old session must be gone: %d", status)
	}

	req, _ := http.NewRequest("GET", base+"/api/v1/me", nil)
	req.Header.Set("Authorization", "Bearer "+ci)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Errorf("a named token belongs to CI and must survive: %d", resp.StatusCode)
	}
}

func TestAPITokenValueIsShownOnce(t *testing.T) {
	c, base, db := apiServer(t)
	const j = "application/json"
	root, err := db.CreateUser("root", "root-pass-1", store.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := send(t, c, "POST", base+"/api/v1/auth/login", j, `{"username":"root","password":"root-pass-1"}`); status != 200 {
		t.Fatal("sign in")
	}

	body := `{"user_id":` + strconv.FormatInt(root.ID, 10) + `,"name":"deploy","role":"operator","days":30}`
	status, created := send(t, c, "POST", base+"/api/v1/tokens", j, body)
	value, _ := created["token"].(string)
	if status != 201 || len(value) < 20 || created["expires_at"] == nil || created["id"] == nil {
		t.Fatalf("create: %d %v", status, created)
	}

	resp, err := c.Get(base + "/api/v1/tokens")
	if err != nil {
		t.Fatal(err)
	}
	listed, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(listed), value) {
		t.Error("the value must not appear in the list")
	}

	url := base + "/api/v1/tokens/" + strconv.FormatInt(int64(created["id"].(float64)), 10)
	if status, _ := send(t, c, "DELETE", url, j, ""); status != 204 {
		t.Errorf("revoke: %d", status)
	}
	if status, _ := send(t, c, "DELETE", url, j, ""); status != 404 {
		t.Errorf("revoke again: %d", status)
	}
	if status, _ := send(t, c, "POST", base+"/api/v1/tokens", j, `{"user_id":9999,"name":"x"}`); status != 422 {
		t.Errorf("a token for nobody: %d", status)
	}
	viewer, err := db.CreateUser("reader", "reader-pass-1", store.RoleViewer)
	if err != nil {
		t.Fatal(err)
	}
	body = `{"user_id":` + strconv.FormatInt(viewer.ID, 10) + `,"name":"deploy","role":"operator"}`
	if status, _ := send(t, c, "POST", base+"/api/v1/tokens", j, body); status != 422 {
		t.Errorf("a role above the token owner's role: %d", status)
	}
}

func TestAPICreatesSameNamedTokensWithTheirOwnIDs(t *testing.T) {
	c, base, db := apiServer(t)
	const j = "application/json"
	root, err := db.CreateUser("root", "root-pass-1", store.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := send(t, c, "POST", base+"/api/v1/auth/login", j, `{"username":"root","password":"root-pass-1"}`); status != 200 {
		t.Fatalf("sign in: %d", status)
	}

	body := `{"user_id":` + strconv.FormatInt(root.ID, 10) + `,"name":"deploy","role":"operator","days":30}`
	var created [8]apiTokenCreated
	t.Run("create concurrently", func(t *testing.T) {
		for i := range created {
			t.Run(strconv.Itoa(i), func(t *testing.T) {
				t.Parallel()
				status, res := send(t, c, "POST", base+"/api/v1/tokens", j, body)
				id, _ := res["id"].(float64)
				value, _ := res["token"].(string)
				if status != 201 || id == 0 || value == "" {
					t.Fatalf("create token: status %d, id %v", status, id)
				}
				created[i] = apiTokenCreated{ID: int64(id), Token: value}
			})
		}
	})
	if t.Failed() {
		return
	}

	for _, token := range created {
		url := base + "/api/v1/tokens/" + strconv.FormatInt(token.ID, 10)
		if status, _ := send(t, c, "DELETE", url, j, ""); status != 204 {
			t.Fatalf("revoke token %d: %d", token.ID, status)
		}
		if _, err := db.UserByToken(token.Token); !errors.Is(err, store.ErrNoUser) {
			t.Fatalf("revoking ID %d did not revoke its token: %v", token.ID, err)
		}
	}
}

func TestAPIUserWritesAreAdminOnly(t *testing.T) {
	c, base := apiClient(t)
	const j = "application/json"
	actions := []struct{ method, path, body string }{
		{"POST", "/api/v1/users", `{"username":"x","password":"long-enough-1","role":"viewer"}`},
		{"PATCH", "/api/v1/users/1", `{"role":"viewer"}`},
		{"DELETE", "/api/v1/users/1", ``},
		{"POST", "/api/v1/tokens", `{"user_id":1,"name":"x"}`},
		{"DELETE", "/api/v1/tokens/1", ``},
	}
	for _, a := range actions {
		if status, _ := send(t, c, a.method, base+a.path, j, a.body); status != 401 {
			t.Errorf("%s %s anonymous: %d", a.method, a.path, status)
		}
	}
	signIn(t, c, base)
	for _, a := range actions {
		if status, body := send(t, c, a.method, base+a.path, j, a.body); status != 403 || errorCode(body) != "forbidden" {
			t.Errorf("%s %s as viewer: %d %v", a.method, a.path, status, body)
		}
	}
}

func TestAPINodeActionsAreGated(t *testing.T) {
	c, base := apiClient(t)
	const j = "application/json"
	actions := []struct{ method, path, body string }{
		{"PUT", "/api/v1/nodes/n1/availability", `{"availability":"drain"}`},
		{"POST", "/api/v1/nodes/join/rotate", `{"role":"worker"}`},
	}
	for _, a := range actions {
		if status, _ := send(t, c, a.method, base+a.path, j, a.body); status != 401 {
			t.Errorf("%s %s anonymous: %d", a.method, a.path, status)
		}
	}
	signIn(t, c, base)
	for _, a := range actions {
		if status, body := send(t, c, a.method, base+a.path, j, a.body); status != 403 || errorCode(body) != "forbidden" {
			t.Errorf("%s %s as viewer: %d %v", a.method, a.path, status, body)
		}
	}
}

func TestAPINodeActionsValidateBeforeDocker(t *testing.T) {
	c, base := adminSession(t)
	for name, tc := range map[string]struct{ method, path, body string }{
		"an availability that does not exist": {"PUT", "/api/v1/nodes/n1/availability", `{"availability":"explode"}`},
		"a join role that does not exist":     {"POST", "/api/v1/nodes/join/rotate", `{"role":"owner"}`},
	} {
		if status, body := send(t, c, tc.method, base+tc.path, "application/json", tc.body); status != 422 {
			t.Errorf("%s: %d %v", name, status, body)
		}
	}
}

func TestAPILogRoutesNeedSignInAndValidateInput(t *testing.T) {
	c, base := apiClient(t)
	for _, path := range []string{"/api/v1/services/web/tasks", "/api/v1/services/web/logs"} {
		if status, body := send(t, c, "GET", base+path, "", ""); status != 401 || errorCode(body) != "unauthorized" {
			t.Errorf("%s anonymous: %d %v", path, status, body)
		}
	}

	signIn(t, c, base)
	// Rejected before the stream starts, so it is still an ordinary JSON error.
	for _, q := range []string{"tail=0", "tail=5001", "tail=many"} {
		if status, body := send(t, c, "GET", base+"/api/v1/services/web/logs?"+q, "", ""); status != 422 {
			t.Errorf("%s: %d %v", q, status, body)
		}
	}
}

func TestToAPITasks(t *testing.T) {
	got := toAPITasks([]docker.Task{{ID: "t1", Slot: 2, State: "running"}})
	if len(got) != 1 || got[0].ID != "t1" || got[0].Slot != 2 || got[0].State != "running" {
		t.Fatalf("%+v", got)
	}
	if empty := toAPITasks(nil); empty == nil {
		t.Error("no replicas must be an empty list, not null")
	}
}

func TestAPIUpdatesAreAdminOnly(t *testing.T) {
	c, base, db := apiServer(t)
	const j = "application/json"
	if status, _ := send(t, c, "GET", base+"/api/v1/updates", "", ""); status != 401 {
		t.Errorf("anonymous: %d", status)
	}
	signIn(t, c, base) // ann, a viewer
	for _, m := range []string{"GET", "POST"} {
		path := "/api/v1/updates"
		if m == "POST" {
			path += "/check"
		}
		if status, _ := send(t, c, m, base+path, j, ""); status != 403 {
			t.Errorf("%s %s as a viewer: %d", m, path, status)
		}
	}

	if _, err := db.CreateUser("root", "root-pass-1", store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if status, _ := send(t, c, "POST", base+"/api/v1/auth/login", j, `{"username":"root","password":"root-pass-1"}`); status != 200 {
		t.Fatal("sign in as admin")
	}
	status, body := send(t, c, "GET", base+"/api/v1/updates", "", "")
	if rel, ok := body["releases"].([]any); status != 200 || !ok || len(rel) != 0 {
		t.Fatalf("admin: %d %v", status, body)
	}
}

func TestAPIUpdateApplyRefusesWhatTheCheckDidNotList(t *testing.T) {
	c, base, db := apiServer(t)
	const j = "application/json"
	body := `{"version":"v9.9.9"}`
	if status, _ := send(t, c, "POST", base+"/api/v1/updates/apply", j, body); status != 401 {
		t.Errorf("anonymous: %d", status)
	}
	signIn(t, c, base) // ann, a viewer
	if status, _ := send(t, c, "POST", base+"/api/v1/updates/apply", j, body); status != 403 {
		t.Errorf("viewer: %d", status)
	}
	if _, err := db.CreateUser("root", "root-pass-1", store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if status, _ := send(t, c, "POST", base+"/api/v1/auth/login", j, `{"username":"root","password":"root-pass-1"}`); status != 200 {
		t.Fatal("sign in as admin")
	}
	// No release check ran, so no version is one the panel may move to.
	if status, resp := send(t, c, "POST", base+"/api/v1/updates/apply", j, body); status != 422 {
		t.Errorf("admin, unlisted version: %d %v", status, resp)
	}
}
