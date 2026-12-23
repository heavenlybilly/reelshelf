package webapp

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reelshelf/server/internal/library"
)

func TestImportedMovieDeletionAndScanPreserveDownloadHistory(t *testing.T) {
	root := t.TempDir()
	db, err := OpenDatabase(filepath.Join(root, "library.sqlite"), "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	media := filepath.Join(root, "media")
	if err := os.Mkdir(media, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE app_settings SET media_path = ? WHERE id = 1", media); err != nil {
		t.Fatal(err)
	}
	app, err := New(Config{SessionTTL: 3600, Assets: root}, db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { app.Stop(); app.Drain() }()

	write := func(relative, content string) {
		t.Helper()
		path := filepath.Join(media, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	scan := func() {
		t.Helper()
		if _, err := app.library.Execute("start-scan", 0, library.MovieInput{}); err != nil {
			t.Fatal(err)
		}
		app.library.Drain()
	}
	write("Film (2016)/Film (2016).mkv", "video")
	scan()
	var mediaID int64
	if err := db.QueryRow(`SELECT id FROM media_files WHERE relative_path = 'Film (2016)/Film (2016).mkv'`).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	if _, err := db.Exec(`INSERT INTO legacy_download_jobs
		(hash, original_title, release_year, selected_file_index, selected_file_name,
		status, tmdb_id, created_at, updated_at, media_file_id)
		VALUES ('hash-scan', 'Film', 2016, 0, 'Film (2016).mkv', 'completed', NULL, ?, ?, ?)`,
		now, now, mediaID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO legacy_download_job_files (download_hash, file_index, name, size_bytes, wanted)
		VALUES ('hash-scan', 0, 'Film (2016).mkv', 5, 1)`); err != nil {
		t.Fatal(err)
	}

	// Ручное удаление файла из медиатеки: сканирование удаляет media_files,
	// а история загрузки остаётся с обнулённой ссылкой.
	if err := os.Remove(filepath.Join(media, "Film (2016)", "Film (2016).mkv")); err != nil {
		t.Fatal(err)
	}
	scan()
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM media_files WHERE id = ?`, mediaID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("media file after manual removal: %d, %v", count, err)
	}
	var mediaFile sql.NullInt64
	if err := db.QueryRow(`SELECT media_file_id FROM legacy_download_jobs WHERE hash = 'hash-scan'`).Scan(&mediaFile); err != nil || mediaFile.Valid {
		t.Fatalf("download job after scan: %v, %v", mediaFile, err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM legacy_download_job_files WHERE download_hash = 'hash-scan'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("download files after scan: %d, %v", count, err)
	}

	// Окончательное удаление из корзины не должно падать на внешнем ключе.
	trashRelative := ".reelshelf-trash/1-1/Film (2016).mkv"
	write(trashRelative, "trashed")
	row, err := db.Exec(`INSERT INTO media_files
		(relative_path, display_name, original_file_name, extension, structure_status, movie_id,
		size_bytes, modified_at, original_relative_path, trash_relative_path, trashed_at,
		discovered_at, last_seen_at)
		VALUES (?, 'Film', 'Film (2016).mkv', '.mkv', 'valid', NULL, 7, ?, 'Film (2016)/Film (2016).mkv', ?, ?, ?, ?)`,
		trashRelative, now, trashRelative, now, now, now)
	if err != nil {
		t.Fatal(err)
	}
	trashID, _ := row.LastInsertId()
	if _, err := db.Exec(`INSERT INTO legacy_download_jobs
		(hash, original_title, release_year, selected_file_index, selected_file_name,
		status, tmdb_id, created_at, updated_at, media_file_id)
		VALUES ('hash-delete', 'Film', 2016, 0, 'Film (2016).mkv', 'completed', NULL, ?, ?, ?)`,
		now, now, trashID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO legacy_download_job_files (download_hash, file_index, name, size_bytes, wanted)
		VALUES ('hash-delete', 0, 'Film (2016).mkv', 7, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := app.library.Execute("delete", trashID, library.MovieInput{}); err != nil {
		t.Fatalf("delete imported film failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(media, filepath.FromSlash(trashRelative))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("trashed file still exists: %v", err)
	}
	if err := db.QueryRow(`SELECT media_file_id FROM legacy_download_jobs WHERE hash = 'hash-delete'`).Scan(&mediaFile); err != nil || mediaFile.Valid {
		t.Fatalf("download job after delete: %v, %v", mediaFile, err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM legacy_download_job_files WHERE download_hash = 'hash-delete'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("download files after delete: %d, %v", count, err)
	}
}
