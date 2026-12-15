// Package store is the embedded SQLite database for auth, books, parts, and
// sync state. The app does not read the audible-cli auth file once imported.
package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

// Store wraps the SQLite database.
type Store struct {
	db   *sql.DB
	Path string
}

const schema = `
CREATE TABLE IF NOT EXISTS meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS auth (
    id                  INTEGER PRIMARY KEY CHECK (id = 1),
    marketplace         TEXT NOT NULL,
    locale_code         TEXT,
    adp_token           TEXT,
    device_private_key  TEXT,
    access_token        TEXT,
    refresh_token       TEXT,
    expires             REAL,
    website_cookies     TEXT,
    store_cookie        TEXT,
    device_name         TEXT,
    device_serial       TEXT,
    device_type         TEXT,
    customer_id         TEXT,
    customer_name       TEXT,
    activation_bytes    TEXT,
    updated_at          TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS books (
    asin              TEXT PRIMARY KEY,
    parent_asin       TEXT,
    title             TEXT,
    subtitle          TEXT,
    authors_json      TEXT,
    narrators_json    TEXT,
    series_title      TEXT,
    series_sequence   TEXT,
    publisher         TEXT,
    description       TEXT,
    copyright         TEXT,
    genre             TEXT,
    release_date      TEXT,
    purchase_date     TEXT,
    date_added        TEXT,
    runtime_min       INTEGER,
    delivery_type     TEXT,
    content_type      TEXT,
    is_ayce           INTEGER,
    codecs_json       TEXT,
    cover_url         TEXT,
    pdf_url           TEXT,
    raw_json          TEXT,
    status            TEXT NOT NULL DEFAULT 'new',
    output_path       TEXT,
    output_bytes      INTEGER,
    duration          REAL,
    chapters          INTEGER,
    has_cover         INTEGER,
    mode              TEXT,
    error             TEXT,
    first_seen_at     TEXT NOT NULL,
    last_seen_at      TEXT NOT NULL,
    updated_at        TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_books_parent ON books(parent_asin);
CREATE INDEX IF NOT EXISTS idx_books_status ON books(status);

CREATE TABLE IF NOT EXISTS parts (
    parent_asin   TEXT NOT NULL,
    asin          TEXT NOT NULL,
    part_index    INTEGER NOT NULL,
    runtime_min   INTEGER,
    title         TEXT,
    subtitle      TEXT,
    codecs_json   TEXT,
    status        TEXT NOT NULL DEFAULT 'new',
    source_path   TEXT,
    output_path   TEXT,
    bytes         INTEGER,
    error         TEXT,
    updated_at    TEXT NOT NULL,
    PRIMARY KEY (parent_asin, asin)
);
CREATE INDEX IF NOT EXISTS idx_parts_parent ON parts(parent_asin);

CREATE TABLE IF NOT EXISTS runs (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    started_at  TEXT NOT NULL,
    finished_at TEXT,
    done        INTEGER DEFAULT 0,
    skipped     INTEGER DEFAULT 0,
    failed      INTEGER DEFAULT 0,
    error       TEXT
);

CREATE TABLE IF NOT EXISTS unmatched_files (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    path        TEXT NOT NULL UNIQUE,
    title       TEXT,
    author      TEXT,
    asin        TEXT,
    bytes       INTEGER,
    duration    REAL,
    chapters    INTEGER,
    has_cover   INTEGER,
    updated_at  TEXT NOT NULL
);
`

// ValidASIN reports whether asin is safe to use as a filename/directory component.
func ValidASIN(asin string) bool {
	if len(asin) == 0 || len(asin) > 64 {
		return false
	}
	for i := 0; i < len(asin); i++ {
		c := asin[i]
		isAZ := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
		is09 := c >= '0' && c <= '9'
		if !isAZ && !is09 && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func isSQLIdent(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		if !((c >= 'a' && c <= 'z') || (i > 0 && isDigit) || c == '_') {
			return false
		}
	}
	return true
}

// Open opens (or creates) the database.
func Open(path string) (*Store, error) {
	if path == "" {
		return nil, fmt.Errorf("store: empty path")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	_ = os.Chmod(dir, 0o700)
	// Pre-create with 0600 so the DB is never exposed under a permissive umask.
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600); err != nil {
		return nil, err
	} else {
		_ = f.Close()
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	// One writer avoids SQLITE_BUSY during concurrent UI/pipeline access.
	db.SetMaxOpenConns(1)
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA busy_timeout=5000",
		"PRAGMA foreign_keys=ON",
		"PRAGMA synchronous=NORMAL",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, err
		}
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db: db, Path: path}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		db.Close()
		return nil, err
	}
	for _, sidecar := range []string{path + "-wal", path + "-shm"} {
		_ = os.Chmod(sidecar, 0o600)
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 3 {
		if _, err := s.db.Exec("PRAGMA user_version = 3"); err != nil {
			return err
		}
	}
	// Forward-compatible columns for existing databases.
	for _, col := range []struct {
		table, name, typ string
	}{
		{"auth", "with_username", "INTEGER DEFAULT 0"},
		{"books", "staged_source_path", "TEXT"},
		{"books", "staged_voucher_path", "TEXT"},
		{"books", "staged_cover_path", "TEXT"},
		{"books", "staged_chapters_path", "TEXT"},
		{"books", "staged_pdf_path", "TEXT"},
		{"books", "staged_m4b_path", "TEXT"},
		{"books", "staged_mode", "TEXT"},
		{"books", "output_pdf_path", "TEXT"},
		{"books", "has_pdf", "INTEGER DEFAULT 0"},
		{"parts", "title", "TEXT"},
		{"parts", "subtitle", "TEXT"},
		{"parts", "codecs_json", "TEXT"},
	} {
		if err := s.ensureColumn(col.table, col.name, col.typ); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_books_recent ON books(purchase_date DESC, date_added DESC)`); err != nil {
		return err
	}
	return nil
}

func (s *Store) ensureColumn(table, column, typ string) error {
	if !isSQLIdent(table) || !isSQLIdent(column) || strings.TrimSpace(typ) == "" || strings.Contains(typ, ";") {
		return fmt.Errorf("store: invalid column definition %s.%s %q", table, column, typ)
	}
	rows, err := s.db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return fmt.Errorf("store: inspect %s: %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return fmt.Errorf("store: scan %s table_info: %w", table, err)
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("store: %s table_info: %w", table, err)
	}
	if _, err := s.db.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " " + typ); err != nil {
		return fmt.Errorf("store: add %s.%s: %w", table, column, err)
	}
	return nil
}

// GetMeta returns a metadata value, or "".
func (s *Store) GetMeta(key string) string {
	var v string
	_ = s.db.QueryRow("SELECT value FROM meta WHERE key = ?", key).Scan(&v)
	return v
}

// SetMeta sets a metadata value.
func (s *Store) SetMeta(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO meta(key, value) VALUES(?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}
