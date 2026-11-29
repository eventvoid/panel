package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"modularnost/internal/docker"
	"modularnost/internal/store"
)

func TestStackRedeploySurvivesRequestCancellation(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	user, err := db.CreateUser("operator", "test-password", store.RoleOperator)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := db.CreateToken(user.ID, "test-operator", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveStack(store.Stack{Name: "test", Compose: "services:\n  web:\n    image: nginx\n"}); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	release := filepath.Join(dir, "release")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("PANEL_TEST_DEPLOY_STARTED", started)
	t.Setenv("PANEL_TEST_DEPLOY_RELEASE", release)
	const cli = `#!/bin/sh
set -eu
[ "$1" = stack ] && [ "$2" = deploy ] || exit 2
/bin/cat >/dev/null
: > "$PANEL_TEST_DEPLOY_STARTED"
attempt=0
while [ "$attempt" -lt 100 ]; do
    [ ! -f "$PANEL_TEST_DEPLOY_RELEASE" ] || exit 0
    /bin/sleep 0.05
    attempt=$((attempt + 1))
done
exit 1
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(cli), 0o700); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/stacks/test/redeploy", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler := (&Server{DB: db, Docker: &docker.Client{}}).Routes()
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(rec, req)
	}()
	defer func() { <-done }()

	deadline := time.After(5 * time.Second)
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for {
		if _, err := os.Stat(started); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		select {
		case <-done:
			t.Fatalf("redeploy ended before Docker started: %d %s", rec.Code, rec.Body)
		case <-deadline:
			t.Fatal("Docker did not start")
		case <-poll.C:
		}
	}
	cancel()
	select {
	case <-done:
		t.Errorf("redeploy stopped when the request was cancelled: %d %s", rec.Code, rec.Body)
	case <-time.After(100 * time.Millisecond):
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	<-done
	if rec.Code != http.StatusOK {
		t.Errorf("redeploy returned %d: %s", rec.Code, rec.Body)
	}
	events, err := db.RecentDeploys(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].StackName != "test" || events[0].Status != "success" || !events[0].FinishedAt.Valid {
		t.Errorf("expected a finished, successful redeploy, got %+v", events)
	}
}
