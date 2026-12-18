package webapp

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"reelshelf/server/internal/reconciliation"
)

func OpenDatabase(path, migrations string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, err
	}
	// Migrations may create a new database; workers open existing files only.
	db, err := reconciliation.OpenWithMode(path, "rwc")
	if err != nil {
		return nil, err
	}
	if err = initializeDatabase(db, migrations); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func initializeDatabase(db *sql.DB, folder string) error {
	if _, err := db.Exec("PRAGMA journal_mode = WAL"); err != nil {
		return err
	}
	journal, err := os.ReadFile(filepath.Join(folder, "meta", "_journal.json"))
	if err != nil {
		return err
	}
	var migrations struct {
		Entries []struct {
			Tag  string `json:"tag"`
			When int64  `json:"when"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(journal, &migrations); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS __drizzle_migrations
		(id SERIAL PRIMARY KEY, hash text NOT NULL, created_at numeric)`); err != nil {
		return err
	}
	var latest int64
	if err := tx.QueryRow("SELECT COALESCE(MAX(created_at), 0) FROM __drizzle_migrations").Scan(&latest); err != nil {
		return err
	}
	for _, entry := range migrations.Entries {
		if entry.When <= latest {
			continue
		}
		source, err := os.ReadFile(filepath.Join(folder, entry.Tag+".sql"))
		if err != nil {
			return err
		}
		for _, sql := range strings.Split(string(source), "--> statement-breakpoint") {
			if _, err := tx.Exec(sql); err != nil {
				return fmt.Errorf("migration %s: %w", entry.Tag, err)
			}
		}
		hash := sha256.Sum256(source)
		if _, err := tx.Exec("INSERT INTO __drizzle_migrations (hash, created_at) VALUES (?, ?)",
			hex.EncodeToString(hash[:]), entry.When); err != nil {
			return err
		}
		latest = entry.When
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO app_settings
		(id, schema_version, revision, scan_interval_seconds) VALUES (1, 1, 1, 300)`); err != nil {
		return err
	}
	return tx.Commit()
}
