package store

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Roles in ascending order of privilege.
const (
	RoleViewer   = "viewer"   // read services, logs and history
	RoleOperator = "operator" // + update services and stacks
	RoleAdmin    = "admin"    // + webhooks, Traefik labels, users, tokens
)

var rank = map[string]int{RoleViewer: 1, RoleOperator: 2, RoleAdmin: 3}

// AtLeast reports whether role have satisfies the required role need.
func AtLeast(have, need string) bool { return rank[need] > 0 && rank[have] >= rank[need] }

func ValidRole(r string) bool { return rank[r] > 0 }

// PBKDF2-SHA256 from the stdlib, no bcrypt dependency. The iteration count is
// stored in the hash, so raising it keeps old hashes valid.
const pbkdf2Iter = 600_000

func HashPassword(password string) (string, error) {
	iterations := pbkdf2Iter
	// Fewer iterations keep tests fast, and each hash records its own count.
	if testing.Testing() {
		iterations = 1_000
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, iterations, 32)
	if err != nil {
		return "", err
	}
	b64 := base64.RawStdEncoding.EncodeToString
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", iterations, b64(salt), b64(key)), nil
}

func CheckPassword(hash, password string) bool {
	parts := strings.Split(hash, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 1 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil || len(want) == 0 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iter, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

type User struct {
	ID       int64
	Username string
	Role     string
}

var ErrNoUser = errors.New("wrong username or password")
var ErrLastAdmin = errors.New("this is the last admin — appoint another one first")

func (d *DB) CreateUser(username, password, role string) (User, error) {
	if !ValidRole(role) {
		return User{}, fmt.Errorf("unknown role %q", role)
	}
	if username == "" {
		return User{}, errors.New("empty username")
	}
	if len(password) < 8 {
		return User{}, errors.New("password shorter than 8 characters")
	}
	hash, err := HashPassword(password)
	if err != nil {
		return User{}, err
	}
	res, err := d.Exec(`INSERT INTO users (username, password_hash, role) VALUES (?,?,?)`,
		username, hash, role)
	if err != nil {
		return User{}, err
	}
	id, _ := res.LastInsertId()
	return User{ID: id, Username: username, Role: role}, nil
}

func (d *DB) SetPassword(id int64, password string) error {
	if len(password) < 8 {
		return errors.New("password shorter than 8 characters")
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE users SET password_hash=? WHERE id=?`, hash, id)
	return err
}

func (d *DB) DeleteUser(id int64) error {
	return d.changeAdmin(id, `DELETE FROM users WHERE id=?`, id)
}

func (d *DB) Users() ([]User, error) {
	rows, err := d.Query(`SELECT id, username, role FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Username, &u.Role); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (d *DB) UserByID(id int64) (User, bool) {
	var u User
	err := d.QueryRow(`SELECT id, username, role FROM users WHERE id=?`, id).Scan(&u.ID, &u.Username, &u.Role)
	return u, err == nil
}

func (d *DB) CountUsers() (int, error) {
	var n int
	return n, d.QueryRow(`SELECT count(*) FROM users`).Scan(&n)
}

// changeAdmin keeps the last-admin check and the write in the same transaction.
func (d *DB) changeAdmin(id int64, query string, args ...any) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var admins int
	var role string
	if err := tx.QueryRow(`SELECT (SELECT count(*) FROM users WHERE role='admin'),
		coalesce((SELECT role FROM users WHERE id=?), '')`, id).Scan(&admins, &role); err != nil {
		return err
	}
	if role == RoleAdmin && admins < 2 {
		return ErrLastAdmin
	}
	if _, err := tx.Exec(query, args...); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) SetRole(id int64, role string) error {
	if !ValidRole(role) {
		return fmt.Errorf("unknown role %q", role)
	}
	if role != RoleAdmin {
		return d.changeAdmin(id, `UPDATE users SET role=? WHERE id=?`, role, id)
	}
	_, err := d.Exec(`UPDATE users SET role=? WHERE id=?`, role, id)
	return err
}

func (d *DB) Authenticate(username, password string) (User, error) {
	var u User
	var hash string
	err := d.QueryRow(`SELECT id, username, role, password_hash FROM users WHERE username=?`,
		username).Scan(&u.ID, &u.Username, &u.Role, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		// Hash even for a missing user, otherwise response timing leaks which
		// usernames exist.
		CheckPassword(dummyHash, password)
		return User{}, ErrNoUser
	}
	if err != nil {
		return User{}, err
	}
	if !CheckPassword(hash, password) {
		return User{}, ErrNoUser
	}
	return u, nil
}

// dummyHash never matches but costs the same to verify.
var dummyHash = func() string {
	h, _ := HashPassword("-")
	return h
}()

type Token struct {
	ID        int64
	UserID    int64
	Username  string
	Name      string
	Role      string // the token's own role; empty means inherit the user's
	ExpiresAt sql.NullTime
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return base64.RawStdEncoding.EncodeToString(sum[:])
}

// CreateToken returns the token value and its row ID. Only the hash is stored.
func (d *DB) CreateToken(userID int64, name, role string, ttl time.Duration) (string, int64, error) {
	if role != "" && !ValidRole(role) {
		return "", 0, fmt.Errorf("unknown role %q", role)
	}
	token := NewToken()
	var expires, expiresKey any
	if ttl != 0 {
		at := time.Now().Add(ttl).UTC()
		expires, expiresKey = at, at.Format(tokenExpiryKeyFormat)
	}
	result, err := d.Exec(`INSERT INTO api_tokens (user_id, name, token_hash, role, expires_at, expires_at_key) VALUES (?,?,?,?,?,?)`,
		userID, name, hashToken(token), role, expires, expiresKey)
	if err != nil {
		return "", 0, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return "", 0, fmt.Errorf("read new token ID: %w", err)
	}
	return token, id, nil
}

// UserByToken returns the user carrying the token's effective role.
func (d *DB) UserByToken(token string) (User, error) {
	u, _, err := d.UserByTokenWithID(token)
	return u, err
}

func (d *DB) UserByTokenWithID(token string) (User, int64, error) {
	var u User
	var tokenID int64
	var tokenRole string
	var expires sql.NullTime
	err := d.QueryRow(`SELECT u.id, u.username, u.role, t.id, t.role, t.expires_at
		FROM api_tokens t JOIN users u ON u.id = t.user_id WHERE t.token_hash = ?`,
		hashToken(token)).Scan(&u.ID, &u.Username, &u.Role, &tokenID, &tokenRole, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, 0, ErrNoUser
	}
	if err != nil {
		return User{}, 0, fmt.Errorf("look up token: %w", err)
	}
	if expires.Valid && expires.Time.Before(time.Now()) {
		return User{}, 0, ErrNoUser
	}
	// A token may narrow the user's rights, never widen them.
	if tokenRole != "" && !AtLeast(tokenRole, u.Role) {
		u.Role = tokenRole
	}
	return u, tokenID, nil
}

// RevokeSessions ends the user's browser sessions. Named API tokens stay: they
// belong to CI, and an admin revokes them one by one.
func (d *DB) RevokeSessions(userID int64) error {
	_, err := d.Exec(`DELETE FROM api_tokens WHERE user_id=? AND name=''`, userID)
	return err
}

func (d *DB) DeleteNamedToken(id int64) (bool, error) {
	return deleted(d.Exec(`DELETE FROM api_tokens WHERE id=? AND name != ''`, id))
}

func (d *DB) DeleteTokenByValue(token string) error {
	_, err := d.Exec(`DELETE FROM api_tokens WHERE token_hash=?`, hashToken(token))
	return err
}

// Tokens lists named tokens only — browser sessions stay out of this list.
func (d *DB) Tokens() ([]Token, error) {
	rows, err := d.Query(`SELECT t.id, t.user_id, u.username, t.name, t.role, t.expires_at
		FROM api_tokens t JOIN users u ON u.id = t.user_id WHERE t.name != '' ORDER BY t.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Token
	for rows.Next() {
		var t Token
		if err := rows.Scan(&t.ID, &t.UserID, &t.Username, &t.Name, &t.Role, &t.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (d *DB) RunTokenCleanup(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := d.PurgeExpiredTokens(ctx); err != nil && ctx.Err() == nil {
				log.Printf("purging expired tokens: %v", err)
			}
			if err := d.PurgeAuditEvents(ctx); err != nil && ctx.Err() == nil {
				log.Print(err)
			}
		}
	}
}

const tokenExpiryKeyFormat = "2006-01-02T15:04:05.000000000Z"

func (d *DB) PurgeExpiredTokens(ctx context.Context) error {
	_, err := d.ExecContext(ctx, `DELETE FROM api_tokens WHERE expires_at_key < ?`, time.Now().UTC().Format(tokenExpiryKeyFormat))
	return err
}

const missingTokenExpiryKey = `expires_at_key IS NULL AND expires_at IS NOT NULL`

func (d *DB) repairTokenExpiryKeys() error {
	var missing bool
	if err := d.QueryRow(`SELECT EXISTS (SELECT 1 FROM api_tokens WHERE ` + missingTokenExpiryKey + `)`).Scan(&missing); err != nil || !missing {
		return err
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := backfillTokenExpiryKeys(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func backfillTokenExpiryKeys(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT id, expires_at FROM api_tokens WHERE ` + missingTokenExpiryKey)
	if err != nil {
		return err
	}
	defer rows.Close()

	type tokenExpiryKey struct {
		id  int64
		key string
	}
	var keys []tokenExpiryKey
	for rows.Next() {
		var id int64
		var value any
		if err := rows.Scan(&id, &value); err != nil {
			return err
		}
		if expires := tokenExpiry(value); !expires.IsZero() {
			keys = append(keys, tokenExpiryKey{id, expires.UTC().Format(tokenExpiryKeyFormat)})
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(keys) == 0 {
		return nil
	}
	stmt, err := tx.Prepare(`UPDATE api_tokens SET expires_at_key = ? WHERE id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, row := range keys {
		if _, err := stmt.Exec(row.key, row.id); err != nil {
			return err
		}
	}
	return nil
}

func tokenExpiry(value any) time.Time {
	switch v := value.(type) {
	case time.Time:
		return v
	case string:
		// Legacy Go timestamps can contain a zone name SQLite's driver cannot parse.
		parts := strings.Fields(v)
		if len(parts) >= 3 {
			expiry, _ := time.Parse("2006-01-02 15:04:05 -0700", strings.Join(parts[:3], " "))
			return expiry
		}
	}
	return time.Time{}
}
