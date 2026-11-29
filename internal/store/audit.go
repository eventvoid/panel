package store

import (
	"context"
	"fmt"
	"time"
)

const auditRetention = 90 * 24 * time.Hour

type AuditEvent struct {
	ID        int64     `json:"id"`
	At        time.Time `json:"at"`
	Actor     string    `json:"actor"`
	ActorKind string    `json:"actor_kind"`
	Method    string    `json:"method"`
	Route     string    `json:"route"`
	Target    string    `json:"target"`
	Status    int       `json:"status"`
	ClientIP  string    `json:"client_ip"`
}

func (d *DB) InsertAuditEvent(ctx context.Context, e AuditEvent) error {
	_, err := d.ExecContext(ctx, `INSERT INTO audit_events (actor, actor_kind, method, route, target, status, client_ip)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, e.Actor, e.ActorKind, e.Method, e.Route, e.Target, e.Status, e.ClientIP)
	if err != nil {
		return fmt.Errorf("insert audit event: %w", err)
	}
	return nil
}

func (d *DB) AuditEvents(ctx context.Context, limit int, beforeID int64) ([]AuditEvent, error) {
	query := `SELECT id, at, actor, actor_kind, method, route, target, status, client_ip FROM audit_events`
	var args []any
	if beforeID > 0 {
		query += ` WHERE id < ?`
		args = append(args, beforeID)
	}
	rows, err := d.QueryContext(ctx, query+` ORDER BY id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("query audit events: %w", err)
	}
	defer rows.Close()

	out := make([]AuditEvent, 0)
	for rows.Next() {
		var e AuditEvent
		if err := rows.Scan(&e.ID, &e.At, &e.Actor, &e.ActorKind, &e.Method, &e.Route, &e.Target, &e.Status, &e.ClientIP); err != nil {
			return nil, fmt.Errorf("scan audit event: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read audit events: %w", err)
	}
	return out, nil
}

func (d *DB) PurgeAuditEvents(ctx context.Context) error {
	cutoff := time.Now().UTC().Add(-auditRetention).Format(time.DateTime)
	if _, err := d.ExecContext(ctx, `DELETE FROM audit_events WHERE at < ?`, cutoff); err != nil {
		return fmt.Errorf("purge audit events: %w", err)
	}
	return nil
}
