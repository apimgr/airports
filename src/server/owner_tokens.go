package server

import (
	"bufio"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/apimgr/airports/src/common/i18n"
	"github.com/apimgr/airports/src/config"
	dbpkg "github.com/apimgr/airports/src/db"
	"github.com/apimgr/airports/src/logging"
	"github.com/go-chi/chi/v5"
)

const (
	ownerTokenCookieName        = "airports_owner_token_qwhzkfta"
	ownerTokenLegacyCookieName  = "airports_owner_token_6kP9qV2x"
	ownerTokenViewCookieName    = "airports_token_view"
	ownerTokenNoticeCookieName  = "airports_token_notice"
	ownerTokenAlphabet          = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	encryptionKeyPreviousPrefix = "airports-encryption-key-previous:v1:"
)

var (
	errOwnerTokenUnauthorized = errors.New("owner token authorization failed")
	errOwnerTokenInput        = errors.New("invalid token management input")
	errOwnerTokenConflict     = errors.New("owner token conflicts with existing state")
)

// ownerTokenRecord contains the public token metadata returned to the owner.
type ownerTokenRecord struct {
	ID             string `json:"id"`
	Kind           string `json:"kind"`
	Name           string `json:"name,omitempty"`
	Scope          string `json:"scope"`
	Prefix         string `json:"prefix"`
	CreatedAt      int64  `json:"created_at"`
	LastUsedAt     *int64 `json:"last_used_at,omitempty"`
	ExpiresAt      *int64 `json:"expires_at,omitempty"`
	Status         string `json:"status"`
	Masked         string `json:"masked"`
	CreatedLabel   string `json:"-"`
	LastUsedLabel  string `json:"-"`
	ExpiresLabel   string `json:"-"`
	ExpiryChoice   string `json:"-"`
	ExpiresOnInput string `json:"-"`
}

// ownerTokenIdentity identifies the operator token or a validated owner token.
type ownerTokenIdentity struct {
	ID     string
	Owner  string
	Kind   string
	Scope  string
	Prefix string
}

func canManageOwnerTokens(identity *ownerTokenIdentity) bool {
	return identity != nil && (identity.Kind == "primary" || identity.Kind == "operator")
}

type ownerTokenDB interface {
	Exec(string, ...any) (sql.Result, error)
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

func (s *Server) ensureOwnerTokenSchema() error {
	if s.config != nil {
		return ensureOwnerTokenSchemaWithCookieMaxAge(s.db, s.config.Server.Tokens.CookieMaxAge)
	}
	return ensureOwnerTokenSchema(s.db)
}

// InitializeOwnerTokenSchema prepares owner identity storage during server startup.
func InitializeOwnerTokenSchema(db dbpkg.Handle, cookieMaxAge ...string) error {
	if len(cookieMaxAge) > 0 {
		return ensureOwnerTokenSchemaWithCookieMaxAge(db, cookieMaxAge[0])
	}
	return ensureOwnerTokenSchema(db)
}

func ensureOwnerTokenSchema(db dbpkg.Handle) error {
	return ensureOwnerTokenSchemaWithCookieMaxAge(db, config.DefaultApplicationConfig().Server.Tokens.CookieMaxAge)
}

func ensureOwnerTokenSchemaWithCookieMaxAge(db dbpkg.Handle, cookieMaxAge string) error {
	if db == nil {
		return errors.New("owner token database is unavailable")
	}
	statements := []string{
		`CREATE TABLE IF NOT EXISTS owners (
			id TEXT PRIMARY KEY,
			created_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
			last_seen_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now'))
		)`,
		`CREATE TABLE IF NOT EXISTS api_tokens (
			id TEXT PRIMARY KEY,
			owner_id TEXT NOT NULL REFERENCES owners(id) ON DELETE CASCADE,
			kind TEXT NOT NULL CHECK (kind IN ('primary', 'linked')),
			name TEXT,
			scope TEXT NOT NULL DEFAULT 'read-write' CHECK (scope IN ('read', 'read-write', 'global')),
			token_hash TEXT NOT NULL UNIQUE,
			token_prefix TEXT NOT NULL,
			token_last4 TEXT NOT NULL,
			token_enc TEXT NOT NULL,
			created_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
			rotated_at INTEGER,
			expires_at INTEGER,
			last_used_at INTEGER,
			revoked_at INTEGER,
			revoked_reason TEXT
		)`,
		`CREATE TABLE IF NOT EXISTS owner_cookie_migrations (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			started_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS server_state (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_api_tokens_primary ON api_tokens(owner_id) WHERE kind = 'primary' AND revoked_at IS NULL`,
		`CREATE INDEX IF NOT EXISTS idx_api_tokens_hash ON api_tokens(token_hash)`,
		`CREATE INDEX IF NOT EXISTS idx_api_tokens_prefix ON api_tokens(token_prefix)`,
		`CREATE INDEX IF NOT EXISTS idx_api_tokens_owner ON api_tokens(owner_id)`,
		`CREATE INDEX IF NOT EXISTS idx_api_tokens_active ON api_tokens(revoked_at) WHERE revoked_at IS NULL`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_api_tokens_linked_name ON api_tokens(owner_id, name) WHERE kind = 'linked' AND revoked_at IS NULL`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			return fmt.Errorf("create owner token schema: %w", err)
		}
	}
	columns, err := db.Query(`PRAGMA table_info(api_tokens)`)
	if err != nil {
		return fmt.Errorf("inspect owner token schema: %w", err)
	}
	hasScope := false
	for columns.Next() {
		var cid, notNull, primaryKey int
		var name, typeName string
		var defaultValue any
		if err := columns.Scan(&cid, &name, &typeName, &notNull, &defaultValue, &primaryKey); err != nil {
			_ = columns.Close()
			return fmt.Errorf("read owner token schema: %w", err)
		}
		if name == "scope" {
			hasScope = true
		}
	}
	if err := columns.Err(); err != nil {
		_ = columns.Close()
		return fmt.Errorf("read owner token schema: %w", err)
	}
	if err := columns.Close(); err != nil {
		return fmt.Errorf("close owner token schema: %w", err)
	}
	if !hasScope {
		if _, err := db.Exec(`ALTER TABLE api_tokens ADD COLUMN scope TEXT NOT NULL DEFAULT 'read-write' CHECK (scope IN ('read', 'read-write', 'global'))`); err != nil {
			return fmt.Errorf("add owner token scope: %w", err)
		}
		if _, err := db.Exec(`UPDATE api_tokens SET scope = 'global' WHERE kind = 'primary'`); err != nil {
			return fmt.Errorf("upgrade primary token scopes: %w", err)
		}
	}
	if _, err := ownerTokenIDColumn(db); err != nil {
		return fmt.Errorf("migrate owner token identifiers: %w", err)
	}
	if _, err := db.Exec(`INSERT INTO owner_cookie_migrations(id, started_at) VALUES(1, ?) ON CONFLICT(id) DO NOTHING`, time.Now().UTC().Unix()); err != nil {
		return fmt.Errorf("record owner cookie migration start: %w", err)
	}
	var startedAt int64
	if err := db.QueryRow(`SELECT started_at FROM owner_cookie_migrations WHERE id = 1`).Scan(&startedAt); err != nil {
		return fmt.Errorf("read owner cookie migration start: %w", err)
	}
	started := time.Unix(startedAt, 0).UTC()
	window, err := json.Marshal(struct {
		StartedAt string `json:"started_at"`
		ExpiresAt string `json:"expires_at"`
	}{started.Format(time.RFC3339), started.Add(time.Duration(ownerCookieMaxAge(cookieMaxAge)) * time.Second).Format(time.RFC3339)})
	if err != nil {
		return fmt.Errorf("encode owner cookie migration window: %w", err)
	}
	if _, err := db.Exec(`INSERT INTO server_state(key, value) VALUES('owner_cookie_legacy_window', ?) ON CONFLICT(key) DO NOTHING`, string(window)); err != nil {
		return fmt.Errorf("record owner cookie migration window: %w", err)
	}
	if _, err := db.Exec(`INSERT INTO owners(id) VALUES('system') ON CONFLICT(id) DO NOTHING`); err != nil {
		return fmt.Errorf("create system owner: %w", err)
	}
	if _, err := db.Exec(`ALTER TABLE api_tokens ADD COLUMN token_last4 TEXT NOT NULL DEFAULT ''`); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		return fmt.Errorf("add owner token last-four metadata: %w", err)
	}
	if columnExists(db, "api_tokens", "token_suffix") {
		if _, err := db.Exec(`UPDATE api_tokens SET token_last4 = token_suffix WHERE token_last4 = '' AND token_suffix <> ''`); err != nil {
			return fmt.Errorf("migrate owner token last-four metadata: %w", err)
		}
	}
	return nil
}

func columnExists(database ownerTokenDB, table, wanted string) bool {
	rows, err := database.Query(`PRAGMA table_info("` + strings.ReplaceAll(table, `"`, `""`) + `")`)
	if err != nil {
		return false
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, kind string
		var defaultValue any
		if rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &primaryKey) == nil && name == wanted {
			return true
		}
	}
	return false
}

// ownerTokenIDColumn migrates legacy integer token keys to opaque public IDs
// while retaining the integer primary key as an internal database detail.
func ownerTokenIDColumn(database ownerTokenDB) (string, error) {
	rows, err := database.Query(`PRAGMA table_info(api_tokens)`)
	if err != nil {
		return "", err
	}
	var idType string
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, kind string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &primaryKey); err != nil {
			_ = rows.Close()
			return "", err
		}
		if name == "id" {
			idType = strings.ToUpper(kind)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return "", err
	}
	if err := rows.Close(); err != nil {
		return "", err
	}
	if idType != "INTEGER" {
		return "id", nil
	}
	if _, err := database.Exec(`ALTER TABLE api_tokens ADD COLUMN public_id TEXT`); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		return "", fmt.Errorf("add public token identifier: %w", err)
	}
	if _, err := database.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_api_tokens_public_id ON api_tokens(public_id)`); err != nil {
		return "", fmt.Errorf("index public token identifier: %w", err)
	}
	rows, err = database.Query(`SELECT id FROM api_tokens WHERE public_id IS NULL OR public_id = ''`)
	if err != nil {
		return "", err
	}
	var legacyIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return "", err
		}
		legacyIDs = append(legacyIDs, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return "", err
	}
	if err := rows.Close(); err != nil {
		return "", err
	}
	for _, id := range legacyIDs {
		publicID, err := uuid.NewV7()
		if err != nil {
			return "", fmt.Errorf("generate public token identifier: %w", err)
		}
		if _, err := database.Exec(`UPDATE api_tokens SET public_id = ? WHERE id = ? AND (public_id IS NULL OR public_id = '')`, publicID.String(), id); err != nil {
			return "", fmt.Errorf("backfill public token identifier: %w", err)
		}
	}
	return "public_id", nil
}

func newOwnerTokenID() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", fmt.Errorf("generate owner token identifier: %w", err)
	}
	return id.String(), nil
}

func validOwnerTokenID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id.Version() == 7 && id.String() == value
}

func insertOwnerToken(database ownerTokenDB, owner, kind, name, scope, token, ciphertext string, expires any) error {
	column, err := ownerTokenIDColumn(database)
	if err != nil {
		return err
	}
	id, err := newOwnerTokenID()
	if err != nil {
		return err
	}
	if column == "public_id" {
		_, err = database.Exec(`INSERT INTO api_tokens (public_id, owner_id, kind, name, scope, token_hash, token_prefix, token_last4, token_enc, expires_at) VALUES (?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?)`, id, owner, kind, name, scope, tokenHash(token), tokenDisplayPrefix(token), tokenDisplaySuffix(token), ciphertext, expires)
		return err
	}
	_, err = database.Exec(`INSERT INTO api_tokens (id, owner_id, kind, name, scope, token_hash, token_prefix, token_last4, token_enc, expires_at) VALUES (?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?)`, id, owner, kind, name, scope, tokenHash(token), tokenDisplayPrefix(token), tokenDisplaySuffix(token), ciphertext, expires)
	return err
}

func (s *Server) tokenIDColumn() (string, error) {
	return ownerTokenIDColumn(s.db)
}

// OwnerTokenSummary contains CLI-safe owner-token metadata and never includes
// the token value or its encrypted copy.
type OwnerTokenSummary struct {
	OwnerID   string `json:"owner_id"`
	Prefix    string `json:"prefix"`
	Kind      string `json:"kind"`
	Name      string `json:"name,omitempty"`
	CreatedAt int64  `json:"created_at"`
	LastUsed  *int64 `json:"last_used_at,omitempty"`
	Status    string `json:"status"`
}

// ListOwnerTokens returns token metadata for the maintenance CLI without
// exposing raw or encrypted token values.
func ListOwnerTokens(db dbpkg.Handle) (items []OwnerTokenSummary, resultErr error) {
	if err := ensureOwnerTokenSchema(db); err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT owner_id, token_prefix, kind, COALESCE(name,''), created_at, last_used_at, expires_at, revoked_at
		FROM api_tokens ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := rows.Close(); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("close owner token rows: %w", err))
		}
	}()
	items = make([]OwnerTokenSummary, 0)
	now := time.Now().Unix()
	for rows.Next() {
		var item OwnerTokenSummary
		var lastUsed, expires, revoked sql.NullInt64
		if err := rows.Scan(&item.OwnerID, &item.Prefix, &item.Kind, &item.Name, &item.CreatedAt, &lastUsed, &expires, &revoked); err != nil {
			return nil, err
		}
		if lastUsed.Valid {
			value := lastUsed.Int64
			item.LastUsed = &value
		}
		switch {
		case revoked.Valid:
			item.Status = "revoked"
		case expires.Valid && expires.Int64 <= now:
			item.Status = "expired"
		default:
			item.Status = "active"
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// RevokeOwnerTokenByPrefix revokes a token by its displayed prefix. Revoking
// a primary token revokes all tokens belonging to that owner.
func RevokeOwnerTokenByPrefix(db dbpkg.Handle, prefix string) error {
	return RevokeOwnerTokenByPrefixWithAudit(db, prefix, nil, "api", "")
}

// RevokeOwnerTokenByPrefixWithAudit revokes by the displayed prefix and writes
// the required token.revoked event when a configured log writer is supplied.
func RevokeOwnerTokenByPrefixWithAudit(db dbpkg.Handle, prefix string, auditWriter interface {
	WriteAudit(logging.AuditCategory, string) error
}, source, actorIP string,
) error {
	if err := ensureOwnerTokenSchema(db); err != nil {
		return err
	}
	prefix = strings.TrimSpace(prefix)
	if len(prefix) != 12 || !strings.HasPrefix(prefix, "own_") {
		return errOwnerTokenInput
	}
	var owner, kind string
	if err := db.QueryRow(`SELECT owner_id, kind FROM api_tokens WHERE token_prefix = ? AND revoked_at IS NULL`, prefix).Scan(&owner, &kind); err != nil {
		return errOwnerTokenUnauthorized
	}
	if kind == "primary" {
		tokenCount, resourceCount, err := deleteOwnerTokenIdentity(db, owner)
		if err == nil {
			writeOwnerTokenAuditEntry(auditWriter, "revoked", owner, prefix, "owner", tokenCount, resourceCount, source, auditActor(source, owner), actorIP)
		}
		return err
	}
	now := time.Now().Unix()
	_, err := db.Exec(`UPDATE api_tokens SET revoked_at = ?, revoked_reason = 'operator_action' WHERE token_prefix = ? AND revoked_at IS NULL`, now, prefix)
	if err == nil {
		writeOwnerTokenAuditEntry(auditWriter, "revoked", owner, prefix, "token", 1, 0, source, auditActor(source, owner), actorIP)
	}
	return err
}

func deleteOwnerTokenIdentity(db dbpkg.Handle, owner string) (tokenCount, resourceCount int, resultErr error) {
	if err := dbpkg.Transaction(context.Background(), db, func(tx *dbpkg.TransactionHandle) error {
		deletedResources, err := dbpkg.DeleteOwnerResources(tx, owner)
		if err != nil {
			return err
		}
		resourceCount = int(deletedResources)
		if err := tx.QueryRow(`SELECT COUNT(*) FROM api_tokens WHERE owner_id = ?`, owner).Scan(&tokenCount); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM api_tokens WHERE owner_id = ?`, owner); err != nil {
			return err
		}
		result, err := tx.Exec(`DELETE FROM owners WHERE id = ?`, owner)
		if err != nil {
			return err
		}
		deletedOwners, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if deletedOwners != 1 {
			return errors.New("owner record disappeared during deletion")
		}
		return nil
	}); err != nil {
		return 0, 0, err
	}
	return tokenCount, resourceCount, nil
}

