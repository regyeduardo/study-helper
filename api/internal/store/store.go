// Package store opens the SQLite database of the service and applies the migrations.
package store

import (
	"database/sql"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/regyeduardo/study-helper/api/migrations"
)

// Open opens (or creates) the database with WAL, foreign keys and a busy timeout, then applies the migrations not applied yet.
func Open(path string) (*sql.DB, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite writes one at a time: one connection avoids "database is locked" between writers.
	db.SetMaxOpenConns(1)
	if err := backupBefore0013IfNeeded(db, path); err != nil {
		db.Close()
		return nil, err
	}
	if err := Migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// backupBefore0013IfNeeded creates a verified VACUUM INTO snapshot in <dir>/copias/ before applying
// 0013_languages_fluency_v2.sql whenever the database already contains legacy language rows (CLAUDE.md rule).
func backupBefore0013IfNeeded(db *sql.DB, path string) error {
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" || cleanPath == ":memory:" || strings.HasPrefix(cleanPath, "file::memory:") {
		return nil
	}
	var hasMigrationsTable int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_migrations'`).Scan(&hasMigrationsTable); err != nil || hasMigrationsTable == 0 {
		return nil
	}
	var applied int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE name = '0013_languages_fluency_v2.sql'`).Scan(&applied); err != nil || applied > 0 {
		return nil
	}
	totalRows := 0
	for _, tbl := range []string{"lang_texts", "lang_items", "lang_cards", "lang_answers"} {
		var exists int
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, tbl).Scan(&exists); err != nil || exists == 0 {
			continue
		}
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM ` + tbl).Scan(&n); err == nil {
			totalRows += n
		}
	}
	if totalRows == 0 {
		return nil
	}

	backupDir := filepath.Join(filepath.Dir(cleanPath), "copias")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return fmt.Errorf("create pre-0013 backup dir: %w", err)
	}
	backupFile := filepath.Join(backupDir, fmt.Sprintf("estudo-pre-0013-%s.db", time.Now().UTC().Format("20060102-150405.000000000Z")))
	escaped := strings.ReplaceAll(backupFile, "'", "''")
	if _, err := db.Exec(`VACUUM INTO '` + escaped + `'`); err != nil {
		return fmt.Errorf("pre-0013 vacuum into backup: %w", err)
	}
	bdb, err := sql.Open("sqlite", backupFile)
	if err != nil {
		return fmt.Errorf("open pre-0013 backup for verification: %w", err)
	}
	defer bdb.Close()
	var check string
	if err := bdb.QueryRow(`PRAGMA integrity_check`).Scan(&check); err != nil || check != "ok" {
		return fmt.Errorf("pre-0013 backup integrity_check failed: %q (%v)", check, err)
	}
	return nil
}

// OpenRead opens the same database for reading only (spec 007, research R5): up to 4 connections that never write, so reads do not wait
// in line behind the one writing connection. SQLite in WAL lets them read while a writer writes; what was committed is what they see.
func OpenRead(path string) (*sql.DB, error) {
	dsn := fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// Migrate applies, in name order, each file of migrations/ not yet in schema_migrations, each in its own transaction.
// Applying again changes nothing.
func Migrate(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (name TEXT PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		return err
	}
	names, err := fs.Glob(migrations.Files, "*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, name := range names {
		var done int
		if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE name = ?`, name).Scan(&done); err != nil {
			return err
		}
		if done > 0 {
			continue
		}
		body, err := migrations.Files.ReadFile(name)
		if err != nil {
			return err
		}
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(string(body)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %s: %w", strings.TrimSuffix(name, ".sql"), err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations (name, applied_at) VALUES (?, ?)`, name, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}
