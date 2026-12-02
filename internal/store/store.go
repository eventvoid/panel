// Package store is the SQLite layer. It holds ONLY what Swarm does not.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

//go:embed migrations/*.sql
var migrations embed.FS

func init() {
	sqlite.MustRegisterDeterministicScalarFunction("panel_hash_token", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		token, ok := args[0].(string)
		if !ok {
			return nil, fmt.Errorf("expected a text token")
		}
		return hashToken(token), nil
	})
}

type DB struct {
	*sql.DB
	backupDSN           string
	schemaVersion       int
	binarySchemaVersion int
}

const sqliteBusyTimeout = 5 * time.Second

func Open(path string) (*DB, error) {
	dsn := fmt.Sprintf("%s?_pragma=busy_timeout(%d)&_pragma=foreign_keys(1)&_txlock=immediate", path, sqliteBusyTimeout.Milliseconds())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One connection: SQLite has a single writer and the panel few clients.
	db.SetMaxOpenConns(1)
	if err := enableWAL(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("enable WAL: %w", err)
	}
	d := &DB{DB: db}
	if err := d.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	file, err := d.Path()
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	if file != "" {
		d.backupDSN = dsn
	}
	if d.schemaVersion > d.binarySchemaVersion {
		log.Printf("database schema %d is newer than this panel (%d): it was migrated by a newer version; restore the pre-update backup or update again", d.schemaVersion, d.binarySchemaVersion)
	}
	return d, nil
}

func enableWAL(db *sql.DB) error {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	retry := time.NewTicker(10 * time.Millisecond)
	defer retry.Stop()
	for {
		_, err := db.ExecContext(ctx, "PRAGMA journal_mode=WAL")
		var sqliteErr *sqlite.Error
		if !errors.As(err, &sqliteErr) || sqliteErr.Code() != sqlite3.SQLITE_BUSY {
			return err
		}
		// Switching journal modes can return SQLITE_BUSY without waiting.
		select {
		case <-ctx.Done():
			return err
		case <-retry.C:
		}
	}
}

func (d *DB) SchemaVersions() (database, binary int) {
	return d.schemaVersion, d.binarySchemaVersion
}

// Backup writes a consistent copy of the database to dest, which must not
// exist yet. Migrations only go forward, so this is the way back.
func (d *DB) Backup(dest string) error {
	source := d.DB
	if d.backupDSN != "" {
		var err error
		source, err = sql.Open("sqlite", d.backupDSN)
		if err != nil {
			return err
		}
		defer source.Close()
	}
	_, err := source.Exec("VACUUM INTO ?", dest)
	return err
}

// Path is the database file; empty for an in-memory database.
func (d *DB) Path() (string, error) {
	var p string
	err := d.QueryRow("SELECT file FROM pragma_database_list WHERE name = 'main'").Scan(&p)
	return p, err
}

func (d *DB) migrate() error {
	files, err := migrations.ReadDir("migrations")
	if err != nil {
		return fmt.Errorf("read migrations: %w", err)
	}
	d.binarySchemaVersion = len(files)
	var version int
	if err := d.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	// embed.FS.ReadDir already returns entries sorted by name.
	for i := max(0, version); i < len(files); i++ {
		name := files[i].Name()
		if err := applyMigration(d.DB, name, i+1); err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
	}
	if err := d.repairTokenExpiryKeys(); err != nil {
		return fmt.Errorf("backfill token expiry keys: %w", err)
	}
	if err := d.QueryRow("PRAGMA user_version").Scan(&d.schemaVersion); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	return nil
}

func applyMigration(db *sql.DB, name string, nextVersion int) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version >= nextVersion {
		return nil
	}
	sqlText, err := migrations.ReadFile("migrations/" + name)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(string(sqlText)); err != nil {
		return err
	}
	if name == "0013_token_expiry_keys.sql" {
		if err := backfillTokenExpiryKeys(tx); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version=%d", nextVersion)); err != nil {
		return err
	}
	return tx.Commit()
}

