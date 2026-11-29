package store

import "testing"

func TestAuditStore(t *testing.T) {
	db, err := Open(t.TempDir() + "/audit.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	inserted := AuditEvent{
		Actor: "admin", ActorKind: "user", Method: "POST", Route: "/api/v1/stacks/{name}/redeploy",
		Target: "name=shop", Status: 200, ClientIP: "192.0.2.20",
	}
	for _, actor := range []string{"old", "retained", "admin"} {
		e := inserted
		e.Actor = actor
		if err := db.InsertAuditEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}

	first, err := db.AuditEvents(ctx, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 2 || first[0].Actor != "admin" || first[1].Actor != "retained" || first[0].ID <= first[1].ID {
		t.Fatalf("first page: %+v", first)
	}
	got := first[0]
	if got.At.IsZero() {
		t.Fatal("timestamp was not set")
	}
	got.ID, got.At = inserted.ID, inserted.At
	if got != inserted {
		t.Errorf("got %+v, want %+v", got, inserted)
	}
	second, err := db.AuditEvents(ctx, 2, first[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != 1 || second[0].Actor != "old" || second[0].ID >= first[1].ID {
		t.Fatalf("second page: %+v", second)
	}

	if _, err := db.ExecContext(ctx, `UPDATE audit_events SET at = CASE actor
		WHEN 'old' THEN datetime('now', '-91 days')
		WHEN 'retained' THEN datetime('now', '-89 days')
		ELSE at END`); err != nil {
		t.Fatal(err)
	}
	if err := db.PurgeAuditEvents(ctx); err != nil {
		t.Fatal(err)
	}
	remaining, err := db.AuditEvents(ctx, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 2 || remaining[0].ID != first[0].ID || remaining[1].ID != first[1].ID {
		t.Fatalf("remaining after purge: %+v", remaining)
	}
}
