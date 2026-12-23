package webapp

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func copyMigrationsThrough(t *testing.T, source, target string, maxIdx int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(target, "meta"), 0755); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(source, "meta", "_journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	var journal struct {
		Version string `json:"version"`
		Dialect string `json:"dialect"`
		Entries []struct {
			Idx         int    `json:"idx"`
			Version     string `json:"version"`
			When        int64  `json:"when"`
			Tag         string `json:"tag"`
			Breakpoints bool   `json:"breakpoints"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(data, &journal); err != nil {
		t.Fatal(err)
	}
	entries := journal.Entries[:0]
	for _, entry := range journal.Entries {
		if entry.Idx > maxIdx {
			continue
		}
		entries = append(entries, entry)
		content, err := os.ReadFile(filepath.Join(source, entry.Tag+".sql"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(target, entry.Tag+".sql"), content, 0644); err != nil {
			t.Fatal(err)
		}
	}
	journal.Entries = entries
	encoded, err := json.Marshal(journal)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "meta", "_journal.json"), encoded, 0644); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationFixesDownloadJobMediaFileForeignKey(t *testing.T) {
	migrations := "../../migrations"
	old := filepath.Join(t.TempDir(), "migrations-old")
	copyMigrationsThrough(t, migrations, old, 12)
	path := filepath.Join(t.TempDir(), "existing.sqlite")
	db, err := OpenDatabase(path, old)
	if err != nil {
		t.Fatal(err)
	}
	now := int64(1700000000000)
	movie, err := db.Exec(`INSERT INTO movies (original_title, release_year, created_at, updated_at)
		VALUES ('Film', 2016, ?, ?)`, now, now)
	if err != nil {
		t.Fatal(err)
	}
	movieID, _ := movie.LastInsertId()
	media, err := db.Exec(`INSERT INTO media_files
		(relative_path, display_name, original_file_name, extension, structure_status,
		movie_id, size_bytes, modified_at, discovered_at, last_seen_at)
		VALUES ('Film (2016)/Film (2016).mkv', 'Film', 'Film (2016).mkv', '.mkv', 'valid',
		?, 5, ?, ?, ?)`, movieID, now, now, now)
	if err != nil {
		t.Fatal(err)
	}
	mediaID, _ := media.LastInsertId()
	if _, err := db.Exec(`INSERT INTO download_jobs
		(hash, original_title, release_year, selected_file_index, selected_file_name,
		status, tmdb_id, created_at, updated_at, completed_at, error_message, media_file_id,
		attempt_count, next_attempt_at, import_keep_seeding)
		VALUES ('hash', 'Film', 2016, 0, 'Film (2016).mkv', 'seeding_library', 42, ?, ?, ?, NULL, ?, 2, NULL, 1)`,
		now, now, now, mediaID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO download_job_files (download_hash, file_index, name, size_bytes, wanted)
		VALUES ('hash', 0, 'Film (2016).mkv', 5, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = OpenDatabase(path, migrations)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var title, selected, status, fileName string
	var year, index, attempts, keepSeeding int
	var tmdb, completed, mediaFile sql.NullInt64
	if err := db.QueryRow(`SELECT original_title, release_year, selected_file_index, selected_file_name,
		status, tmdb_id, completed_at, media_file_id, attempt_count, import_keep_seeding
		FROM legacy_download_jobs WHERE hash = 'hash'`).Scan(&title, &year, &index, &selected, &status,
		&tmdb, &completed, &mediaFile, &attempts, &keepSeeding); err != nil {
		t.Fatal(err)
	}
	if title != "Film" || year != 2016 || index != 0 || selected != "Film (2016).mkv" ||
		status != "seeding_library" || !tmdb.Valid || tmdb.Int64 != 42 || !completed.Valid ||
		!mediaFile.Valid || mediaFile.Int64 != mediaID || attempts != 2 || keepSeeding != 1 {
		t.Fatalf("download job changed during migration: %q %d %d %q %q %v %v %v %d %d",
			title, year, index, selected, status, tmdb, completed, mediaFile, attempts, keepSeeding)
	}
	if err := db.QueryRow(`SELECT name FROM legacy_download_job_files WHERE download_hash = 'hash' AND file_index = 0`).Scan(&fileName); err != nil || fileName != "Film (2016).mkv" {
		t.Fatalf("download job file lost: %q, %v", fileName, err)
	}
	rows, err := db.Query(`PRAGMA foreign_key_list(legacy_download_jobs)`)
	if err != nil {
		t.Fatal(err)
	}
	foundMediaFK := false
	for rows.Next() {
		var id, seq int
		var table, from, to, onUpdate, onDelete, match string
		if err := rows.Scan(&id, &seq, &table, &from, &to, &onUpdate, &onDelete, &match); err != nil {
			t.Fatal(err)
		}
		if table == "media_files" && from == "media_file_id" {
			foundMediaFK = true
			if !strings.EqualFold(onDelete, "SET NULL") {
				t.Fatalf("media_file_id on_delete = %q", onDelete)
			}
		}
	}
	rows.Close()
	if !foundMediaFK {
		t.Fatal("media_file_id foreign key missing")
	}
	var indexSQL sql.NullString
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'index' AND name = 'legacy_download_job_files_hash_index_unique'`).Scan(&indexSQL); err != nil || !indexSQL.Valid || !strings.Contains(strings.ToUpper(indexSQL.String), "UNIQUE") {
		t.Fatalf("legacy_download_job_files unique index lost: %v, %v", indexSQL, err)
	}
	if _, err := db.Exec(`DELETE FROM media_files WHERE id = ?`, mediaID); err != nil {
		t.Fatalf("delete imported media failed: %v", err)
	}
	if err := db.QueryRow(`SELECT media_file_id FROM legacy_download_jobs WHERE hash = 'hash'`).Scan(&mediaFile); err != nil || mediaFile.Valid {
		t.Fatalf("download history was not preserved: %v, %v", mediaFile, err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM legacy_download_job_files WHERE download_hash = 'hash'`).Scan(&attempts); err != nil || attempts != 1 {
		t.Fatalf("download files lost after media delete: %d, %v", attempts, err)
	}
	if _, err := db.Exec(`DELETE FROM legacy_download_jobs WHERE hash = 'hash'`); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM legacy_download_job_files WHERE download_hash = 'hash'`).Scan(&attempts); err != nil || attempts != 0 {
		t.Fatalf("download files cascade lost: %d, %v", attempts, err)
	}
}

func TestDownloadedFileOperationMigrationIsAdditive(t *testing.T) {
	migrations := "../../migrations"
	old := filepath.Join(t.TempDir(), "migrations-old")
	copyMigrationsThrough(t, migrations, old, 21)
	path := filepath.Join(t.TempDir(), "history.sqlite")
	db, err := OpenDatabase(path, old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO operation_history
		(type, title, target, status, created_at, phase, media_file_id, source_path, target_path)
		VALUES ('rename', 'Переименование фильма', '1', 'completed', 100, 'db_applied',
		7, 'Old/a.mkv', 'New/a.mkv')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = OpenDatabase(path, migrations)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var operationType, status, phase, source, target string
	var mediaID int64
	if err := db.QueryRow(`SELECT type, status, phase, media_file_id, source_path, target_path
		FROM operation_history WHERE title = 'Переименование фильма'`).
		Scan(&operationType, &status, &phase, &mediaID, &source, &target); err != nil {
		t.Fatal(err)
	}
	if operationType != "rename" || status != "completed" || phase != "db_applied" ||
		mediaID != 7 || source != "Old/a.mkv" || target != "New/a.mkv" {
		t.Fatalf("existing history changed: %s %s %s %d %s %s",
			operationType, status, phase, mediaID, source, target)
	}
	columns := map[string]bool{}
	rows, err := db.Query(`PRAGMA table_info(operation_history)`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var cid, notNull, pk int
		var name, columnType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			t.Fatal(err)
		}
		columns[name] = true
	}
	rows.Close()
	for _, column := range []string{"downloaded_file_id", "root_kind", "expected_version", "root_identity"} {
		if !columns[column] {
			t.Fatalf("migration did not add %s", column)
		}
	}
	var indexName string
	if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'index'
		AND name = 'operation_history_downloaded_file_idx'`).Scan(&indexName); err != nil {
		t.Fatalf("downloaded file operation index missing: %v", err)
	}
}

func TestFreshDatabaseUsesSetNullForeignKey(t *testing.T) {
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "fresh.sqlite"), "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`PRAGMA foreign_key_list(legacy_download_jobs)`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, seq int
		var table, from, to, onUpdate, onDelete, match string
		if err := rows.Scan(&id, &seq, &table, &from, &to, &onUpdate, &onDelete, &match); err != nil {
			t.Fatal(err)
		}
		if table == "media_files" && from == "media_file_id" && strings.EqualFold(onDelete, "SET NULL") {
			return
		}
	}
	t.Fatal("fresh database does not use ON DELETE SET NULL")
}