type Webhook struct {
	ID            int64
	ServiceName   string
	StackName     string
	SecretToken   string
	ActionType    string // force_update | stack_redeploy
	CreatedAt     time.Time
	LastTriggered sql.NullTime
}

func NewToken() string {
	b := make([]byte, 24)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (d *DB) CreateWebhook(w Webhook) (Webhook, error) {
	if w.SecretToken == "" {
		w.SecretToken = NewToken()
	}
	res, err := d.Exec(`INSERT INTO webhooks (service_name, stack_name, token_hash, action_type)
		VALUES (?,?,?,?)`, w.ServiceName, w.StackName, hashToken(w.SecretToken), w.ActionType)
	if err != nil {
		return w, err
	}
	w.ID, _ = res.LastInsertId()
	w.CreatedAt = time.Now()
	return w, nil
}

func (d *DB) DeleteWebhook(id int64) (bool, error) {
	return deleted(d.Exec(`DELETE FROM webhooks WHERE id=?`, id))
}

func deleted(result sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count > 0, err
}

const webhookCols = `id, service_name, stack_name, action_type, created_at, last_triggered_at`

func scanWebhook(s interface{ Scan(...any) error }) (Webhook, error) {
	var w Webhook
	err := s.Scan(&w.ID, &w.ServiceName, &w.StackName, &w.ActionType,
		&w.CreatedAt, &w.LastTriggered)
	return w, err
}

func (d *DB) Webhooks() ([]Webhook, error) { return d.webhooks("", nil) }

// WebhooksFor returns the hooks that fire for this service: its own, plus the
// stack-wide ones.
func (d *DB) WebhooksFor(service, stack string) ([]Webhook, error) {
	return d.webhooks(`WHERE service_name = ? OR (stack_name = ? AND stack_name != '')`,
		[]any{service, stack})
}

func (d *DB) webhooks(where string, args []any) ([]Webhook, error) {
	rows, err := d.Query(`SELECT `+webhookCols+` FROM webhooks `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Webhook
	for rows.Next() {
		w, err := scanWebhook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (d *DB) WebhookByToken(token string) (Webhook, error) {
	return scanWebhook(d.QueryRow(`SELECT `+webhookCols+` FROM webhooks WHERE token_hash=?`, hashToken(token)))
}

func (d *DB) TouchWebhook(id int64) error {
	_, err := d.Exec(`UPDATE webhooks SET last_triggered_at=CURRENT_TIMESTAMP WHERE id=?`, id)
	return err
}

type DeployEvent struct {
	ID           int64
	ServiceName  string
	StackName    string
	Source       string // api | module | rollback | update | webhook
	OldDigest    string
	NewDigest    string
	Status       string // pending | success | failed
	TriggeredBy  string
	StartedAt    time.Time
	FinishedAt   sql.NullTime
	ErrorMessage string
}

// StartDeploy writes a pending row and returns the function that finishes it.
func (d *DB) StartDeploy(e DeployEvent) (finish func(oldDigest, newDigest string, err error), id int64) {
	if err := d.QueryRow(`INSERT INTO deploy_events (service_name, stack_name, trigger_source, status, triggered_by)
		VALUES (?,?,?, 'pending', ?) RETURNING id`, e.ServiceName, e.StackName, e.Source, e.TriggeredBy).Scan(&id); err != nil {
		log.Printf("insert deploy event for stack %q, service %q: %v", e.StackName, e.ServiceName, err)
		return func(string, string, error) {}, 0
	}
	return func(oldDigest, newDigest string, err error) {
		status, msg := "success", ""
		if err != nil {
			status, msg = "failed", "deployment failed"
		}
		_, e := d.Exec(`UPDATE deploy_events SET status=?, old_image_digest=?, new_image_digest=?,
			error_message=?, finished_at=CURRENT_TIMESTAMP WHERE id=?`,
			status, oldDigest, newDigest, msg, id)
		if e != nil {
			log.Printf("deploy event %d: %v", id, e)
		}
	}, id
}

func (d *DB) RecentDeploys(limit int, beforeID int64) ([]DeployEvent, error) {
	return d.deploys(nil, nil, limit, beforeID)
}

type DeploymentTimes struct {
	Services map[string]*time.Time
	Stacks   map[string]*time.Time
}

func (d *DB) LastDeployments(ctx context.Context) (DeploymentTimes, error) {
	times := DeploymentTimes{Services: map[string]*time.Time{}, Stacks: map[string]*time.Time{}}
	rows, err := d.QueryContext(ctx, `SELECT service_name, stack_name, MAX(unixepoch(finished_at))
		FROM deploy_events WHERE status = 'success' AND finished_at IS NOT NULL
		GROUP BY service_name, stack_name`)
	if err != nil {
		return times, err
	}
	defer rows.Close()
	for rows.Next() {
		var service, stack string
		var seconds int64
		if err := rows.Scan(&service, &stack, &seconds); err != nil {
			return times, err
		}
		finished := time.Unix(seconds, 0).UTC()
		if service != "" {
			if previous := times.Services[service]; previous == nil || finished.After(*previous) {
				times.Services[service] = &finished
			}
		} else if stack != "" {
			times.Stacks[stack] = &finished
		}
	}
	return times, rows.Err()
}

func (t DeploymentTimes) ForService(service, stack string) *time.Time {
	direct, group := t.Services[service], t.Stacks[stack]
	if direct == nil || (group != nil && group.After(*direct)) {
		return group
	}
	return direct
}

func (d *DB) LastServiceDeployment(ctx context.Context, service, stack string) (*time.Time, error) {
	var seconds sql.NullInt64
	err := d.QueryRowContext(ctx, `SELECT MAX(at) FROM (
		SELECT MAX(unixepoch(finished_at)) AS at FROM deploy_events
		WHERE status = 'success' AND finished_at IS NOT NULL AND service_name = ?
		UNION ALL
		SELECT MAX(unixepoch(finished_at)) FROM deploy_events
		WHERE status = 'success' AND finished_at IS NOT NULL AND service_name = '' AND stack_name = ? AND stack_name != ''
	)`, service, stack).Scan(&seconds)
	if err != nil || !seconds.Valid {
		return nil, err
	}
	finished := time.Unix(seconds.Int64, 0).UTC()
	return &finished, nil
}

// DeploysFor returns the history of one service, including redeploys of the
// whole stack it belongs to.
func (d *DB) DeploysFor(service, stack string, limit int, beforeID int64) ([]DeployEvent, error) {
	return d.deploys([]string{`(service_name = ? OR (stack_name = ? AND stack_name != ''))`},
		[]any{service, stack}, limit, beforeID)
}

func (d *DB) deploys(filters []string, args []any, limit int, beforeID int64) ([]DeployEvent, error) {
	if beforeID != 0 {
		filters = append(filters, "id < ?")
		args = append(args, beforeID)
	}
	var where string
	if len(filters) > 0 {
		where = "WHERE " + strings.Join(filters, " AND ")
	}
	rows, err := d.Query(`SELECT id, service_name, stack_name, trigger_source, old_image_digest,
		new_image_digest, status, triggered_by, started_at, finished_at, error_message
		FROM deploy_events `+where+` ORDER BY id DESC LIMIT ?`,
		append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("list deploy events: %w", err)
	}
	defer rows.Close()
	var out []DeployEvent
	for rows.Next() {
		var e DeployEvent
		if err := rows.Scan(&e.ID, &e.ServiceName, &e.StackName, &e.Source, &e.OldDigest,
			&e.NewDigest, &e.Status, &e.TriggeredBy, &e.StartedAt, &e.FinishedAt, &e.ErrorMessage); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

type Stack struct {
	Name         string
	Compose      string
	Environment  string
	RegistryHost string
	UpdatedBy    string
	UpdatedAt    time.Time
}

func (d *DB) SaveStack(s Stack) error {
	_, err := d.Exec(`INSERT INTO stacks (name, compose, environment, updated_by, registry_host, updated_at)
		VALUES (?,?,?,?,?,CURRENT_TIMESTAMP)
		ON CONFLICT(name) DO UPDATE SET compose=excluded.compose,
			environment=excluded.environment, updated_by=excluded.updated_by,
			registry_host=excluded.registry_host, updated_at=CURRENT_TIMESTAMP`,
		s.Name, s.Compose, s.Environment, s.UpdatedBy, s.RegistryHost)
	return err
}

// Stack returns the stored compose file, if the stack was deployed from the panel.
func (d *DB) Stack(name string) (Stack, bool, error) {
	var s Stack
	err := d.QueryRow(`SELECT name, compose, environment, updated_by, updated_at, registry_host FROM stacks WHERE name=?`,
		name).Scan(&s.Name, &s.Compose, &s.Environment, &s.UpdatedBy, &s.UpdatedAt, &s.RegistryHost)
	if errors.Is(err, sql.ErrNoRows) {
		return Stack{}, false, nil
	}
	if err != nil {
		return Stack{}, false, fmt.Errorf("read stack %q: %w", name, err)
	}
	return s, true, nil
}

func (d *DB) StackNames(ctx context.Context) (map[string]bool, error) {
	rows, err := d.QueryContext(ctx, `SELECT name FROM stacks`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names[name] = true
	}
	return names, rows.Err()
}

func (d *DB) DeleteStack(name string) error {
	_, err := d.Exec(`DELETE FROM stacks WHERE name=?`, name)
	return err
}

// FirewallPeers are the addresses of servers that were allowed to join and
// have not yet appeared in the swarm.
func (d *DB) FirewallPeers() ([]FirewallPeer, error) {
	rows, err := d.Query(`SELECT address, created_at FROM firewall_peers ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FirewallPeer
	for rows.Next() {
		var p FirewallPeer
		if err := rows.Scan(&p.Address, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type FirewallPeer struct {
	Address   string
	CreatedAt time.Time
}

func (d *DB) AddFirewallPeer(address string) error {
	_, err := d.Exec(`INSERT INTO firewall_peers (address) VALUES (?)
		ON CONFLICT(address) DO UPDATE SET created_at = CURRENT_TIMESTAMP`, address)
	return err
}

func (d *DB) DeleteFirewallPeer(address string) error {
	_, err := d.Exec(`DELETE FROM firewall_peers WHERE address = ?`, address)
	return err
}

// PruneFirewallPeers drops what is older than max and what Swarm knows now.
func (d *DB) PruneFirewallPeers(max time.Duration, known map[string]bool) error {
	peers, err := d.FirewallPeers()
	if err != nil {
		return err
	}
	for _, p := range peers {
		if known[p.Address] || time.Since(p.CreatedAt) > max {
			if err := d.DeleteFirewallPeer(p.Address); err != nil {
				return err
			}
		}
	}
	return nil
}

type FirewallPort struct {
	Port  int
	Proto string
	Note  string
}

func (d *DB) FirewallPorts() ([]FirewallPort, error) {
	rows, err := d.Query(`SELECT port, proto, note FROM firewall_ports ORDER BY port, proto`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FirewallPort
	for rows.Next() {
		var p FirewallPort
		if err := rows.Scan(&p.Port, &p.Proto, &p.Note); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (d *DB) AddFirewallPort(p FirewallPort) error {
	_, err := d.Exec(`INSERT INTO firewall_ports (port, proto, note) VALUES (?, ?, ?)
		ON CONFLICT(port, proto) DO UPDATE SET note = excluded.note`, p.Port, p.Proto, p.Note)
	return err
}

func (d *DB) DeleteFirewallPort(port int, proto string) error {
	_, err := d.Exec(`DELETE FROM firewall_ports WHERE port = ? AND proto = ?`, port, proto)
	return err
}

// SeedFirewallPorts copies the installer's list in the first time only, so that
// a port removed on the Ports page does not come back with the next start.
func (d *DB) SeedFirewallPorts(ports []FirewallPort) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.Exec(`INSERT OR IGNORE INTO settings (key, value) VALUES ('firewall_seeded', '1')`)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		for _, p := range ports {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO firewall_ports (port, proto, note) VALUES (?, ?, ?)`, p.Port, p.Proto, p.Note); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
