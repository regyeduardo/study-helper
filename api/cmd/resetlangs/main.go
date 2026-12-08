package main

import (
	"database/sql"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// langTables lists ONLY the language module tables to reset cleanly (never touches user, library, notes, blobs, or metrics).
var langTables = []string{
	"lang_answers",
	"lang_card_schedule",
	"lang_card_items",
	"lang_text_cards",
	"lang_text_items",
	"lang_progress",
	"lang_cards",
	"lang_item_needs",
	"lang_items",
	"lang_equivalences",
	"lang_texts",
	"lang_recordings",
	"lang_structure_state",
	"lang_user_challenges",
	"lang_roadmap_state",
	"lang_global_cards",
	"lang_global_items",
	"lang_global_equivalences",
	"lang_global_challenges",
	"lang_global_audio",
}

// ResetLanguages creates a verified backup via VACUUM INTO + PRAGMA integrity_check (CLAUDE.md mandatory rule)
// and then deletes ONLY legacy language data, preserving 100% of users, library items, notes, and recordings.
func ResetLanguages(dbPath, backupDir string, now time.Time) (backupPath string, clearedTables int, err error) {
	if strings.TrimSpace(dbPath) == "" {
		return "", 0, fmt.Errorf("db path is required")
	}
	if _, err := os.Stat(dbPath); err != nil {
		return "", 0, fmt.Errorf("stat db: %w", err)
	}
	if backupDir == "" {
		backupDir = filepath.Join(filepath.Dir(dbPath), "copias")
	}
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return "", 0, fmt.Errorf("mkdir backup dir: %w", err)
	}
	backupPath = filepath.Join(backupDir, fmt.Sprintf("estudo-pre-langs-reset-%s.db", now.UTC().Format("2006-01-02_150405Z")))

	db, err := sql.Open("sqlite", dbPath+"?_busy_timeout=15000")
	if err != nil {
		return "", 0, fmt.Errorf("open db: %w", err)
	}
	defer db.Close()

	// Step 1: Atomic consistent snapshot via VACUUM INTO
	safeOut := strings.ReplaceAll(backupPath, "'", "''")
	if _, err := db.Exec(`VACUUM INTO '` + safeOut + `'`); err != nil {
		return "", 0, fmt.Errorf("vacuum into backup: %w", err)
	}

	// Step 2: Verify backup integrity BEFORE modifying anything
	bdb, err := sql.Open("sqlite", backupPath)
	if err != nil {
		return "", 0, fmt.Errorf("open backup for verification: %w", err)
	}
	var check string
	err = bdb.QueryRow(`PRAGMA integrity_check`).Scan(&check)
	_ = bdb.Close()
	if err != nil || check != "ok" {
		return "", 0, fmt.Errorf("backup integrity_check failed: %q (%v)", check, err)
	}

	// Step 3: Clear ONLY language tables inside a single transaction
	tx, err := db.Begin()
	if err != nil {
		return backupPath, 0, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	for _, table := range langTables {
		var exists int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&exists); err != nil {
			return backupPath, 0, err
		}
		if exists == 0 {
			continue
		}
		if _, err := tx.Exec(`DELETE FROM ` + table); err != nil {
			return backupPath, 0, fmt.Errorf("clear %s: %w", table, err)
		}
		clearedTables++
	}
	if err := tx.Commit(); err != nil {
		return backupPath, 0, fmt.Errorf("commit reset: %w", err)
	}
	return backupPath, clearedTables, nil
}

func main() {
	dbPath := flag.String("db", "/data/estudo.db", "Path to SQLite database")
	backupDir := flag.String("backup-dir", "", "Directory for verified pre-reset backup (defaults to <db-dir>/copias)")
	flag.Parse()

	backup, n, err := ResetLanguages(*dbPath, *backupDir, time.Now().UTC())
	if err != nil {
		log.Fatalf("resetlangs failed: %v", err)
	}
	fmt.Printf("backup verificado: %s\ntabelas de idiomas limpas: %d (demais dados preservados)\n", backup, n)
}
