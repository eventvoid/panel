package store

import (
	"context"
	"crypto/pbkdf2"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOpenReportsNewerSchema(t *testing.T) {
	path := t.TempDir() + "/panel.db"
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	files, err := migrations.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	ahead := len(files) + 1
	if _, err := db.Exec(fmt.Sprintf("PRAGMA user_version=%d", ahead)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if database, binary := db.SchemaVersions(); database != ahead || binary != len(files) {
		t.Fatalf("schema versions = (%d, %d), want (%d, %d)", database, binary, ahead, len(files))
	}
}

func TestOpenWaitsForMigrationWriteLock(t *testing.T) {
	path := t.TempDir() + "/panel.db"
	writer, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	tx, err := writer.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	opened := make(chan error, 1)
	go func() {
		db, err := Open(path)
		if err == nil {
			err = db.Close()
		}
		opened <- err
	}()
	select {
	case err := <-opened:
		t.Fatalf("Open returned before the write lock was released: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-opened; err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentOpenOnNewDatabase(t *testing.T) {
	for range 12 {
		path := t.TempDir() + "/panel.db"
		start := make(chan struct{})
		opened := make(chan error, 2)
		for range 2 {
			go func() {
				<-start
				db, err := Open(path)
				if err == nil {
					err = db.Close()
				}
				opened <- err
			}()
		}
		close(start)
		for range 2 {
			if err := <-opened; err != nil {
				t.Error(err)
			}
		}
	}
}

func TestFailedMigrationRollsBackSchema(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	_, err = db.Exec("CREATE TABLE stacks (registry_host TEXT); PRAGMA user_version=6")
	if err != nil {
		t.Fatal(err)
	}
	if err := (&DB{DB: db}).migrate(); err == nil || !strings.Contains(err.Error(), "0007_registries.sql") {
		t.Fatalf("expected registry migration to fail on the duplicate column, got %v", err)
	}

	var tables, version int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name='registries'").Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if tables != 0 || version != 6 {
		t.Fatalf("failed migration left %d registries tables and schema version %d", tables, version)
	}
}

func TestDeploymentIndexUpgradesStackEnvironmentDatabase(t *testing.T) {
	path := t.TempDir() + "/existing.db"
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	files, err := migrations.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	version := 0
	for _, file := range files {
		if strings.Contains(file.Name(), "deploy_events_successful") {
			continue
		}
		version++
		if err := applyMigration(old, file.Name(), version); err != nil {
			t.Fatal(err)
		}
		if file.Name() == "0011_stack_environment.sql" {
			break
		}
	}
	if version != 11 {
		t.Fatalf("fixture schema version = %d, want 11", version)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var index string
	if err := db.QueryRow(`SELECT name FROM sqlite_schema WHERE name = 'deploy_events_successful_by_target'`).Scan(&index); err != nil {
		t.Fatal(err)
	}
}

func TestDeployHistoryPaging(t *testing.T) {
	db, err := Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO deploy_events (id, service_name, stack_name, trigger_source, status, started_at)
		VALUES (1, 'app_web', 'app', 'api', 'success', '2026-01-01 10:00:00'),
		       (2, '', 'app', 'api', 'success', '2026-01-01 10:01:00'),
		       (3, 'worker', '', 'api', 'success', '2026-01-01 10:02:00'),
		       (4, 'app_web', 'app', 'api', 'pending', '2026-01-01 09:59:00')`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		beforeID int64
		all      []int64
		service  []int64
	}{
		{"no cursor", 0, []int64{4, 3}, []int64{4, 2}},
		{"cursor in the middle", 3, []int64{2, 1}, []int64{2, 1}},
		{"cursor at a service deploy", 2, []int64{1}, []int64{1}},
		{"cursor past the end", 1, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := func(name string, rows []DeployEvent, err error, want []int64) {
				t.Helper()
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				ids := make([]int64, 0, len(rows))
				for _, row := range rows {
					ids = append(ids, row.ID)
				}
				if !slices.Equal(ids, want) {
					t.Errorf("%s deploy IDs = %v, want %v", name, ids, want)
				}
			}
			all, err := db.RecentDeploys(2, tc.beforeID)
			check("all", all, err, tc.all)
			service, err := db.DeploysFor("app_web", "app", 2, tc.beforeID)
			check("service", service, err, tc.service)
		})
	}
}

func TestLastDeployments(t *testing.T) {
	db, err := Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO deploy_events (service_name, stack_name, trigger_source, status, finished_at)
		VALUES ('app_web', 'app', 'api', 'success', '2026-01-01 10:00:00'),
		       ('', 'app', 'api', 'success', '2026-01-01 11:00:00'),
		       ('', 'app', 'api', 'failed', '2026-01-01 12:00:00')`)
	if err != nil {
		t.Fatal(err)
	}
	times, err := db.LastDeployments(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if latest := times.ForService("app_web", "app"); latest == nil || latest.Hour() != 11 {
		t.Fatalf("expected successful stack deployment, got %v", latest)
	}
	if latest := times.ForService("external_web", "external"); latest != nil {
		t.Fatalf("expected unknown deployment time, got %v", latest)
	}
	for _, target := range [][2]string{{"app_web", "app"}, {"app_web", ""}, {"external_web", "external"}} {
		latest, err := db.LastServiceDeployment(t.Context(), target[0], target[1])
		want := times.ForService(target[0], target[1])
		if err != nil || (latest == nil) != (want == nil) || (latest != nil && !latest.Equal(*want)) {
			t.Errorf("LastServiceDeployment(%q) = %v, %v, want %v", target, latest, err, want)
		}
	}
}

func TestConcurrentUserChangesKeepAnAdmin(t *testing.T) {
	db, err := Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	first, err := db.CreateUser("first", "password", RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	second, err := db.CreateUser("second", "password", RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}

	start := make(chan struct{})
	results := make(chan error, 2)
	go func() {
		<-start
		results <- db.DeleteUser(first.ID)
	}()
	go func() {
		<-start
		results <- db.SetRole(second.ID, RoleViewer)
	}()
	close(start)

	refused := 0
	for range 2 {
		err := <-results
		switch {
		case errors.Is(err, ErrLastAdmin):
			refused++
		case err != nil:
			t.Fatal(err)
		}
	}
	if refused != 1 {
		t.Fatalf("refused %d changes, want 1", refused)
	}
}

func TestWebhookAndDeployRoundtrip(t *testing.T) {
	db, err := Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	w, err := db.CreateWebhook(Webhook{ServiceName: "app_web", ActionType: "force_update"})
	if err != nil || w.SecretToken == "" {
		t.Fatalf("create: %v, token=%q", err, w.SecretToken)
	}
	var stored string
	if err := db.QueryRow("SELECT token_hash FROM webhooks WHERE id=?", w.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != hashToken(w.SecretToken) {
		t.Fatal("webhook must store the hash of its token")
	}
	if _, err := db.WebhookByToken(stored); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("stored hash must not authenticate: %v", err)
	}
	got, err := db.WebhookByToken(w.SecretToken)
	if err != nil || got.ServiceName != "app_web" {
		t.Fatalf("by token: %v %+v", err, got)
	}
	if _, err := db.CreateWebhook(Webhook{ActionType: "bogus"}); err == nil {
		t.Fatal("the action_type CHECK did not fire")
	}

	finish, _ := db.StartDeploy(DeployEvent{ServiceName: "app_web", Source: "webhook", Status: "pending"})
	finish("sha256:old", "sha256:new", nil)
	events, err := db.RecentDeploys(10, 0)
	if err != nil || len(events) != 1 || events[0].Status != "success" || events[0].NewDigest != "sha256:new" {
		t.Fatalf("deploys: %v %+v", err, events)
	}

	if found, err := db.DeleteWebhook(w.ID); err != nil || !found {
		t.Fatalf("delete webhook = %t, %v", found, err)
	}
	if found, err := db.DeleteWebhook(w.ID); err != nil || found {
		t.Fatalf("delete missing webhook = %t, %v", found, err)
	}
	if hooks, _ := db.Webhooks(); len(hooks) != 0 {
		t.Fatalf("not deleted: %+v", hooks)
	}
}

func TestStartDeployFailedInsertLeavesHistoryUnchanged(t *testing.T) {
	db, err := Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO deploy_events (id, stack_name, trigger_source, status)
		VALUES (0, 'existing', 'api', 'pending');
		CREATE TRIGGER reject_deploy BEFORE INSERT ON deploy_events
		BEGIN SELECT RAISE(ABORT, 'deploy insert failed'); END;`)
	if err != nil {
		t.Fatal(err)
	}
	before, err := db.RecentDeploys(10, 0)
	if err != nil || len(before) != 1 {
		t.Fatalf("initial history: %v %+v", err, before)
	}

	finish, id := db.StartDeploy(DeployEvent{StackName: "shop", Source: "api"})
	if id != 0 {
		t.Errorf("failed insert returned event ID %d", id)
	}
	finish("", "sha256:new", nil)
	after, err := db.RecentDeploys(10, 0)
	if err != nil || len(after) != 1 || after[0] != before[0] {
		t.Fatalf("history changed from %+v to %+v, error %v", before, after, err)
	}
}

func TestStackDistinguishesNotFoundFromReadError(t *testing.T) {
	for _, tc := range []struct {
		name    string
		closed  bool
		wantErr bool
	}{
		{name: "missing"},
		{name: "closed database", closed: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := Open(t.TempDir() + "/test.db")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if tc.closed {
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
			}
			stack, found, err := db.Stack("shop")
			if stack != (Stack{}) || found || (err != nil) != tc.wantErr {
				t.Fatalf("Stack returned %+v, found=%t, error=%v, want error=%t", stack, found, err, tc.wantErr)
			}
		})
	}
}

func TestPasswordHashing(t *testing.T) {
	h, err := HashPassword("correct-password")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(h, "correct-password") {
		t.Fatal("correct password rejected")
	}
	if CheckPassword(h, "other") || CheckPassword(h, "") {
		t.Fatal("wrong password accepted")
	}
	// The salt is random, so equal passwords hash differently.
	h2, _ := HashPassword("correct-password")
	if h == h2 {
		t.Fatal("hash is unsalted")
	}
	// Garbage instead of a hash must not pass and must not panic.
	for _, bad := range []string{"", "$$$", "pbkdf2-sha256$0$$", "bcrypt$1$a$b", "pbkdf2-sha256$1$!!$!!"} {
		if CheckPassword(bad, "x") {
			t.Fatalf("garbage hash accepted: %q", bad)
		}
	}
}

func TestPasswordHashTestIterations(t *testing.T) {
	hash, err := HashPassword("correct-password")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		hash string
	}{
		{name: "user", hash: hash},
		{name: "unknown user", hash: dummyHash},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.HasPrefix(tt.hash, "pbkdf2-sha256$1000$") {
				t.Error("hash does not record 1,000 PBKDF2-SHA256 iterations")
			}
		})
	}
}

func TestPasswordHashProductionCompatibility(t *testing.T) {
	const password = "correct-password"
	salt := []byte("0123456789abcdef")
	key, err := pbkdf2.Key(sha256.New, password, salt, 600_000, 32)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.RawStdEncoding.EncodeToString
	hash := fmt.Sprintf("pbkdf2-sha256$600000$%s$%s", b64(salt), b64(key))
	if !CheckPassword(hash, password) {
		t.Fatal("password rejected for a hash with 600,000 iterations")
	}
}

func TestRolesAndTokens(t *testing.T) {
	db, err := Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if !AtLeast(RoleAdmin, RoleViewer) || !AtLeast(RoleOperator, RoleOperator) {
		t.Fatal("a higher role does not cover a lower one")
	}
	if AtLeast(RoleViewer, RoleOperator) || AtLeast("", RoleViewer) || AtLeast(RoleAdmin, "nonsense") {
		t.Fatal("role check let something through")
	}

	op, err := db.CreateUser("operator1", "password12345", RoleOperator)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateUser("shorty", "123", RoleViewer); err == nil {
		t.Fatal("short password accepted")
	}
	if _, err := db.CreateUser("god", "password12345", "superadmin"); err == nil {
		t.Fatal("nonexistent role accepted")
	}

	if _, err := db.Authenticate("operator1", "password12345"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Authenticate("operator1", "wrong one"); err == nil {
		t.Fatal("signed in with a wrong password")
	}
	if _, err := db.Authenticate("no such user", "password12345"); err == nil {
		t.Fatal("signed in as a nonexistent user")
	}

	// A token with its own role cannot outrank its user.
	weak, _, err := db.CreateToken(op.ID, "ci", RoleViewer, 0)
	if err != nil {
		t.Fatal(err)
	}
	if u, _ := db.UserByToken(weak); u.Role != RoleViewer {
		t.Fatalf("token role was not applied: %q", u.Role)
	}
	strong, _, _ := db.CreateToken(op.ID, "ci2", RoleAdmin, 0)
	if u, _ := db.UserByToken(strong); u.Role != RoleOperator {
		t.Fatalf("token escalated rights to %q", u.Role)
	}

	// An expired token gets nobody in.
	dead, _, _ := db.CreateToken(op.ID, "old", "", -time.Hour)
	if _, err := db.UserByToken(dead); err == nil {
		t.Fatal("expired token accepted")
	}
	if _, err := db.UserByToken("made-up"); err == nil {
		t.Fatal("nonexistent token accepted")
	}

	// Revocation works.
	if err := db.DeleteTokenByValue(weak); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UserByToken(weak); err == nil {
		t.Fatal("revoked token accepted")
	}
}

func TestRevokeSessionsKeepsNamedTokens(t *testing.T) {
	db, err := Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	u, err := db.CreateUser("ann", "long-enough-1", RoleViewer)
	if err != nil {
		t.Fatal(err)
	}
	session, _, _ := db.CreateToken(u.ID, "", "", time.Hour)
	named, _, _ := db.CreateToken(u.ID, "ci", "", 0)

	if err := db.RevokeSessions(u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UserByToken(session); err == nil {
		t.Error("the session must be gone")
	}
	if _, err := db.UserByToken(named); err != nil {
		t.Errorf("the named token must stay: %v", err)
	}
}

func TestBackupIsAReadableCopy(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir + "/panel.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.CreateUser("ann", "s3cret-pass", RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if path, err := db.Path(); err != nil || !strings.HasSuffix(path, "panel.db") {
		t.Fatalf("path %q: %v", path, err)
	}
	copyPath := dir + "/copy.db"
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	result := make(chan error, 1)
	go func() { result <- db.Backup(copyPath) }()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		conn.Close()
		<-result
		t.Fatal("backup waited for the panel database connection")
	}
	conn.Close()
	cp, err := Open(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer cp.Close()
	if n, err := cp.CountUsers(); err != nil || n != 1 {
		t.Fatalf("copy has %d users: %v", n, err)
	}
	if err := db.Backup(copyPath); err == nil {
		t.Fatal("an existing file must not be overwritten")
	}
}

func TestMigrationsKeepExistingWebhookURLs(t *testing.T) {
	path := t.TempDir() + "/old.db"
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"0001_init.sql", "0002_users.sql", "0003_stacks.sql"} {
		text, err := migrations.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := old.Exec(string(text)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := old.Exec(fmt.Sprintf("PRAGMA user_version=%d", i+1)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := old.Exec(`INSERT INTO webhooks (service_name, secret_token, action_type, image_pattern)
		VALUES ('app_web', 'tok', 'force_update', 'ghcr.io/me/app:*')`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	hooks, err := db.Webhooks()
	if err != nil || len(hooks) != 1 || hooks[0].SecretToken != "" || hooks[0].ServiceName != "app_web" {
		t.Fatalf("hooks=%+v err=%v", hooks, err)
	}
	hook, err := db.WebhookByToken("tok")
	if err != nil || hook.ServiceName != "app_web" || hook.SecretToken != "" {
		t.Fatalf("old URL does not resolve to the expected hook: %v", err)
	}
	var stored string
	if err := db.QueryRow("SELECT token_hash FROM webhooks WHERE id=?", hook.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != hashToken("tok") {
		t.Fatal("migration must hash the existing token")
	}
	if _, err := db.Exec(`SELECT image_pattern FROM webhooks`); err == nil {
		t.Fatal("the column must be gone")
	}
}
