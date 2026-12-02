package store

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestMigrationsPreserveExistingRows(t *testing.T) {
	const oldVersion = 3
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	files, err := migrations.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for i, file := range files[:oldVersion] {
		if err := applyMigration(old, file.Name(), i+1); err != nil {
			t.Fatalf("apply legacy migration %s: %v", file.Name(), err)
		}
	}

	const password, apiToken, webhookToken = "legacy-password", "legacy-api-token", "legacy-webhook-token"
	hash, err := HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	created := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	finished := sql.NullTime{Time: created.Add(time.Minute), Valid: true}
	expires := sql.NullTime{Time: time.Now().UTC().AddDate(1, 0, 0).Truncate(time.Second), Valid: true}
	user := User{ID: 7, Username: "ann", Role: RoleAdmin}
	token := Token{ID: 11, UserID: user.ID, Username: user.Username, Name: "CI", Role: RoleOperator, ExpiresAt: expires}
	stack := Stack{Name: "app", Compose: "services:\n  web:\n    image: nginx:1.27\n", UpdatedBy: user.Username, UpdatedAt: created}
	hook := Webhook{ID: 13, ServiceName: "app_web", StackName: stack.Name, ActionType: "force_update", CreatedAt: created, LastTriggered: finished}
	deploy := DeployEvent{
		ID: 17, ServiceName: hook.ServiceName, StackName: stack.Name, Source: "webhook", TriggeredBy: user.Username,
		Status: "success", OldDigest: "sha256:old", NewDigest: "sha256:new", StartedAt: created, FinishedAt: finished,
	}
	for _, row := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO users (id, username, password_hash, role, created_at) VALUES (?, ?, ?, ?, ?)`,
			[]any{user.ID, user.Username, hash, user.Role, created}},
		{`INSERT INTO api_tokens (id, user_id, name, token_hash, role, expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			[]any{token.ID, token.UserID, token.Name, hashToken(apiToken), token.Role, expires.Time, created}},
		{`INSERT INTO stacks (name, compose, updated_by, updated_at) VALUES (?, ?, ?, ?)`,
			[]any{stack.Name, stack.Compose, stack.UpdatedBy, stack.UpdatedAt}},
		{`INSERT INTO webhooks (id, service_name, stack_name, secret_token, action_type, created_at, last_triggered_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			[]any{hook.ID, hook.ServiceName, hook.StackName, webhookToken, hook.ActionType, created, finished.Time}},
		{`INSERT INTO deploy_events (id, service_name, stack_name, trigger_source, triggered_by, status, old_image_digest, new_image_digest, started_at, finished_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{deploy.ID, deploy.ServiceName, deploy.StackName, deploy.Source, deploy.TriggeredBy, deploy.Status, deploy.OldDigest, deploy.NewDigest, created, finished.Time}},
	} {
		if _, err := old.Exec(row.query, row.args...); err != nil {
			t.Fatalf("%s: %v", row.query, err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != len(files) {
		t.Fatalf("upgraded schema version = %d, %v, want %d", version, err, len(files))
	}
	if got, err := db.Authenticate(user.Username, password); err != nil || got != user {
		t.Errorf("authenticated user = %+v, %v, want %+v", got, err, user)
	}
	tokenUser := user
	tokenUser.Role = token.Role
	if got, err := db.UserByToken(apiToken); err != nil || got != tokenUser {
		t.Errorf("token user = %+v, %v, want %+v", got, err, tokenUser)
	}
	if got, err := db.Tokens(); err != nil || !slices.Equal(got, []Token{token}) {
		t.Errorf("tokens = %+v, %v, want %+v", got, err, token)
	}
	if got, ok, err := db.Stack(stack.Name); err != nil || !ok || got != stack {
		t.Errorf("stack = %+v, found %t, error %v, want %+v", got, ok, err, stack)
	}
	if got, err := db.WebhookByToken(webhookToken); err != nil || got != hook {
		t.Errorf("webhook = %+v, %v, want %+v", got, err, hook)
	}
	if got, err := db.RecentDeploys(10, 0); err != nil || !slices.Equal(got, []DeployEvent{deploy}) {
		t.Errorf("deploy events = %+v, %v, want %+v", got, err, deploy)
	}
}
