package web

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/moby/moby/api/types/swarm"

	"modularnost/internal/docker"
	"modularnost/internal/store"
)

func TestUpdatesReportsSchemaVersions(t *testing.T) {
	path := t.TempDir() + "/panel.db"
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var binary int
	if err := db.QueryRow("PRAGMA user_version").Scan(&binary); err != nil {
		t.Fatal(err)
	}
	ahead := binary + 1
	if _, err := db.Exec(fmt.Sprintf("PRAGMA user_version=%d", ahead)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	admin, err := db.CreateUser("admin", "update-test-pass", store.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := db.CreateToken(admin.ID, "updates", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/updates", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	(&Server{DB: db}).Routes().ServeHTTP(rec, req)
	var body map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || body["schema_version"] != float64(ahead) || body["binary_schema_version"] != float64(binary) {
		t.Fatalf("updates: %d %v, want schema versions (%d, %d)", rec.Code, body, ahead, binary)
	}
}

func TestAPIUpdatesIncludesInstallSettings(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/panel.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	admin, err := db.CreateUser("admin", "update-test-pass", store.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := db.CreateToken(admin.ID, "test-admin", "", 0)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, method, path string
		install            InstallSettings
	}{
		{"unknown", http.MethodGet, "/api/v1/updates", InstallSettings{}},
		{"existing swarm", http.MethodGet, "/api/v1/updates", InstallSettings{Mode: "existing-swarm", Port: "9090", Config: "/srv/panel"}},
		{"check now", http.MethodPost, "/api/v1/updates/check", InstallSettings{Mode: "standalone"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, nil)
			r.Header.Set("Authorization", "Bearer "+token)
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			(&Server{DB: db, Install: tc.install}).Routes().ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("updates: %d %s", w.Code, w.Body)
			}
			var body struct {
				Install map[string]string `json:"install"`
			}
			if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"mode": tc.install.Mode, "stack": "", "port": tc.install.Port, "config": tc.install.Config}
			if !maps.Equal(body.Install, want) {
				t.Errorf("install = %v, want %v", body.Install, want)
			}
		})
	}
}

func TestPanelRolloutState(t *testing.T) {
	at := time.Now()
	const oldImage = "registry/panel:0.7.0"
	const image = "registry/panel:0.8.0"
	update := store.PanelUpdate{Version: "v0.8.0", Image: image, OriginalImage: oldImage, RequestedAt: at, PreviousStart: at.Add(-time.Hour)}
	for _, tc := range []struct {
		name, wanted, running string
		rollout               docker.Rollout
		elapsed               time.Duration
	}{
		{"stale status", "requested", "v0.7.0", docker.Rollout{State: swarm.UpdateStateCompleted, StartedAt: update.PreviousStart, Image: oldImage}, 0},
		{"submission timed out", "unknown", "v0.7.0", docker.Rollout{StartedAt: update.PreviousStart}, 4 * time.Minute},
		{"replacing", "updating", "v0.7.0", docker.Rollout{State: swarm.UpdateStateUpdating, StartedAt: at, Image: image}, 0},
		{"previous version answering", "updating", "v0.7.0", docker.Rollout{State: swarm.UpdateStateCompleted, StartedAt: at, Image: image}, 0},
		{"new version running", "completed", "v0.8.0", docker.Rollout{State: swarm.UpdateStateCompleted, StartedAt: at, Image: image}, 0},
		{"paused", "paused", "v0.7.0", docker.Rollout{State: swarm.UpdateStatePaused, StartedAt: at, Image: image}, 0},
		{"rolling back", "rolling_back", "v0.7.0", docker.Rollout{State: swarm.UpdateStateRollbackStarted, StartedAt: at, Image: oldImage, PreviousImage: image}, 0},
		{"rolled back", "rolled_back", "v0.7.0", docker.Rollout{State: swarm.UpdateStateRollbackCompleted, StartedAt: at, Image: oldImage}, 0},
		{"manual rolling back", "rolling_back", "v0.8.0", docker.Rollout{State: swarm.UpdateStateUpdating, StartedAt: at, Image: oldImage}, 0},
		{"manual rollback paused", "rollback_paused", "v0.8.0", docker.Rollout{State: swarm.UpdateStatePaused, StartedAt: at, Image: oldImage}, 0},
		{"manual rolled back", "rolled_back", "v0.7.0", docker.Rollout{State: swarm.UpdateStateCompleted, StartedAt: at, Image: oldImage}, 0},
		{"unrelated rollout", "unknown", "v0.8.0", docker.Rollout{State: swarm.UpdateStateCompleted, StartedAt: at, Image: "registry/panel:edge"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := rolloutState(update, tc.rollout, tc.running, at.Add(tc.elapsed)); got != tc.wanted {
				t.Fatalf("got %q, want %q", got, tc.wanted)
			}
		})
	}
}

func TestUpdatesIncludesFailedAttemptAndBackup(t *testing.T) {
	client, url, db := apiServer(t)
	if _, err := db.CreateUser("admin", "update-test-pass", store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	status, _ := send(t, client, "POST", url+"/api/v1/auth/login", "application/json", `{"username":"admin","password":"update-test-pass"}`)
	if status != 200 {
		t.Fatalf("login: %d", status)
	}
	const backup = "/data/panel.db.before-v0.8.0"
	if err := db.SavePanelUpdate(context.Background(), store.PanelUpdate{Version: "v0.8.0", Backup: backup, Failed: true}); err != nil {
		t.Fatal(err)
	}
	status, body := send(t, client, "GET", url+"/api/v1/updates", "", "")
	attempt, _ := body["last_update"].(map[string]any)
	if status != 200 || attempt["state"] != "failed" || attempt["backup"] != backup || attempt["version"] != "v0.8.0" {
		t.Fatalf("updates: %d %v", status, body)
	}
}

func TestUpdateRollbackRefusesUnauthorizedOrMissing(t *testing.T) {
	client, url, db := apiServer(t)
	const j = "application/json"
	// Anonymous
	if status, _ := send(t, client, "POST", url+"/api/v1/updates/rollback", j, ""); status != 401 {
		t.Fatalf("anonymous: %d", status)
	}
	// Viewer
	signIn(t, client, url)
	if status, _ := send(t, client, "POST", url+"/api/v1/updates/rollback", j, ""); status != 403 {
		t.Fatalf("viewer: %d", status)
	}
	// Admin with no previous update
	if _, err := db.CreateUser("admin", "admin-pass-1", store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if status, _ := send(t, client, "POST", url+"/api/v1/auth/login", j, `{"username":"admin","password":"admin-pass-1"}`); status != 200 {
		t.Fatal("login admin")
	}
	if status, resp := send(t, client, "POST", url+"/api/v1/updates/rollback", j, ""); status != 422 {
		t.Fatalf("admin with nothing to roll back: %d %v", status, resp)
	}
}
