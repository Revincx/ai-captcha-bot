package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// SQLiteStore wraps the embedded pure-Go SQLite database and repositories.
type SQLiteStore struct {
	db          *sql.DB
	Groups      *GroupRepo
	Cache       *CacheRepo
	Pending     *PendingRepo
	Audit       *AuditRepo
	Connections *ConnectionRepo
}

// NewSQLite opens (or creates) the SQLite database file, configures WAL mode,
// and runs idempotent schema migrations.
func NewSQLite(path string) (*SQLiteStore, error) {
	if path != ":memory:" {
		dir := filepath.Dir(path)
		if dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("create sqlite dir %q: %w", dir, err)
			}
		}
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", path, err)
	}
	// Serialize writes safely inside a single connection to avoid SQLITE_BUSY under -race.
	db.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("exec %q: %w", p, err)
		}
	}

	if err := migrate(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate sqlite: %w", err)
	}

	return &SQLiteStore{
		db:          db,
		Groups:      &GroupRepo{db: db},
		Cache:       &CacheRepo{db: db},
		Pending:     &PendingRepo{db: db},
		Audit:       &AuditRepo{db: db},
		Connections: &ConnectionRepo{db: db},
	}, nil
}

func migrate(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS group_configs (
			chat_id     INTEGER PRIMARY KEY,
			mode        TEXT    NOT NULL,
			config_json TEXT    NOT NULL,
			updated_at  INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS decision_cache (
			cache_key    TEXT    PRIMARY KEY,
			chat_id      INTEGER NOT NULL,
			user_id      INTEGER NOT NULL,
			profile_hash TEXT    NOT NULL,
			result_json  TEXT    NOT NULL,
			expires_at   INTEGER NOT NULL,
			created_at   INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_decision_cache_chat_user ON decision_cache(chat_id, user_id);`,
		`CREATE INDEX IF NOT EXISTS idx_decision_cache_expires ON decision_cache(expires_at);`,
		`CREATE TABLE IF NOT EXISTS pending_verifications (
			id           TEXT    PRIMARY KEY,
			chat_id      INTEGER NOT NULL,
			user_id      INTEGER NOT NULL,
			user_chat_id INTEGER NOT NULL DEFAULT 0,
			query_id     TEXT    NOT NULL DEFAULT '',
			mode         TEXT    NOT NULL,
			reason       TEXT    NOT NULL,
			status       TEXT    NOT NULL,
			external_ref       TEXT    NOT NULL DEFAULT '',
			message_id         INTEGER NOT NULL DEFAULT 0,
			service_message_id INTEGER NOT NULL DEFAULT 0,
			result_json        TEXT    NOT NULL DEFAULT '',
			expires_at   INTEGER NOT NULL DEFAULT 0,
			created_at   INTEGER NOT NULL,
			updated_at   INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_pending_chat_user_status ON pending_verifications(chat_id, user_id, status);`,
		`CREATE INDEX IF NOT EXISTS idx_pending_status_expires ON pending_verifications(status, expires_at);`,
		`CREATE INDEX IF NOT EXISTS idx_pending_external_ref ON pending_verifications(external_ref);`,
		`CREATE TABLE IF NOT EXISTS audit_logs (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			chat_id        INTEGER NOT NULL,
			user_id        INTEGER NOT NULL,
			username       TEXT    NOT NULL DEFAULT '',
			mode           TEXT    NOT NULL,
			verdict        TEXT    NOT NULL,
			action         TEXT    NOT NULL,
			composite_risk REAL    NOT NULL,
			from_cache     INTEGER NOT NULL,
			provider       TEXT    NOT NULL,
			result_json    TEXT    NOT NULL,
			created_at     INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_audit_chat_created ON audit_logs(chat_id, created_at);`,
		`CREATE TABLE IF NOT EXISTS admin_connections (
			user_id      INTEGER PRIMARY KEY,
			chat_id      INTEGER NOT NULL,
			chat_type    TEXT    NOT NULL DEFAULT '',
			chat_title   TEXT    NOT NULL DEFAULT '',
			connected_at INTEGER NOT NULL
		);`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	if err := ensureColumn(db, "pending_verifications", "query_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := ensureColumn(db, "pending_verifications", "service_message_id", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	return nil
}

// ensureColumn idempotently adds a column to an existing table if absent.
func ensureColumn(db *sql.DB, table, column, definition string) error {
	rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s);", table))
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s;", table, column, definition))
	return err
}

// Close releases the underlying SQLite connection.
func (s *SQLiteStore) Close() error {
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}