func ownerTokenRevocationDetails(db dbpkg.Handle, owner string) (tokenCount, linkedCount int, resourceCount int64, last4 string, resultErr error) {
	if err := db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(CASE WHEN kind = 'linked' THEN 1 ELSE 0 END), 0), COALESCE(MAX(CASE WHEN kind = 'primary' THEN token_last4 ELSE '' END), '') FROM api_tokens WHERE owner_id = ?`, owner).Scan(&tokenCount, &linkedCount, &last4); err != nil {
		return 0, 0, 0, "", err
	}
	resourceCount, err := dbpkg.CountOwnerResources(db, owner)
	if err != nil {
		return 0, 0, 0, "", err
	}
	return tokenCount, linkedCount, resourceCount, last4, nil
}

func CountOwnerResources(database dbpkg.Handle, owner string) (int64, error) {
	return dbpkg.CountOwnerResources(database, owner)
}

func writeOwnerTokenAuditEntry(writer interface {
	WriteAudit(logging.AuditCategory, string) error
}, event, owner, prefix, scope string, tokenCount, resourceCount int, source, actor, actorIP string,
) {
	if writer == nil {
		return
	}
	line := fmt.Sprintf("event=token.%s owner_id=%q token_prefix=%q scope=%q token_count=%d resource_count=%d actor=%q source=%q details_source=%q ip=%q", event, owner, prefix, scope, tokenCount, resourceCount, actor, source, source, actorIP)
	writeOwnerTokenAuditLine(writer, line)
}

func writeOwnerTokenAuditLine(writer interface {
	WriteAudit(logging.AuditCategory, string) error
}, line string,
) {
	if writer != nil {
		if err := writer.WriteAudit(logging.AuditCategorySecurity, line); err != nil {
			log.Printf("Warning: failed to write token audit event: %v", err)
		}
	}
}

func auditActor(source, owner string) string {
	if source == "cli" {
		return "operator"
	}
	return "owner:" + owner
}

// CleanupOwnerTokenData applies the owner idle-purge policy. Airports has no
// owner-owned resource tables, so idle non-system owners have no resources
// and can be removed with their tokens; the reserved system owner is retained.
func CleanupOwnerTokenData(db dbpkg.Handle, idlePurgeDays int, now time.Time) (resultErr error) {
	return CleanupOwnerTokenDataContext(context.Background(), db, idlePurgeDays, now)
}

func CleanupOwnerTokenDataContext(ctx context.Context, db dbpkg.Handle, idlePurgeDays int, now time.Time) (resultErr error) {
	if err := ensureOwnerTokenSchema(db); err != nil {
		return err
	}
	if idlePurgeDays <= 0 {
		return nil
	}
	cutoff := now.Add(-time.Duration(idlePurgeDays) * 24 * time.Hour).Unix()
	return dbpkg.Transaction(ctx, db, func(tx *dbpkg.TransactionHandle) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM api_tokens WHERE owner_id IN (SELECT id FROM owners WHERE last_seen_at < ?)`, cutoff); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM owners WHERE id <> 'system' AND last_seen_at < ?`, cutoff); err != nil {
			return err
		}
		return nil
	})
}

// validateOwnerToken validates the operator token or an owner Bearer token and queues
// coalesced owner activity timestamps for the SQLite hot-counter flush.
func (s *Server) validateOwnerToken(raw string) (ownerID string, kind string, ok bool) {
	raw = strings.TrimSpace(raw)
	if s.operatorTokenMatches(raw) {
		return "system", "operator", true
	}
	if len(raw) != 36 || !strings.HasPrefix(raw, "own_") || s.ensureOwnerTokenSchema() != nil {
		return "", "", false
	}
	hash := tokenHash(raw)
	var identity ownerTokenIdentity
	idColumn, err := s.tokenIDColumn()
	if err != nil {
		return "", "", false
	}
	var expires sql.NullInt64
	var revoked sql.NullInt64
	var lastUsed sql.NullInt64
	var ownerLastSeen sql.NullInt64
	query := fmt.Sprintf("SELECT api_tokens.%s, api_tokens.owner_id, api_tokens.kind, api_tokens.token_prefix, api_tokens.scope, api_tokens.expires_at, api_tokens.revoked_at, api_tokens.last_used_at, owners.last_seen_at FROM api_tokens JOIN owners ON owners.id = api_tokens.owner_id WHERE api_tokens.token_hash = ?", idColumn)
	err = s.db.QueryRow(query, hash).
		Scan(&identity.ID, &identity.Owner, &identity.Kind, &identity.Prefix, &identity.Scope, &expires, &revoked, &lastUsed, &ownerLastSeen)
	now := time.Now()
	if err != nil || revoked.Valid || (expires.Valid && expires.Int64 <= now.Unix()) {
		return "", "", false
	}
	if s.rateLimiter != nil {
		s.rateLimiter.recordOwnerTokenUse(identity.ID, identity.Owner, idColumn, lastUsed, ownerLastSeen, now)
	}
	return identity.Owner, identity.Kind, true
}

func (s *Server) ownerTokenFromBearer(r *http.Request, primaryOnly bool) (*ownerTokenIdentity, bool) {
	raw := bearerCredential(r)
	if s.operatorTokenMatches(raw) {
		return &ownerTokenIdentity{Owner: "system", Kind: "operator", Scope: "global", Prefix: tokenDisplayPrefix(raw)}, true
	}
	ownerID, kind, ok := s.validateOwnerToken(raw)
	if !ok {
		return nil, false
	}
	var identity ownerTokenIdentity
	identity.Owner = ownerID
	identity.Kind = kind
	identity.Prefix = tokenDisplayPrefix(raw)
	if kind == "operator" {
		identity.Scope = "global"
		return &identity, true
	}
	idColumn, err := s.tokenIDColumn()
	if err != nil {
		return nil, false
	}
	if err := s.db.QueryRow(fmt.Sprintf(`SELECT %s, token_prefix, scope FROM api_tokens WHERE token_hash = ?`, idColumn), tokenHash(raw)).Scan(&identity.ID, &identity.Prefix, &identity.Scope); err != nil {
		return nil, false
	}
	if primaryOnly && identity.Kind != "primary" && identity.Kind != "operator" {
		return nil, false
	}
	return &identity, true
}

func (s *Server) rateLimitBearerIdentity(r *http.Request) string {
	path := r.URL.Path
	if path != "/api" && !strings.HasPrefix(path, "/api/") && path != "/mcp" && !strings.HasPrefix(path, "/mcp/") {
		return ""
	}
	raw := bearerCredential(r)
	if raw == "" || !s.validAPIBearer(r) {
		return ""
	}
	return "token:" + tokenHash(raw)
}

func (s *Server) ownerTokenFromCookie(r *http.Request) (*ownerTokenIdentity, string, bool) {
	cookie, err := s.ownerTokenCookie(r)
	if err != nil || cookie.Value == "" {
		return nil, "", false
	}
	ownerID, kind, ok := s.validateOwnerToken(cookie.Value)
	if !ok {
		return nil, cookie.Value, false
	}
	var identity ownerTokenIdentity
	identity.Owner, identity.Kind = ownerID, kind
	identity.Prefix = tokenDisplayPrefix(cookie.Value)
	if kind == "operator" {
		identity.Scope = "global"
		return &identity, cookie.Value, true
	}
	idColumn, err := s.tokenIDColumn()
	if err != nil {
		return nil, cookie.Value, false
	}
	if err := s.db.QueryRow(fmt.Sprintf(`SELECT %s, token_prefix FROM api_tokens WHERE token_hash = ?`, idColumn), tokenHash(cookie.Value)).Scan(&identity.ID, &identity.Prefix); err != nil {
		return nil, cookie.Value, false
	}
	return &identity, cookie.Value, identity.ID != ""
}

func (s *Server) issueOwnerToken() (ownerResult, tokenResult string, resultErr error) {
	if err := s.ensureOwnerTokenSchema(); err != nil {
		return "", "", err
	}
	ownerID, err := randomHexID(16)
	if err != nil {
		return "", "", err
	}
	token, err := newOwnerTokenValue()
	if err != nil {
		return "", "", err
	}
	ciphertext, err := s.encryptOwnerToken(token)
	if err != nil {
		return "", "", err
	}
	err = dbpkg.Transaction(context.Background(), s.db, func(tx *dbpkg.TransactionHandle) error {
		if _, err := tx.Exec(`INSERT INTO owners (id) VALUES (?)`, ownerID); err != nil {
			return err
		}
		if err := insertOwnerToken(tx, ownerID, "primary", "", "global", token, ciphertext, nil); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return "", "", err
	}
	return ownerID, token, nil
}

func (s *Server) encryptOwnerToken(token string) (string, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s.config.Server.Security.EncryptionKey))
	if err != nil || len(key) != 32 {
		return "", errors.New("owner token encryption key is invalid")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(token), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func (s *Server) decryptOwnerTokenWithFallback(encoded string, currentKey []byte) ([]byte, bool, error) {
	sealed, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, false, errors.New("owner token ciphertext is invalid")
	}
	plain, err := decryptOwnerTokenCiphertext(currentKey, sealed)
	if err == nil {
		return plain, false, nil
	}
	previousKey, err := s.previousEncryptionKey(currentKey)
	if err != nil {
		return nil, false, errors.New("owner token ciphertext is invalid")
	}
	plain, err = decryptOwnerTokenCiphertext(previousKey, sealed)
	if err != nil {
		return nil, false, errors.New("owner token ciphertext is invalid")
	}
	return plain, true, nil
}

func decryptOwnerTokenCiphertext(key, sealed []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(sealed) < gcm.NonceSize() {
		return nil, errors.New("owner token ciphertext is invalid")
	}
	nonce, ciphertext := sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():]
	return gcm.Open(nil, nonce, ciphertext, nil)
}

func (s *Server) previousEncryptionKey(currentKey []byte) ([]byte, error) {
	if s.db == nil {
		return nil, errors.New("previous encryption key is unavailable")
	}
	var wrapped []byte
	if err := s.db.QueryRow(`SELECT value FROM app_secrets WHERE name = 'encryption_key_previous'`).Scan(&wrapped); err != nil {
		return nil, err
	}
	wrapped = dbpkg.DecodeAppSecret("encryption_key_previous", wrapped)
	var expires string
	if err := s.db.QueryRow(`SELECT CAST(value AS TEXT) FROM app_secrets WHERE name = 'encryption_key_previous_until'`).Scan(&expires); err != nil {
		return nil, err
	}
	until, err := time.Parse(time.RFC3339, expires)
	if err != nil || !time.Now().Before(until) {
		return nil, errors.New("previous encryption key grace period expired")
	}
	encoded := strings.TrimSpace(string(wrapped))
	if !strings.HasPrefix(encoded, encryptionKeyPreviousPrefix) {
		return nil, errors.New("previous encryption key envelope has an unsupported format")
	}
	ciphertext, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, encryptionKeyPreviousPrefix))
	if err != nil {
		return nil, err
	}
	return decryptOwnerTokenCiphertext(currentKey, ciphertext)
}

func (s *Server) decryptOwnerTokenRow(id, encoded string) (string, error) {
	currentKey, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s.config.Server.Security.EncryptionKey))
	if err != nil || len(currentKey) != 32 {
		return "", errors.New("owner token encryption key is invalid")
	}
	plain, usedPrevious, err := s.decryptOwnerTokenWithFallback(encoded, currentKey)
	if err != nil {
		s.logOwnerTokenDecryptFailure(id)
		return "", err
	}
	if usedPrevious {
		reencrypted, err := s.encryptOwnerToken(string(plain))
		if err != nil {
			return "", err
		}
		idColumn, err := s.tokenIDColumn()
		if err != nil {
			return "", err
		}
		result, err := s.db.Exec(fmt.Sprintf(`UPDATE api_tokens SET token_enc = ? WHERE %s = ? AND token_enc = ?`, idColumn), reencrypted, id, encoded)
		if err != nil {
			return "", err
		}
		if count, _ := result.RowsAffected(); count != 1 {
			return "", errors.New("owner token changed during encryption-key recovery")
		}
	}
	return string(plain), nil
}

func (s *Server) logOwnerTokenDecryptFailure(id string) {
	if s.securityLog == nil {
		return
	}
	if err := s.securityLog.Write(fmt.Sprintf("security.decrypt_failed table=api_tokens token_id=%s", id)); err != nil {
		log.Printf("Warning: failed to write token decrypt failure event: %v", err)
	}
}

func (s *Server) createLinkedOwnerToken(owner string, name, scope, expiry string) (string, error) {
	name = strings.TrimSpace(name)
	scope = strings.TrimSpace(scope)
	if scope == "" {
		scope = "read-write"
	}
	if scope != "read" && scope != "read-write" {
		return "", errOwnerTokenInput
	}
	if strings.TrimSpace(expiry) == "custom" {
		return "", errOwnerTokenInput
	}
	if !validOwnerTokenName(name) {
		return "", errOwnerTokenInput
	}
	expiresAt, err := parseOwnerTokenExpiry(expiry)
	if err != nil {
		return "", errOwnerTokenInput
	}
	if err := s.ensureOwnerTokenSchema(); err != nil {
		return "", err
	}
	limit := s.config.Server.Tokens.MaxLinked
	if limit < 1 {
		limit = 25
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM api_tokens WHERE owner_id = ? AND kind = 'linked' AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)`, owner, time.Now().Unix()).Scan(&count); err != nil {
		return "", err
	}
	if count >= limit {
		return "", errOwnerTokenConflict
	}
	var duplicate int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM api_tokens WHERE owner_id = ? AND kind = 'linked' AND name = ? AND revoked_at IS NULL`, owner, name).Scan(&duplicate); err != nil {
		return "", err
	}
	if duplicate != 0 {
		return "", errOwnerTokenConflict
	}
	token, err := newOwnerTokenValue()
	if err != nil {
		return "", err
	}
	ciphertext, err := s.encryptOwnerToken(token)
	if err != nil {
		return "", err
	}
	var expires interface{}
	if expiresAt != nil {
		expires = *expiresAt
	}
	if err := insertOwnerToken(s.db, owner, "linked", name, scope, token, ciphertext, expires); err != nil {
		return "", err
	}
	return token, nil
}

func (s *Server) ownerTokenRecords(owner string) (records []ownerTokenRecord, resultErr error) {
	if err := s.ensureOwnerTokenSchema(); err != nil {
		return nil, err
	}
	idColumn, err := s.tokenIDColumn()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(fmt.Sprintf(`SELECT %s, kind, COALESCE(name,''), scope, token_prefix, token_last4, created_at, last_used_at, expires_at, revoked_at
		FROM api_tokens WHERE owner_id = ? ORDER BY CASE kind WHEN 'primary' THEN 0 ELSE 1 END, created_at DESC, %s DESC`, idColumn, idColumn), owner)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := rows.Close(); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("close owner token records: %w", err))
		}
	}()
	records = make([]ownerTokenRecord, 0)
	now := time.Now().Unix()
	for rows.Next() {
		var item ownerTokenRecord
		var lastUsed, expires, revoked sql.NullInt64
		var suffix string
		if err := rows.Scan(&item.ID, &item.Kind, &item.Name, &item.Scope, &item.Prefix, &suffix, &item.CreatedAt, &lastUsed, &expires, &revoked); err != nil {
			return nil, err
		}
		if lastUsed.Valid {
			value := lastUsed.Int64
			item.LastUsedAt = &value
			item.LastUsedLabel = time.Unix(value, 0).UTC().Format(time.RFC3339)
		}
		if expires.Valid {
			value := expires.Int64
			item.ExpiresAt = &value
			item.ExpiresLabel = time.Unix(value, 0).UTC().Format(time.RFC3339)
			item.ExpiryChoice = "custom"
			item.ExpiresOnInput = time.Unix(value, 0).UTC().Format("2006-01-02")
		} else {
			item.ExpiryChoice = "never"
		}
		item.CreatedLabel = time.Unix(item.CreatedAt, 0).UTC().Format(time.RFC3339)
		switch {
		case revoked.Valid:
			item.Status = "revoked"
		case expires.Valid && expires.Int64 <= now:
			item.Status = "expired"
		default:
			item.Status = "active"
		}
		item.Masked = maskOwnerTokenSuffix(suffix)
		records = append(records, item)
	}
	return records, rows.Err()
}

func (s *Server) ownerTokenByID(owner, id string) (kind, ciphertext string, err error) {
	idColumn, err := s.tokenIDColumn()
	if err != nil {
		return "", "", err
	}
	err = s.db.QueryRow(fmt.Sprintf(`SELECT kind, token_enc FROM api_tokens WHERE %s = ? AND owner_id = ?`, idColumn), id, owner).Scan(&kind, &ciphertext)
	return
}

func (s *Server) ownerTokenIDByRaw(raw string) (string, error) {
	var id string
	idColumn, err := s.tokenIDColumn()
	if err != nil {
		return "", err
	}
	err = s.db.QueryRow(fmt.Sprintf(`SELECT %s FROM api_tokens WHERE token_hash = ?`, idColumn), tokenHash(raw)).Scan(&id)
	return id, err
}

func (s *Server) ownerTokenPrefixByID(owner, id string) (string, error) {
	idColumn, err := s.tokenIDColumn()
	if err != nil {
		return "", err
	}
	var prefix string
	err = s.db.QueryRow(fmt.Sprintf(`SELECT token_prefix FROM api_tokens WHERE %s = ? AND owner_id = ? AND kind = 'linked'`, idColumn), id, owner).Scan(&prefix)
	return prefix, err
}

func (s *Server) revealOwnerToken(owner, id, expectedKind string) (string, error) {
	kind, ciphertext, err := s.ownerTokenByID(owner, id)
	if err != nil || (expectedKind != "" && kind != expectedKind) {
		return "", errOwnerTokenUnauthorized
	}
	token, err := s.decryptOwnerTokenRow(id, ciphertext)
	if err != nil {
		return "", err
	}
	var prefix string
	idColumn, err := s.tokenIDColumn()
	if err == nil {
		_ = s.db.QueryRow(fmt.Sprintf(`SELECT token_prefix FROM api_tokens WHERE %s = ? AND owner_id = ?`, idColumn), id, owner).Scan(&prefix)
	}
	return token, nil
}

func (s *Server) rotateOwnerToken(owner, id, expectedKind string) (string, error) {
	kind, _, err := s.ownerTokenByID(owner, id)
	if err != nil || kind != expectedKind {
		return "", errOwnerTokenUnauthorized
	}
	token, err := newOwnerTokenValue()
	if err != nil {
		return "", err
	}
	ciphertext, err := s.encryptOwnerToken(token)
	if err != nil {
		return "", err
	}
	idColumn, err := s.tokenIDColumn()
	if err != nil {
		return "", err
	}
	result, err := s.db.Exec(fmt.Sprintf(`UPDATE api_tokens SET token_hash = ?, token_prefix = ?, token_last4 = ?, token_enc = ?, rotated_at = ?
		WHERE %s = ? AND owner_id = ? AND kind = ? AND revoked_at IS NULL`, idColumn), tokenHash(token), tokenDisplayPrefix(token), tokenDisplaySuffix(token), ciphertext, time.Now().Unix(), id, owner, expectedKind)
	if err != nil {
		return "", err
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		return "", errOwnerTokenUnauthorized
	}
	return token, nil
}

func (s *Server) updateLinkedOwnerToken(owner, id, name, expiry string) error {
	name = strings.TrimSpace(name)
	if strings.TrimSpace(expiry) == "custom" {
		return errOwnerTokenInput
	}
	if !validOwnerTokenName(name) {
		return errOwnerTokenInput
	}
	expiresAt, err := parseOwnerTokenExpiry(expiry)
	if err != nil {
		return errOwnerTokenInput
	}
	var duplicate int
	idColumn, err := s.tokenIDColumn()
	if err != nil {
		return err
	}
	if err := s.db.QueryRow(fmt.Sprintf(`SELECT COUNT(*) FROM api_tokens WHERE owner_id = ? AND kind = 'linked' AND name = ? AND %s != ? AND revoked_at IS NULL`, idColumn), owner, name, id).Scan(&duplicate); err != nil {
		return err
	}
	if duplicate != 0 {
		return errOwnerTokenInput
	}
	var expires interface{}
	if expiresAt != nil {
		expires = *expiresAt
	}
	result, err := s.db.Exec(fmt.Sprintf(`UPDATE api_tokens SET name = ?, expires_at = ? WHERE %s = ? AND owner_id = ? AND kind = 'linked' AND revoked_at IS NULL`, idColumn), name, expires, id, owner)
	if err != nil {
		return err
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		return errOwnerTokenUnauthorized
	}
	return nil
}

func (s *Server) revokeLinkedOwnerToken(owner, id string) (string, error) {
	idColumn, err := s.tokenIDColumn()
	if err != nil {
		return "", err
	}
	var prefix string
	if err := s.db.QueryRow(fmt.Sprintf(`SELECT token_prefix FROM api_tokens WHERE %s = ? AND owner_id = ? AND kind = 'linked' AND revoked_at IS NULL`, idColumn), id, owner).Scan(&prefix); err != nil {
		return "", errOwnerTokenUnauthorized
	}
	result, err := s.db.Exec(fmt.Sprintf(`UPDATE api_tokens SET revoked_at = ?, revoked_reason = 'owner_revoked' WHERE %s = ? AND owner_id = ? AND kind = 'linked' AND revoked_at IS NULL`, idColumn), time.Now().Unix(), id, owner)
	if err != nil {
		return "", err
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		return "", errOwnerTokenUnauthorized
	}
	return prefix, nil
}

func (s *Server) setOwnerCookie(w http.ResponseWriter, r *http.Request, raw string) {
	maxAge := ownerCookieMaxAge(s.config.Server.Tokens.CookieMaxAge)
	replaceOwnerCookie(w, &http.Cookie{Name: ownerTokenCookieName, Value: raw, Path: "/", MaxAge: maxAge, Expires: time.Now().Add(time.Duration(maxAge) * time.Second), HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
}

func (s *Server) clearOwnerCookie(w http.ResponseWriter, r *http.Request) {
	replaceOwnerCookie(w, &http.Cookie{Name: ownerTokenCookieName, Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(1, 0), HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	s.clearLegacyOwnerCookie(w)
}

func (s *Server) setOwnerTokenViewCookie(w http.ResponseWriter, card string, clear bool) {
	cookie := &http.Cookie{Name: ownerTokenViewCookieName, Value: card, Path: "/server/preferences/tokens", MaxAge: 60, Expires: time.Now().Add(60 * time.Second), HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode}
	if clear {
		cookie.Value = ""
		cookie.MaxAge = -1
		cookie.Expires = time.Unix(1, 0)
	}
	http.SetCookie(w, cookie)
}

func (s *Server) setOwnerTokenNoticeCookie(w http.ResponseWriter, notice string, clear bool) {
	cookie := &http.Cookie{Name: ownerTokenNoticeCookieName, Value: notice, Path: "/server/preferences/tokens", MaxAge: 60, Expires: time.Now().Add(60 * time.Second), HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode}
	if clear {
		cookie.Value = ""
		cookie.MaxAge = -1
		cookie.Expires = time.Unix(1, 0)
	}
	http.SetCookie(w, cookie)
}

func replaceOwnerCookie(w http.ResponseWriter, cookie *http.Cookie) {
	values := w.Header().Values("Set-Cookie")
	w.Header().Del("Set-Cookie")
	for _, value := range values {
		if !strings.HasPrefix(value, ownerTokenCookieName+"=") && !strings.HasPrefix(value, ownerTokenLegacyCookieName+"=") {
			w.Header().Add("Set-Cookie", value)
		}
	}
	http.SetCookie(w, cookie)
}

// ownerTokenCookieLifecycle refreshes valid owner cookies and clears stale
// credentials on every web response without using cookies for API auth.
func (s *Server) ownerTokenCookieLifecycle(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiBase := strings.TrimSuffix(s.APIBasePath(), "/")
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/mcp" || strings.HasPrefix(r.URL.Path, "/mcp/") || r.URL.Path == apiBase || strings.HasPrefix(r.URL.Path, apiBase+"/") {
			next.ServeHTTP(w, r)
			return
		}
		writer := &ownerTokenLifecycleWriter{ResponseWriter: w, server: s, request: r}
		next.ServeHTTP(writer, r)
	})
}

type ownerTokenLifecycleWriter struct {
	http.ResponseWriter
	server  *Server
	request *http.Request
	done    bool
}

func (w *ownerTokenLifecycleWriter) apply(status int) {
	if w.done {
		return
	}
	w.done = true
	cookie, err := w.server.ownerTokenCookie(w.request)
	if err != nil || hasOwnerCookieResponse(w.Header()) {
		if requestHasLegacyOwnerCookie(w.request) && !w.server.legacyOwnerCookieMigrationActive() {
			w.server.clearLegacyOwnerCookie(w)
		}
		return
	}
	_, kind, valid := w.server.validateOwnerToken(cookie.Value)
	if valid && (kind == "primary" || kind == "operator") {
		if status != http.StatusTooManyRequests {
			w.server.setOwnerCookie(w, w.request, cookie.Value)
			if cookie.Name == ownerTokenLegacyCookieName || requestHasLegacyOwnerCookie(w.request) {
				w.server.clearLegacyOwnerCookie(w)
			}
		}
		return
	}
	w.server.clearOwnerCookie(w, w.request)
}

func (s *Server) ownerTokenCookie(r *http.Request) (*http.Cookie, error) {
	if cookie, err := r.Cookie(ownerTokenCookieName); err == nil {
		return cookie, nil
	}
	cookie, err := r.Cookie(ownerTokenLegacyCookieName)
	if err != nil || !s.legacyOwnerCookieMigrationActive() {
		return nil, http.ErrNoCookie
	}
	return cookie, nil
}

func (s *Server) legacyOwnerCookieMigrationActive() bool {
	if s == nil || s.db == nil || s.ensureOwnerTokenSchema() != nil {
		return false
	}
	var value string
	if err := s.db.QueryRow(`SELECT value FROM server_state WHERE key = 'owner_cookie_legacy_window'`).Scan(&value); err != nil {
		return false
	}
	var window struct {
		ExpiresAt string `json:"expires_at"`
	}
	if json.Unmarshal([]byte(value), &window) != nil {
		return false
	}
	expires, err := time.Parse(time.RFC3339, window.ExpiresAt)
	return err == nil && time.Now().UTC().Before(expires)
}

func requestHasLegacyOwnerCookie(r *http.Request) bool {
	_, err := r.Cookie(ownerTokenLegacyCookieName)
	return err == nil
}

func (s *Server) clearLegacyOwnerCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: ownerTokenLegacyCookieName, Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(1, 0), HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
}

func hasOwnerCookieResponse(header http.Header) bool {
	for _, value := range header.Values("Set-Cookie") {
		if strings.HasPrefix(value, ownerTokenCookieName+"=") || strings.HasPrefix(value, ownerTokenLegacyCookieName+"=") {
			return true
		}
	}
	return false
}

func (w *ownerTokenLifecycleWriter) WriteHeader(status int) {
	w.apply(status)
	w.ResponseWriter.WriteHeader(status)
}

func (w *ownerTokenLifecycleWriter) Write(data []byte) (int, error) {
	w.apply(http.StatusOK)
	return w.ResponseWriter.Write(data)
}

func (w *ownerTokenLifecycleWriter) Flush() {
	w.apply(http.StatusOK)
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *ownerTokenLifecycleWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.apply(http.StatusSwitchingProtocols)
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	return hijacker.Hijack()
}

func (w *ownerTokenLifecycleWriter) Push(target string, options *http.PushOptions) error {
	pusher, ok := w.ResponseWriter.(http.Pusher)
	if !ok {
		return http.ErrNotSupported
	}
	return pusher.Push(target, options)
}

func (w *ownerTokenLifecycleWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func ownerCookieMaxAge(value string) int {
	value = strings.TrimSpace(value)
	if strings.HasSuffix(value, "y") {
		years, err := strconv.Atoi(strings.TrimSuffix(value, "y"))
		if err == nil && years > 0 && years <= 10 {
			return years * 365 * 24 * 60 * 60
		}
	}
	if strings.HasSuffix(value, "d") {
		days, err := strconv.Atoi(strings.TrimSuffix(value, "d"))
		if err == nil && days > 0 && days <= 3650 {
			return days * 24 * 60 * 60
		}
	}
	if duration, err := time.ParseDuration(value); err == nil && duration > 0 {
		return int(duration.Seconds())
	}
	return 365 * 24 * 60 * 60
}

func parseOwnerTokenExpiry(value string) (*int64, error) {
	value = strings.TrimSpace(value)
	switch value {
	case "", "never":
		return nil, nil
	case "7d":
		return int64Pointer(time.Now().Add(7 * 24 * time.Hour).Unix()), nil
	case "30d":
		return int64Pointer(time.Now().Add(30 * 24 * time.Hour).Unix()), nil
	case "90d":
		return int64Pointer(time.Now().Add(90 * 24 * time.Hour).Unix()), nil
	case "1y":
		return int64Pointer(time.Now().Add(365 * 24 * time.Hour).Unix()), nil
	}
	parsed, err := time.ParseInLocation("2006-01-02", value, time.UTC)
	today := time.Now().UTC().Truncate(24 * time.Hour)
	if err != nil || parsed.Before(today) {
		return nil, errOwnerTokenInput
	}
	return int64Pointer(parsed.Add(24 * time.Hour).Unix()), nil
}

func int64Pointer(value int64) *int64 { return &value }

func validOwnerTokenName(value string) bool {
	count := 0
	for _, character := range value {
		if unicode.IsControl(character) {
			return false
		}
		count++
	}
	return count > 0 && count <= 64
}

func tokenHash(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func tokenDisplayPrefix(raw string) string {
	if len(raw) > 12 {
		return raw[:12]
	}
	return raw
}

func tokenDisplaySuffix(raw string) string {
	if len(raw) < 4 {
		return ""
	}
	return raw[len(raw)-4:]
}

func maskOwnerTokenSuffix(suffix string) string {
	if len(suffix) != 4 {
		return "own_••••••••••••••••••••••••"
	}
	return "own_••••••••••••••••••••••••" + suffix
}

func newOwnerTokenValue() (string, error) {
	const prefix = "own_"
	var value strings.Builder
	value.Grow(32)
	for i := 0; i < 32; i++ {
		index, err := rand.Int(rand.Reader, big.NewInt(int64(len(ownerTokenAlphabet))))
		if err != nil {
			return "", err
		}
		value.WriteByte(ownerTokenAlphabet[index.Int64()])
	}
	return prefix + value.String(), nil
}

func randomHexID(length int) (string, error) {
	value := make([]byte, length)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}

func (s *Server) logOwnerTokenEvent(event, owner, prefix, source, actorIP string, detailsSource ...string) {
	actor := auditActor(source, owner)
	if owner == "system" {
		actor = "operator"
	}
	s.logOwnerTokenEventAs(event, owner, prefix, source, actorIP, actor, detailsSource...)
}

func (s *Server) logOwnerTokenEventAs(event, owner, prefix, source, actorIP, actor string, detailsSource ...string) {
	line := fmt.Sprintf("event=token.%s owner_id=%q token_prefix=%q actor=%q source=%q ip=%q", event, owner, prefix, actor, source, actorIP)
	if len(detailsSource) != 0 && detailsSource[0] != "" {
		line += fmt.Sprintf(" details_source=%q", detailsSource[0])
	}
	writeOwnerTokenAuditLine(s.auditLogger, line)
}

func ownerTokenAuditActor(identity *ownerTokenIdentity, source string) string {
	if identity != nil && identity.Owner == "system" {
		if identity.Kind == "linked" {
			return "operator:" + identity.Prefix
		}
		return "operator"
	}
	if identity != nil {
		return auditActor(source, identity.Owner)
	}
	return auditActor(source, "")
}

func (s *Server) enforceOwnerTokenStrict(w http.ResponseWriter, r *http.Request) bool {
	if s.rateLimiter == nil {
		return true
	}
	return s.enforceOwnerTokenBucket(w, r, "strict", s.rateLimiter.strict)
}

func (s *Server) enforceOwnerTokenStrictForOwner(w http.ResponseWriter, r *http.Request, owner string) bool {
	if s.rateLimiter == nil {
		return true
	}
	return s.enforceOwnerTokenBucketIdentity(w, r, "strict", s.rateLimiter.strict, "owner:"+owner)
}

func (s *Server) enforceOwnerTokenStrictManagement(w http.ResponseWriter, r *http.Request) bool {
	var identity *ownerTokenIdentity
	var ok bool
	if strings.HasPrefix(r.URL.Path, "/api/") {
		identity, ok = s.ownerTokenFromBearer(r, false)
	} else {
		identity, _, ok = s.ownerTokenFromCookie(r)
	}
	if ok && identity.Owner != "" {
		return s.enforceOwnerTokenStrictForOwner(w, r, identity.Owner)
	}
	return s.enforceOwnerTokenStrict(w, r)
}

func (s *Server) enforceOwnerTokenAuthFailure(w http.ResponseWriter, r *http.Request) bool {
	if s.rateLimiter == nil {
		return false
	}
	if bearerCredential(r) == "" {
		cookie, err := s.ownerTokenCookie(r)
		if err != nil || cookie.Value == "" {
			return false
		}
	}
	return !s.enforceOwnerTokenBucket(w, r, "auth_failures", s.rateLimiter.authFailures)
}

func (s *Server) enforceOwnerTokenBucket(w http.ResponseWriter, r *http.Request, class string, bucket config.RateLimitBucket) bool {
	return s.enforceOwnerTokenBucketIdentity(w, r, class, bucket, realIP(r))
}

func (s *Server) enforceOwnerTokenBucketIdentity(w http.ResponseWriter, r *http.Request, class string, bucket config.RateLimitBucket, identity string) bool {
	limiter := s.rateLimiter
	if limiter == nil || IsAllowlisted(r.Context()) {
		return true
	}
	allowed, limit, _, reset, limitType := limiter.allowConfiguredBucket(identity, class, bucket, time.Now())
	if limiter.metrics != nil {
		limiter.metrics.recordRateLimit(limitType, allowed)
	}
	if allowed {
		return true
	}
	seconds := int(time.Until(reset).Seconds())
	if seconds < 1 {
		seconds = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	w.Header().Set("X-RateLimit-Limit", strconv.Itoa(limit))
	w.Header().Set("X-RateLimit-Remaining", "0")
	w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
	s.writeErrorJSON(w, r, http.StatusTooManyRequests, "RATE_LIMITED", i18n.TranslateText(i18n.FromContext(r.Context()), "errors.rate_limited"))
	return false
}

func decodeOwnerTokenForm(r *http.Request, target interface{}) error {
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
		decoder.DisallowUnknownFields()
		return decoder.Decode(target)
	}
	if err := r.ParseForm(); err != nil {
		return err
	}
	values, ok := target.(*ownerTokenInput)
	if !ok {
		return errOwnerTokenInput
	}
	values.Name = r.FormValue("name")
	values.Scope = r.FormValue("scope")
	values.Expiry = r.FormValue("expiry")
	values.Expires = r.FormValue("expires")
	values.ExpiresOn = r.FormValue("expires_on")
	values.Token = r.FormValue("token")
	values.Confirm = r.FormValue("confirm")
	return nil
}

type ownerTokenInput struct {
	Name      string `json:"name"`
	Scope     string `json:"scope"`
	Expiry    string `json:"-"`
	Expires   string `json:"expires"`
	ExpiresOn string `json:"expires_on"`
	Token     string `json:"token"`
	Confirm   string `json:"confirm"`
}

func (input ownerTokenInput) expiryValue() string {
	if strings.TrimSpace(input.Expires) != "" {
		return strings.TrimSpace(input.Expires)
	}
	if strings.TrimSpace(input.Expiry) == "custom" {
		return strings.TrimSpace(input.ExpiresOn)
	}
	if strings.TrimSpace(input.Expiry) != "" {
		return strings.TrimSpace(input.Expiry)
	}
	return strings.TrimSpace(input.ExpiresOn)
}

func (input ownerTokenInput) hasConflictingExpiryFields() bool {
	if strings.TrimSpace(input.Expires) != "" && strings.TrimSpace(input.ExpiresOn) != "" {
		return true
	}
	return strings.TrimSpace(input.Expires) != "" && strings.TrimSpace(input.Expiry) != ""
}

func (input ownerTokenInput) scopeValue() string {
	if strings.TrimSpace(input.Scope) == "" {
		return "read-write"
	}
	return strings.TrimSpace(input.Scope)
}

func (s *Server) handleOwnerTokenIssueAPI(w http.ResponseWriter, r *http.Request) {
	if !s.enforceOwnerTokenStrict(w, r) {
		return
	}
	if bearerCredential(r) != "" && !s.validAPIBearer(r) && s.enforceOwnerTokenAuthFailure(w, r) {
		return
	}
	if s.validAPIBearer(r) {
		s.writeErrorJSON(w, r, http.StatusConflict, "CONFLICT", "This caller already has a token identity.")
		return
	}
	ownerID, token, err := s.issueOwnerToken()
	if err != nil {
		s.writeErrorJSON(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", i18n.TranslateText(i18n.FromContext(r.Context()), "errors.internal"))
		return
	}
	prefix := tokenDisplayPrefix(token)
	s.logOwnerTokenEvent("created", ownerID, prefix, "api", realIP(r), "issue")
	w.Header().Set("Cache-Control", "no-store")
	s.respondItem(w, http.StatusCreated, map[string]string{"owner_token": token})
}

func (s *Server) handleOwnerTokenListAPI(w http.ResponseWriter, r *http.Request) {
	identity, ok := s.ownerTokenFromBearer(r, false)
	if !ok {
		if s.enforceOwnerTokenAuthFailure(w, r) {
			return
		}
		s.ownerTokenUnauthorized(w, r)
		return
	}
	if !canManageOwnerTokens(identity) {
		s.ownerTokenForbidden(w, r)
		return
	}
	items, err := s.ownerTokenRecords(identity.Owner)
	if err != nil {
		s.writeErrorJSON(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", i18n.TranslateText(i18n.FromContext(r.Context()), "errors.internal"))
		return
	}
	var primary *ownerTokenAPIItem
	linked := make([]ownerTokenAPIItem, 0, len(items))
	for _, item := range items {
		apiItem := ownerTokenAPIItemFromRecord(item, "")
		if item.Kind == "primary" {
			primary = &apiItem
		} else {
			linked = append(linked, apiItem)
		}
	}
	if primary == nil && identity.Kind == "operator" {
		last4 := ""
		if token := strings.TrimSpace(s.config.Server.Token); len(token) >= 4 {
			last4 = token[len(token)-4:]
		}
		primary = &ownerTokenAPIItem{Kind: "primary", Scope: "global", TokenMasked: "adm_••••" + last4, Status: "active"}
	}
	if primary == nil {
		s.writeErrorJSON(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Primary owner token metadata is unavailable.")
		return
	}
	maxLinked := s.config.Server.Tokens.MaxLinked
	if maxLinked < 1 {
		maxLinked = 25
	}
	s.respondItem(w, http.StatusOK, map[string]interface{}{"primary": primary, "linked": linked, "max_linked": maxLinked})
}

type ownerTokenAPIItem struct {
	ID          string  `json:"id"`
	Name        string  `json:"name,omitempty"`
	Kind        string  `json:"kind"`
	Scope       string  `json:"scope"`
	TokenMasked string  `json:"token_masked"`
	CreatedAt   string  `json:"created_at,omitempty"`
	LastUsedAt  *string `json:"last_used_at"`
	ExpiresAt   *string `json:"expires_at"`
	Status      string  `json:"status"`
	LinkedToken string  `json:"linked_token,omitempty"`
}

func ownerTokenAPIItemFromRecord(record ownerTokenRecord, raw string) ownerTokenAPIItem {
	item := ownerTokenAPIItem{
		ID: record.ID, Name: record.Name, Kind: record.Kind, Scope: record.Scope,
		TokenMasked: record.Masked, CreatedAt: time.Unix(record.CreatedAt, 0).UTC().Format(time.RFC3339),
		Status: record.Status, LinkedToken: raw,
	}
	if record.LastUsedAt != nil {
		value := time.Unix(*record.LastUsedAt, 0).UTC().Format(time.RFC3339)
		item.LastUsedAt = &value
	}
	if record.ExpiresAt != nil {
		value := time.Unix(*record.ExpiresAt, 0).UTC().Format(time.RFC3339)
		item.ExpiresAt = &value
	}
	return item
}

func (s *Server) ownerTokenAPIItemByID(owner, id, raw string) (ownerTokenAPIItem, error) {
	records, err := s.ownerTokenRecords(owner)
	if err != nil {
		return ownerTokenAPIItem{}, err
	}
	for _, record := range records {
		if record.ID == id {
			return ownerTokenAPIItemFromRecord(record, raw), nil
		}
	}
	return ownerTokenAPIItem{}, sql.ErrNoRows
}

func (s *Server) ownerTokenUnauthorized(w http.ResponseWriter, r *http.Request) {
	s.logRejectedCLIToken(r)
	w.Header().Set("WWW-Authenticate", `Bearer realm="airports", error="invalid_token"`)
	s.writeErrorJSON(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "A valid primary owner token is required.")
}

func (s *Server) logRejectedCLIToken(r *http.Request) {
	if r == nil || !strings.HasPrefix(r.UserAgent(), "airports-cli/") {
		return
	}
	prefix := tokenDisplayPrefix(bearerCredential(r))
	s.writeCLIAudit("cli.token_rejected", "token_prefix="+strconv.Quote(prefix)+" client_ip="+strconv.Quote(realIP(r)))
}

func (s *Server) ownerTokenForbidden(w http.ResponseWriter, r *http.Request) {
	s.writeErrorJSON(w, r, http.StatusForbidden, "FORBIDDEN", "A primary owner token is required for token management.")
}

func (s *Server) ownerTokenBadInput(w http.ResponseWriter, r *http.Request) {
	s.writeErrorJSON(w, r, http.StatusBadRequest, "VALIDATION_FAILED", "The token management request is invalid.")
}

func (s *Server) handleOwnerTokenPrimaryRevealAPI(w http.ResponseWriter, r *http.Request) {
	if !s.enforceOwnerTokenStrictManagement(w, r) {
		return
	}
	identity, ok := s.ownerTokenFromBearer(r, false)
	if !ok {
		if s.enforceOwnerTokenAuthFailure(w, r) {
			return
		}
		s.ownerTokenUnauthorized(w, r)
		return
	}
	if identity.Kind != "primary" {
		s.ownerTokenForbidden(w, r)
		return
	}
	token, err := s.revealOwnerToken(identity.Owner, identity.ID, "primary")
	if err != nil {
		s.writeErrorJSON(w, r, http.StatusNotFound, "NOT_FOUND", "Token not found.")
		return
	}
	s.logOwnerTokenEvent("revealed", identity.Owner, identity.Prefix, "api", realIP(r))
	w.Header().Set("Cache-Control", "no-store")
	s.respondItem(w, http.StatusOK, map[string]string{"owner_token": token})
}

func (s *Server) handleOwnerTokenPrimaryRotateAPI(w http.ResponseWriter, r *http.Request) {
	if !s.enforceOwnerTokenStrictManagement(w, r) {
		return
	}
	identity, ok := s.ownerTokenFromBearer(r, false)
	if !ok {
		if s.enforceOwnerTokenAuthFailure(w, r) {
			return
		}
		s.ownerTokenUnauthorized(w, r)
		return
	}
	if identity.Kind != "primary" {
		s.ownerTokenForbidden(w, r)
		return
	}
	token, err := s.rotateOwnerToken(identity.Owner, identity.ID, "primary")
	if err != nil {
		s.writeErrorJSON(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to rotate token.")
		return
	}
	s.logOwnerTokenEvent("rotated", identity.Owner, tokenDisplayPrefix(token), "api", realIP(r))
	w.Header().Set("Cache-Control", "no-store")
	s.respondItem(w, http.StatusOK, map[string]string{"owner_token": token})
}

func (s *Server) handleOwnerTokenPrimaryRevokeAPI(w http.ResponseWriter, r *http.Request) {
	if !s.enforceOwnerTokenStrictManagement(w, r) {
		return
	}
	identity, ok := s.ownerTokenFromBearer(r, false)
	if !ok {
		if s.enforceOwnerTokenAuthFailure(w, r) {
			return
		}
		s.ownerTokenUnauthorized(w, r)
		return
	}
	if identity.Kind != "primary" {
		s.ownerTokenForbidden(w, r)
		return
	}
	var input ownerTokenInput
	if err := decodeOwnerTokenForm(r, &input); err != nil {
		s.writeErrorJSON(w, r, http.StatusBadRequest, "VALIDATION_FAILED", "The confirmation value is invalid.")
		return
	}
	_, _, _, last4, err := ownerTokenRevocationDetails(s.db, identity.Owner)
	if err != nil {
		s.writeErrorJSON(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to revoke owner token.")
		return
	}
	if len(input.Confirm) != len(last4) || len(last4) != 4 || subtle.ConstantTimeCompare([]byte(input.Confirm), []byte(last4)) != 1 {
		s.writeErrorJSON(w, r, http.StatusBadRequest, "VALIDATION_FAILED", "The confirmation value is invalid.")
		return
	}
	tokenCount, resourceCount, err := deleteOwnerTokenIdentity(s.db, identity.Owner)
	if err != nil {
		s.writeErrorJSON(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to revoke owner token.")
		return
	}
	writeOwnerTokenAuditEntry(s.auditLogger, "revoked", identity.Owner, identity.Prefix, "owner", tokenCount, resourceCount, "api", auditActor("api", identity.Owner), realIP(r))
	s.respondItem(w, http.StatusOK, map[string]int{"tokens": tokenCount, "resources": resourceCount})
}

func (s *Server) handleOwnerTokenCreateLinkedAPI(w http.ResponseWriter, r *http.Request) {
	identity, ok := s.ownerTokenFromBearer(r, false)
	if !ok {
		if s.enforceOwnerTokenAuthFailure(w, r) {
			return
		}
		s.ownerTokenUnauthorized(w, r)
		return
	}
	if !canManageOwnerTokens(identity) {
		s.ownerTokenForbidden(w, r)
		return
	}
	var input ownerTokenInput
	if err := decodeOwnerTokenForm(r, &input); err != nil {
		s.ownerTokenBadInput(w, r)
		return
	}
	if input.hasConflictingExpiryFields() {
		s.ownerTokenBadInput(w, r)
		return
	}
	token, err := s.createLinkedOwnerToken(identity.Owner, input.Name, input.scopeValue(), input.expiryValue())
	if err != nil {
		if errors.Is(err, errOwnerTokenConflict) {
			s.writeErrorJSON(w, r, http.StatusConflict, "CONFLICT", "The token name is already in use or the linked-token limit has been reached.")
			return
		}
		if errors.Is(err, errOwnerTokenInput) {
			s.ownerTokenBadInput(w, r)
			return
		}
		s.writeErrorJSON(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to create linked token.")
		return
	}
	s.logOwnerTokenEventAs("created", identity.Owner, tokenDisplayPrefix(token), "api", realIP(r), ownerTokenAuditActor(identity, "api"))
	w.Header().Set("Cache-Control", "no-store")
	id, err := s.ownerTokenIDByRaw(token)
	if err != nil {
		s.writeErrorJSON(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to load linked token metadata.")
		return
	}
	records, err := s.ownerTokenRecords(identity.Owner)
	if err != nil {
		s.writeErrorJSON(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to load linked token metadata.")
		return
	}
	for _, record := range records {
		if record.ID == id {
			s.respondItem(w, http.StatusCreated, ownerTokenAPIItemFromRecord(record, token))
			return
		}
	}
	s.writeErrorJSON(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Linked token metadata is unavailable.")
}

func (s *Server) handleOwnerTokenLinkedActionAPI(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/reveal") || strings.HasSuffix(r.URL.Path, "/rotate") {
		if !s.enforceOwnerTokenStrictManagement(w, r) {
			return
		}
	}
	identity, ok := s.ownerTokenFromBearer(r, false)
	if !ok {
		if s.enforceOwnerTokenAuthFailure(w, r) {
			return
		}
		s.ownerTokenUnauthorized(w, r)
		return
	}
	if !canManageOwnerTokens(identity) {
		s.ownerTokenForbidden(w, r)
		return
	}
	id := chi.URLParam(r, "token_id")
	if !validOwnerTokenID(id) {
		s.ownerTokenBadInput(w, r)
		return
	}
	var input ownerTokenInput
	switch r.Method {
	case http.MethodPatch, http.MethodPut, http.MethodPost:
		if r.Body != nil && r.ContentLength != 0 {
			if err := decodeOwnerTokenForm(r, &input); err != nil {
				s.ownerTokenBadInput(w, r)
				return
			}
			if input.Scope != "" || input.hasConflictingExpiryFields() {
				s.ownerTokenBadInput(w, r)
				return
			}
		}
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/reveal"):
		token, err := s.revealOwnerToken(identity.Owner, id, "linked")
		if err != nil {
			s.writeErrorJSON(w, r, http.StatusNotFound, "NOT_FOUND", "Token not found.")
			return
		}
		s.logOwnerTokenEventAs("revealed", identity.Owner, tokenDisplayPrefix(token), "api", realIP(r), ownerTokenAuditActor(identity, "api"))
		w.Header().Set("Cache-Control", "no-store")
		item, err := s.ownerTokenAPIItemByID(identity.Owner, id, token)
		if err != nil {
			s.writeErrorJSON(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to load linked token metadata.")
			return
		}
		s.respondItem(w, http.StatusOK, item)
	case strings.HasSuffix(r.URL.Path, "/rotate"):
		token, err := s.rotateOwnerToken(identity.Owner, id, "linked")
		if err != nil {
			s.writeErrorJSON(w, r, http.StatusNotFound, "NOT_FOUND", "Token not found.")
			return
		}
		s.logOwnerTokenEventAs("rotated", identity.Owner, tokenDisplayPrefix(token), "api", realIP(r), ownerTokenAuditActor(identity, "api"))
		w.Header().Set("Cache-Control", "no-store")
		item, err := s.ownerTokenAPIItemByID(identity.Owner, id, token)
		if err != nil {
			s.writeErrorJSON(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to load linked token metadata.")
			return
		}
		s.respondItem(w, http.StatusOK, item)
	case r.Method == http.MethodPatch || strings.HasSuffix(r.URL.Path, "/update"):
		if err := s.updateLinkedOwnerToken(identity.Owner, id, input.Name, input.expiryValue()); err != nil {
			if errors.Is(err, errOwnerTokenInput) {
				s.ownerTokenBadInput(w, r)
				return
			}
			s.writeErrorJSON(w, r, http.StatusNotFound, "NOT_FOUND", "Token not found.")
			return
		}
		if prefix, err := s.ownerTokenPrefixByID(identity.Owner, id); err == nil {
			s.logOwnerTokenEventAs("updated", identity.Owner, prefix, "api", realIP(r), ownerTokenAuditActor(identity, "api"))
		}
		item, err := s.ownerTokenAPIItemByID(identity.Owner, id, "")
		if err != nil {
			s.writeErrorJSON(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to load linked token metadata.")
			return
		}
		s.respondItem(w, http.StatusOK, item)
	case r.Method == http.MethodDelete || strings.HasSuffix(r.URL.Path, "/revoke"):
		prefix, err := s.revokeLinkedOwnerToken(identity.Owner, id)
		if err != nil {
			s.writeErrorJSON(w, r, http.StatusNotFound, "NOT_FOUND", "Token not found.")
			return
		}
		writeOwnerTokenAuditEntry(s.auditLogger, "revoked", identity.Owner, prefix, "token", 1, 0, "api", ownerTokenAuditActor(identity, "api"), realIP(r))
		s.respondItem(w, http.StatusOK, map[string]string{"id": id, "status": "revoked"})
	default:
		s.writeErrorJSON(w, r, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "Unsupported token action.")
	}
}

func (s *Server) handleOwnerTokenIssueWeb(w http.ResponseWriter, r *http.Request) {
	if !s.enforceOwnerTokenStrict(w, r) {
		return
	}
	if bearerCredential(r) != "" && !s.validAPIBearer(r) && s.enforceOwnerTokenAuthFailure(w, r) {
		return
	}
	if s.validAPIBearer(r) {
		s.renderErrorPage(w, r, http.StatusConflict)
		return
	}
	if _, _, ok := s.ownerTokenFromCookie(r); ok {
		s.renderErrorPage(w, r, http.StatusConflict)
		return
	}
	ownerID, token, err := s.issueOwnerToken()
	if err != nil {
		s.renderErrorPage(w, r, http.StatusInternalServerError)
		return
	}
	s.logOwnerTokenEvent("created", ownerID, tokenDisplayPrefix(token), "web", realIP(r), "issue")
	s.setOwnerCookie(w, r, token)
	s.setOwnerTokenViewCookie(w, "primary", false)
	s.setOwnerTokenNoticeCookie(w, "created", false)
	http.Redirect(w, r, "/server/preferences/tokens#primary", http.StatusSeeOther)
}

func (s *Server) handleOwnerTokenRestoreWeb(w http.ResponseWriter, r *http.Request) {
	if !s.enforceOwnerTokenStrict(w, r) {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderErrorPage(w, r, http.StatusBadRequest)
		return
	}
	token := strings.TrimSpace(r.FormValue("token"))
	ownerID, kind, ok := s.validateOwnerToken(token)
	if !ok || (kind != "primary" && kind != "operator") {
		if s.rateLimiter != nil && !s.enforceOwnerTokenBucket(w, r, "auth_failures", s.rateLimiter.authFailures) {
			return
		}
		s.ownerTokenBadInput(w, r)
		return
	}
	if kind == "operator" {
		s.setOwnerCookie(w, r, token)
		s.setOwnerTokenNoticeCookie(w, "restored", false)
		s.logOwnerTokenEvent("restored", ownerID, tokenDisplayPrefix(token), "web", realIP(r))
		http.Redirect(w, r, "/server/preferences/tokens#primary", http.StatusSeeOther)
		return
	}
	if current, _, currentOK := s.ownerTokenFromCookie(r); currentOK && current.Kind != "operator" && current.Owner != ownerID {
		moved, linkedCount, tokensMoved, mergeErr := s.mergeOwnerTokenOwners(current.Owner, ownerID)
		if mergeErr != nil {
			if errors.Is(mergeErr, errOwnerTokenMergeLimit) {
				s.setOwnerTokenNoticeCookie(w, fmt.Sprintf("merge-limit:%d", linkedCount), false)
				http.Redirect(w, r, "/server/preferences/tokens#primary", http.StatusSeeOther)
				return
			}
			s.renderErrorPage(w, r, http.StatusInternalServerError)
			return
		}
		s.setOwnerCookie(w, r, token)
		s.setOwnerTokenNoticeCookie(w, fmt.Sprintf("merged:%d", moved), false)
		s.logOwnerTokenMergeEvent(current.Owner, ownerID, current.Prefix, tokenDisplayPrefix(token), tokensMoved, moved, realIP(r))
		http.Redirect(w, r, "/server/preferences/tokens#primary", http.StatusSeeOther)
		return
	}
	s.setOwnerCookie(w, r, token)
	s.logOwnerTokenEvent("restored", ownerID, tokenDisplayPrefix(token), "web", realIP(r))
	http.Redirect(w, r, "/server/preferences/tokens#primary", http.StatusSeeOther)
}

var errOwnerTokenMergeLimit = errors.New("owner token merge linked-token limit reached")

func (s *Server) mergeOwnerTokenOwners(source, target string) (int64, int, int, error) {
	if err := s.ensureOwnerTokenSchema(); err != nil {
		return 0, 0, 0, err
	}
	idColumn, err := s.tokenIDColumn()
	if err != nil {
		return 0, 0, 0, err
	}
	var moved int64
	var resulting int
	var tokensMoved int
	err = dbpkg.Transaction(context.Background(), s.db, func(tx *dbpkg.TransactionHandle) error {
		now := time.Now().Unix()
		var sourcePrimaryID string
		if err := tx.QueryRow(fmt.Sprintf(`SELECT %s FROM api_tokens WHERE owner_id = ? AND kind = 'primary' AND revoked_at IS NULL`, idColumn), source).Scan(&sourcePrimaryID); err != nil {
			return err
		}
		var targetCount, sourceCount int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM api_tokens WHERE owner_id = ? AND kind = 'linked' AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)`, target, now).Scan(&targetCount); err != nil {
			return err
		}
		if err := tx.QueryRow(`SELECT COUNT(*) FROM api_tokens WHERE owner_id = ? AND kind = 'linked' AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)`, source, now).Scan(&sourceCount); err != nil {
			return err
		}
		resulting = targetCount + sourceCount + 1
		if resulting > s.config.Server.Tokens.MaxLinked {
			return errOwnerTokenMergeLimit
		}
		moved, err = dbpkg.MergeOwnerResources(tx, source, target)
		if err != nil {
			return err
		}
		rows, err := tx.Query(fmt.Sprintf(`SELECT %s, COALESCE(name,''), kind FROM api_tokens WHERE owner_id = ? AND %s != ?`, idColumn, idColumn), source, sourcePrimaryID)
		if err != nil {
			return err
		}
		type linked struct{ id, name, kind string }
		var tokens []linked
		for rows.Next() {
			var item linked
			if err := rows.Scan(&item.id, &item.name, &item.kind); err != nil {
				_ = rows.Close()
				return err
			}
			tokens = append(tokens, item)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		tokensMoved = len(tokens) + 1
		for _, item := range tokens {
			name := item.name
			if item.kind == "linked" {
				name, err = uniqueMergedTokenName(tx, item.name, target, item.id, idColumn)
				if err != nil {
					return err
				}
			}
			if _, err := tx.Exec(fmt.Sprintf(`UPDATE api_tokens SET owner_id = ?, name = ? WHERE %s = ?`, idColumn), target, name, item.id); err != nil {
				return err
			}
		}
		name, err := uniqueMergedTokenName(tx, "Linked from this browser ("+time.Now().Format("2006-01-02")+")", target, sourcePrimaryID, idColumn)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(fmt.Sprintf(`UPDATE api_tokens SET owner_id = ?, kind = 'linked', name = ?, scope = 'read-write', expires_at = NULL WHERE %s = ?`, idColumn), target, name, sourcePrimaryID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM owners WHERE id = ?`, source); err != nil {
			return err
		}
		return nil
	})
	return moved, resulting, tokensMoved, err
}

func uniqueMergedTokenName(tx *dbpkg.TransactionHandle, requested, owner, excludeID, idColumn string) (string, error) {
	base := strings.TrimSpace(requested)
	if base == "" {
		base = "Linked token"
	}
	for suffix := 1; suffix < 10000; suffix++ {
		name := base
		if suffix > 1 {
			ending := fmt.Sprintf(" (%d)", suffix)
			runes := []rune(base)
			if len(runes)+len([]rune(ending)) > 64 {
				runes = runes[:64-len([]rune(ending))]
			}
			name = string(runes) + ending
		}
		var found int
		err := tx.QueryRow(fmt.Sprintf(`SELECT 1 FROM api_tokens WHERE owner_id = ? AND kind = 'linked' AND name = ? AND revoked_at IS NULL AND %s != ? LIMIT 1`, idColumn), owner, name, excludeID).Scan(&found)
		if errors.Is(err, sql.ErrNoRows) {
			return name, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", errOwnerTokenConflict
}

func (s *Server) logOwnerTokenMergeEvent(source, target, sourcePrefix, targetPrefix string, tokensMoved int, resourcesMoved int64, actorIP string) {
	line := fmt.Sprintf("event=token.merged source_owner_id=%q target_owner_id=%q source_token_prefix=%q target_token_prefix=%q tokens_moved=%d resources_moved=%d actor=%q source=%q ip=%q", source, target, sourcePrefix, targetPrefix, tokensMoved, resourcesMoved, auditActor("web", target), "web", actorIP)
	writeOwnerTokenAuditLine(s.auditLogger, line)
}

func (s *Server) handleOwnerTokenForgetWeb(w http.ResponseWriter, r *http.Request) {
	s.clearOwnerCookie(w, r)
	w.Header().Set("Clear-Site-Data", `"storage"`)
	http.Redirect(w, r, "/server/preferences/tokens", http.StatusSeeOther)
}

func (s *Server) handleOwnerTokenPrimaryRevealWeb(w http.ResponseWriter, r *http.Request) {
	if !s.enforceOwnerTokenStrictManagement(w, r) {
		return
	}
	identity, token, ok := s.ownerTokenFromCookie(r)
	if !ok {
		if s.enforceOwnerTokenAuthFailure(w, r) {
			return
		}
		s.renderErrorPage(w, r, http.StatusUnauthorized)
		return
	}
	if identity.Kind != "primary" {
		s.renderErrorPage(w, r, http.StatusForbidden)
		return
	}
	s.setOwnerCookie(w, r, token)
	kind, _, err := s.ownerTokenByID(identity.Owner, identity.ID)
	if err != nil || kind != "primary" {
		s.renderErrorPage(w, r, http.StatusNotFound)
		return
	}
	s.logOwnerTokenEvent("revealed", identity.Owner, identity.Prefix, "web", realIP(r))
	s.setOwnerTokenViewCookie(w, "primary", false)
	s.setOwnerTokenNoticeCookie(w, "revealed", false)
	http.Redirect(w, r, "/server/preferences/tokens#primary", http.StatusSeeOther)
}

func (s *Server) handleOwnerTokenPrimaryRotateWeb(w http.ResponseWriter, r *http.Request) {
	if !s.enforceOwnerTokenStrictManagement(w, r) {
		return
	}
	identity, _, ok := s.ownerTokenFromCookie(r)
	if !ok {
		if s.enforceOwnerTokenAuthFailure(w, r) {
			return
		}
		s.renderErrorPage(w, r, http.StatusUnauthorized)
		return
	}
	if identity.Kind != "primary" {
		s.renderErrorPage(w, r, http.StatusForbidden)
		return
	}
	token, err := s.rotateOwnerToken(identity.Owner, identity.ID, "primary")
	if err != nil {
		s.renderErrorPage(w, r, http.StatusInternalServerError)
		return
	}
	s.logOwnerTokenEvent("rotated", identity.Owner, tokenDisplayPrefix(token), "web", realIP(r))
	s.setOwnerCookie(w, r, token)
	s.setOwnerTokenViewCookie(w, "primary", false)
	s.setOwnerTokenNoticeCookie(w, "rotated", false)
	http.Redirect(w, r, "/server/preferences/tokens#primary", http.StatusSeeOther)
}

func (s *Server) handleOwnerTokenPrimaryRevokeWeb(w http.ResponseWriter, r *http.Request) {
	if !s.enforceOwnerTokenStrictManagement(w, r) {
		return
	}
	identity, _, ok := s.ownerTokenFromCookie(r)
	if !ok {
		if s.enforceOwnerTokenAuthFailure(w, r) {
			return
		}
		s.renderErrorPage(w, r, http.StatusUnauthorized)
		return
	}
	if identity.Kind != "primary" {
		s.renderErrorPage(w, r, http.StatusForbidden)
		return
	}
	var input ownerTokenInput
	if err := decodeOwnerTokenForm(r, &input); err != nil {
		s.renderErrorPage(w, r, http.StatusBadRequest)
		return
	}
	_, _, _, last4, err := ownerTokenRevocationDetails(s.db, identity.Owner)
	if err != nil {
		s.renderErrorPage(w, r, http.StatusInternalServerError)
		return
	}
	if len(input.Confirm) != len(last4) || len(last4) != 4 || subtle.ConstantTimeCompare([]byte(input.Confirm), []byte(last4)) != 1 {
		s.renderErrorPage(w, r, http.StatusBadRequest)
		return
	}
	tokenCount, resourceCount, err := deleteOwnerTokenIdentity(s.db, identity.Owner)
	if err != nil {
		s.renderErrorPage(w, r, http.StatusInternalServerError)
		return
	}
	writeOwnerTokenAuditEntry(s.auditLogger, "revoked", identity.Owner, identity.Prefix, "owner", tokenCount, resourceCount, "web", auditActor("web", identity.Owner), realIP(r))
	s.clearOwnerCookie(w, r)
	s.setOwnerTokenNoticeCookie(w, "revoked", false)
	w.Header().Set("Clear-Site-Data", `"storage"`)
	http.Redirect(w, r, "/server/preferences/tokens", http.StatusSeeOther)
}

func (s *Server) handleOwnerTokenCreateLinkedWeb(w http.ResponseWriter, r *http.Request) {
	identity, primary, ok := s.ownerTokenFromCookie(r)
	if !ok {
		if s.enforceOwnerTokenAuthFailure(w, r) {
			return
		}
		s.renderErrorPage(w, r, http.StatusUnauthorized)
		return
	}
	if !canManageOwnerTokens(identity) {
		s.renderErrorPage(w, r, http.StatusForbidden)
		return
	}
	s.setOwnerCookie(w, r, primary)
	var input ownerTokenInput
	if err := decodeOwnerTokenForm(r, &input); err != nil {
		s.renderErrorPage(w, r, http.StatusBadRequest)
		return
	}
	token, err := s.createLinkedOwnerToken(identity.Owner, input.Name, input.scopeValue(), input.expiryValue())
	if err != nil {
		if errors.Is(err, errOwnerTokenConflict) {
			s.renderErrorPage(w, r, http.StatusConflict)
			return
		}
		if errors.Is(err, errOwnerTokenInput) {
			s.renderErrorPage(w, r, http.StatusBadRequest)
			return
		}
		s.renderErrorPage(w, r, http.StatusInternalServerError)
		return
	}
	s.logOwnerTokenEventAs("created", identity.Owner, tokenDisplayPrefix(token), "web", realIP(r), ownerTokenAuditActor(identity, "web"))
	id, err := s.ownerTokenIDByRaw(token)
	if err != nil {
		s.renderErrorPage(w, r, http.StatusInternalServerError)
		return
	}
	s.setOwnerTokenViewCookie(w, id, false)
	s.setOwnerTokenNoticeCookie(w, "created", false)
	http.Redirect(w, r, "/server/preferences/tokens#token-"+id, http.StatusSeeOther)
}

func (s *Server) handleOwnerTokenLinkedActionWeb(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/reveal") || strings.HasSuffix(r.URL.Path, "/rotate") {
		if !s.enforceOwnerTokenStrictManagement(w, r) {
			return
		}
	}
	identity, primary, ok := s.ownerTokenFromCookie(r)
	if !ok {
		if s.enforceOwnerTokenAuthFailure(w, r) {
			return
		}
		s.renderErrorPage(w, r, http.StatusUnauthorized)
		return
	}
	if !canManageOwnerTokens(identity) {
		s.renderErrorPage(w, r, http.StatusForbidden)
		return
	}
	s.setOwnerCookie(w, r, primary)
	id := chi.URLParam(r, "token_id")
	if !validOwnerTokenID(id) {
		s.renderErrorPage(w, r, http.StatusBadRequest)
		return
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/reveal"):
		kind, _, err := s.ownerTokenByID(identity.Owner, id)
		if err != nil || kind != "linked" {
			s.renderErrorPage(w, r, http.StatusNotFound)
			return
		}
		var prefix string
		idColumn, err := s.tokenIDColumn()
		if err != nil {
			s.renderErrorPage(w, r, http.StatusInternalServerError)
			return
		}
		if err := s.db.QueryRow(fmt.Sprintf(`SELECT token_prefix FROM api_tokens WHERE %s = ? AND owner_id = ?`, idColumn), id, identity.Owner).Scan(&prefix); err != nil {
			s.renderErrorPage(w, r, http.StatusInternalServerError)
			return
		}
		s.logOwnerTokenEventAs("revealed", identity.Owner, prefix, "web", realIP(r), ownerTokenAuditActor(identity, "web"))
		s.setOwnerTokenViewCookie(w, id, false)
		s.setOwnerTokenNoticeCookie(w, "revealed", false)
		http.Redirect(w, r, "/server/preferences/tokens#token-"+id, http.StatusSeeOther)
	case strings.HasSuffix(r.URL.Path, "/rotate"):
		token, err := s.rotateOwnerToken(identity.Owner, id, "linked")
		if err != nil {
			s.renderErrorPage(w, r, http.StatusNotFound)
			return
		}
		s.logOwnerTokenEventAs("rotated", identity.Owner, tokenDisplayPrefix(token), "web", realIP(r), ownerTokenAuditActor(identity, "web"))
		s.setOwnerTokenViewCookie(w, id, false)
		s.setOwnerTokenNoticeCookie(w, "rotated", false)
		http.Redirect(w, r, "/server/preferences/tokens#token-"+id, http.StatusSeeOther)
	case strings.HasSuffix(r.URL.Path, "/update"):
		var input ownerTokenInput
		if err := decodeOwnerTokenForm(r, &input); err != nil {
			s.renderErrorPage(w, r, http.StatusBadRequest)
			return
		}
		if err := s.updateLinkedOwnerToken(identity.Owner, id, input.Name, input.expiryValue()); err != nil {
			if errors.Is(err, errOwnerTokenInput) {
				s.renderErrorPage(w, r, http.StatusBadRequest)
				return
			}
			s.renderErrorPage(w, r, http.StatusNotFound)
			return
		}
		if prefix, err := s.ownerTokenPrefixByID(identity.Owner, id); err == nil {
			s.logOwnerTokenEventAs("updated", identity.Owner, prefix, "web", realIP(r), ownerTokenAuditActor(identity, "web"))
		}
		s.setOwnerTokenNoticeCookie(w, "updated", false)
		http.Redirect(w, r, "/server/preferences/tokens#token-"+id, http.StatusSeeOther)
	case strings.HasSuffix(r.URL.Path, "/revoke"):
		prefix, err := s.revokeLinkedOwnerToken(identity.Owner, id)
		if err != nil {
			s.renderErrorPage(w, r, http.StatusNotFound)
			return
		}
		writeOwnerTokenAuditEntry(s.auditLogger, "revoked", identity.Owner, prefix, "token", 1, 0, "web", ownerTokenAuditActor(identity, "web"), realIP(r))
		s.setOwnerTokenNoticeCookie(w, "revoked", false)
		http.Redirect(w, r, "/server/preferences/tokens#token-"+id, http.StatusSeeOther)
	default:
		s.renderErrorPage(w, r, http.StatusMethodNotAllowed)
	}
}
