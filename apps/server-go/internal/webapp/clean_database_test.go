package webapp

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestStage8BArchiveMigrationAndRollback(t *testing.T) {
	const migrations = "../../migrations"
	root := t.TempDir()
	old := filepath.Join(root, "old-migrations")
	copyMigrationsThrough(t, migrations, old, 23)
	path := filepath.Join(root, "upgrade.sqlite")
	backup := filepath.Join(root, "before-0024.sqlite")
	db, err := OpenDatabase(path, old)
	if err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a", 40)
	newHash := strings.Repeat("b", 40)
	for _, statement := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO download_jobs(hash,original_title,release_year,selected_file_index,selected_file_name,status,tmdb_id,created_at,updated_at,attempt_count,import_keep_seeding,add_pending) VALUES(?,'Old Film',2016,3,'old.mkv','error',42,1,2,4,1,1)`, []any{hash}},
		{`INSERT INTO download_job_files(download_hash,file_index,name,size_bytes,wanted) VALUES(?,3,'old.mkv',123,1)`, []any{hash}},
		{`INSERT INTO torrent_tasks(info_hash,name,comment,added_at,updated_at) VALUES(?,'Independent','comment',1,1)`, []any{newHash}},
		{`INSERT INTO downloaded_files(relative_path,file_type,size_bytes,modified_at,first_seen_at,last_seen_at,updated_at) VALUES('free.mkv','video',6,1,1,1,1)`, nil},
		{`INSERT INTO operation_history(type,title,status,created_at) VALUES('import','Historical import','completed',1)`, nil},
		{`UPDATE app_settings SET revision=7,media_path='/previous/media',downloads_path='/previous/downloads' WHERE id=1`, nil},
	} {
		if _, err = db.Exec(statement.sql, statement.args...); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = Backup(path, backup); err != nil {
		t.Fatal(err)
	}
	db, err = OpenDatabase(path, migrations)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var title, name, status, comment, mediaPath, downloadsPath string
	var index, tmdb, attempts, seed, pending, size, wanted, revision int
	if err = db.QueryRow(`SELECT j.original_title,j.selected_file_index,j.status,j.tmdb_id,j.attempt_count,j.import_keep_seeding,j.add_pending,f.name,f.size_bytes,f.wanted FROM legacy_download_jobs j JOIN legacy_download_job_files f ON f.download_hash=j.hash WHERE j.hash=?`, hash).Scan(&title, &index, &status, &tmdb, &attempts, &seed, &pending, &name, &size, &wanted); err != nil {
		t.Fatal(err)
	}
	if title != "Old Film" || index != 3 || status != "error" || tmdb != 42 || attempts != 4 || seed != 1 || pending != 1 || name != "old.mkv" || size != 123 || wanted != 1 {
		t.Fatal("legacy job or selected file changed in archive migration")
	}
	if err = db.QueryRow(`SELECT comment FROM torrent_tasks WHERE info_hash=?`, newHash).Scan(&comment); err != nil || comment != "comment" {
		t.Fatalf("independent task changed: %q %v", comment, err)
	}
	if err = db.QueryRow(`SELECT revision,media_path,downloads_path FROM app_settings WHERE id=1`).Scan(&revision, &mediaPath, &downloadsPath); err != nil || revision != 7 || mediaPath != "/previous/media" || downloadsPath != "/previous/downloads" {
		t.Fatalf("settings changed: %d %q %q %v", revision, mediaPath, downloadsPath, err)
	}
	for _, query := range []string{`SELECT count(*) FROM downloaded_files WHERE relative_path='free.mkv' AND size_bytes=6`, `SELECT count(*) FROM operation_history WHERE type='import' AND title='Historical import'`, `SELECT count(*) FROM __drizzle_migrations WHERE created_at=1797200011000`} {
		var count int
		if err = db.QueryRow(query).Scan(&count); err != nil || count != 1 {
			t.Fatalf("migration lost data: %s: %d %v", query, count, err)
		}
	}
	var count int
	if err = db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('download_jobs','download_job_files')`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("old active tables remain: %d %v", count, err)
	}
	var integrity string
	if err = db.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity: %q %v", integrity, err)
	}
	if err = db.QueryRow(`SELECT count(*) FROM pragma_foreign_key_check`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("foreign key violations: %d %v", count, err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = OpenDatabase(path, migrations)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(`SELECT count(*) FROM legacy_download_jobs`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("archive after re-open: %d %v", count, err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	// Restore to a separate database and open with the pre-0024 migration set.
	restored := filepath.Join(root, "restored.sqlite")
	if err = Restore(backup, restored); err != nil {
		t.Fatal(err)
	}
	before, err := OpenDatabase(restored, old)
	if err != nil {
		t.Fatal(err)
	}
	defer before.Close()
	if err = before.QueryRow(`SELECT count(*) FROM download_jobs WHERE hash=? AND add_pending=1`, hash).Scan(&count); err != nil || count != 1 {
		t.Fatalf("rollback did not restore old schema: %d %v", count, err)
	}
	if err = before.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='legacy_download_jobs'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("rollback retained archive schema: %d %v", count, err)
	}
}

func TestStage8BCleanStartLibraryAndRestart(t *testing.T) {
	app := newSettingsTestApp(t, nil)
	for relative, content := range map[string]string{"Arrival (2016)/Arrival (2016).mkv": "video one", "Dune (2021)/Dune (2021).mp4": "video two", "Dune (2021)/notes.txt": "metadata notes", "Loose/clip.webm": "unmatched video"} {
		path := filepath.Join(app.media, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(app.downloads, "manual.mkv"), []byte("download"), 0644); err != nil {
		t.Fatal(err)
	}
	mediaBefore, downloadsBefore := snapshotFiles(t, app.media), snapshotFiles(t, app.downloads)
	app.putPath(true, app.media, http.StatusOK)
	app.putPath(false, app.downloads, http.StatusOK)
	if err := app.app.library.WaitForScan(); err != nil {
		t.Fatal(err)
	}
	if err := app.app.downloaded.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	var originalMediaID, originalMovieID, originalDownloadID int64
	if err := app.db.QueryRow(`SELECT id,movie_id FROM media_files WHERE relative_path='Arrival (2016)/Arrival (2016).mkv'`).Scan(&originalMediaID, &originalMovieID); err != nil {
		t.Fatal(err)
	}
	if err := app.db.QueryRow(`SELECT id FROM downloaded_files WHERE relative_path='manual.mkv'`).Scan(&originalDownloadID); err != nil {
		t.Fatal(err)
	}
	app.downloadedRequest(t, http.MethodGet, "/api/library", "", true, false, http.StatusOK)
	app.downloadedRequest(t, http.MethodGet, "/api/downloaded-files", "", true, false, http.StatusOK)
	app.app.Stop()
	app.app.Drain()
	if err := app.db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := OpenDatabase(filepath.Join(app.root, "settings.sqlite"), "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	server, err := New(Config{SessionTTL: 3600, Assets: app.root}, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Stop(); server.Drain() })
	app.db, app.app = db, server
	// The original authenticated session and settings survive process restart.
	result := app.downloadedRequest(t, http.MethodGet, "/api/settings", "", true, false, http.StatusOK)
	if result["mediaPath"] != app.media || result["downloadsPath"] != app.downloads || result["revision"] != float64(app.revision) {
		t.Fatalf("settings after restart: %v", result)
	}
	app.downloadedRequest(t, http.MethodGet, "/api/library", "", true, false, http.StatusOK)
	app.downloadedRequest(t, http.MethodGet, "/api/downloaded-files", "", true, false, http.StatusOK)
	if err = server.library.WaitForScan(); err != nil {
		t.Fatal(err)
	}
	if err = server.downloaded.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	var mediaID, movieID, downloadID int64
	if err = db.QueryRow(`SELECT id,movie_id FROM media_files WHERE relative_path='Arrival (2016)/Arrival (2016).mkv'`).Scan(&mediaID, &movieID); err != nil || mediaID != originalMediaID || movieID != originalMovieID {
		t.Fatalf("media identity after restart: %d %d %v", mediaID, movieID, err)
	}
	if err = db.QueryRow(`SELECT id FROM downloaded_files WHERE relative_path='manual.mkv'`).Scan(&downloadID); err != nil || downloadID != originalDownloadID {
		t.Fatalf("download identity after restart: %d %v", downloadID, err)
	}
	for table, want := range map[string]int{"media_files": 3, "movies": 2, "downloaded_files": 1, "torrent_tasks": 0, "file_imports": 0, "legacy_download_jobs": 0, "legacy_download_job_files": 0, "administrators": 1} {
		var count int
		if err = db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != want {
			t.Fatalf("%s: %d want %d %v", table, count, want, err)
		}
	}
	history := app.downloadedRequest(t, http.MethodGet, "/api/operations", "", true, false, http.StatusOK)["legacyDownloads"].(map[string]any)
	if history["totalJobs"] != float64(0) || history["unresolvedCount"] != float64(0) {
		t.Fatalf("clean database contains legacy jobs: %v", history)
	}
	if !reflect.DeepEqual(mediaBefore, snapshotFiles(t, app.media)) || !reflect.DeepEqual(downloadsBefore, snapshotFiles(t, app.downloads)) {
		t.Fatal("existing files changed during clean setup or restart")
	}
}
