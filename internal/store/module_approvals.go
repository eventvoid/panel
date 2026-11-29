package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

func (d *DB) GetModuleApproval(ctx context.Context, name string) ([]string, error) {
	var body string
	err := d.QueryRowContext(ctx, `SELECT permissions FROM module_approvals WHERE name = ?`, strings.ToLower(name)).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read module approval: %w", err)
	}
	var permissions []string
	if err := json.Unmarshal([]byte(body), &permissions); err != nil {
		return nil, fmt.Errorf("decode module approval: %w", err)
	}
	return permissions, nil
}

func (d *DB) SetModuleApproval(ctx context.Context, name string, permissions []string, approvedBy string) error {
	ordered := append([]string{}, permissions...)
	slices.Sort(ordered)
	body, err := json.Marshal(slices.Compact(ordered))
	if err != nil {
		return fmt.Errorf("encode module approval: %w", err)
	}
	_, err = d.ExecContext(ctx, `INSERT INTO module_approvals (name, permissions, approved_by, approved_at)
		VALUES (?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(name) DO UPDATE SET permissions = excluded.permissions,
			approved_by = excluded.approved_by, approved_at = excluded.approved_at`,
		strings.ToLower(name), string(body), approvedBy)
	if err != nil {
		return fmt.Errorf("save module approval: %w", err)
	}
	return nil
}

func (d *DB) DeleteModuleApproval(ctx context.Context, name string) error {
	if _, err := d.ExecContext(ctx, `DELETE FROM module_approvals WHERE name = ?`, strings.ToLower(name)); err != nil {
		return fmt.Errorf("delete module approval: %w", err)
	}
	return nil
}
