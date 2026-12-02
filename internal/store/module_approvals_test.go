package store

import (
	"database/sql"
	"slices"
	"testing"
	"time"
)

func TestModuleApprovalsMigration(t *testing.T) {
	const approvalVersion = 16
	path := t.TempDir() + "/panel.db"
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	files, err := migrations.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for i, file := range files {
		if i == approvalVersion-1 {
			break
		}
		if err := applyMigration(old, file.Name(), i+1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := old.Exec(`INSERT INTO module_storage (name, node) VALUES ('builder', 'worker')`); err != nil {
		t.Fatal(err)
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
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version < approvalVersion {
		t.Fatalf("schema version = %d, %v, want at least %d", version, err, approvalVersion)
	}
	if node, _, err := db.ModuleVolumeSelection(t.Context(), "builder"); err != nil || node != "worker" {
		t.Fatalf("module storage after migration = %q, %v", node, err)
	}
	if got, err := db.GetModuleApproval(t.Context(), "builder"); err != nil || got != nil {
		t.Fatalf("approval after migration = %v, %v, want none", got, err)
	}
}

func TestSetGetDeleteModuleApproval(t *testing.T) {
	db, err := Open(t.TempDir() + "/panel.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	for _, tc := range []struct {
		permissions, want []string
		raw, by           string
	}{
		{[]string{"service:read", "service:create", "service:read"}, []string{"service:create", "service:read"}, `["service:create","service:read"]`, "ann"},
		{nil, []string{}, `[]`, "sam"},
	} {
		if err := db.SetModuleApproval(ctx, "Builder", tc.permissions, tc.by); err != nil {
			t.Fatal(err)
		}
		if got, err := db.GetModuleApproval(ctx, "builder"); err != nil || got == nil || !slices.Equal(got, tc.want) {
			t.Fatalf("approval = %v, %v, want %v", got, err, tc.want)
		}
		var raw, by string
		var at time.Time
		err := db.QueryRowContext(ctx, `SELECT permissions, approved_by, approved_at FROM module_approvals WHERE name = 'builder'`).Scan(&raw, &by, &at)
		if err != nil || raw != tc.raw || by != tc.by || at.IsZero() {
			t.Fatalf("stored approval = %q by %q at %v, %v", raw, by, at, err)
		}
	}
	if err := db.DeleteModuleApproval(ctx, "BUILDER"); err != nil {
		t.Fatal(err)
	}
	if got, err := db.GetModuleApproval(ctx, "builder"); err != nil || got != nil {
		t.Fatalf("approval after deletion = %v, %v, want none", got, err)
	}
}
