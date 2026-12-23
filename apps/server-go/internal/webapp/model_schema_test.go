package webapp

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"reelshelf/server/internal/library"
)

func TestFreshDatabaseCreatesIndependentTorrentFileModel(t *testing.T) {
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "fresh-model.sqlite"), "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	requiredTables := []string{
		"movies", "media_files", "legacy_download_jobs", "legacy_download_job_files",
		"torrent_tasks", "torrent_task_files", "downloaded_files",
		"torrent_file_links", "file_imports", "download_scans",
		"download_scan_errors", "operation_history",
	}
	for _, table := range requiredTables {
		var name string
		if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name); err != nil {
			t.Fatalf("table %s missing: %v", table, err)
		}
	}

	var oldTables int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('download_jobs','download_job_files')`).Scan(&oldTables); err != nil || oldTables != 0 {
		t.Fatalf("old active schema remains: %d %v", oldTables, err)
	}

	hash := strings.Repeat("a", 40)
	result, err := db.Exec(`INSERT INTO torrent_tasks
		(info_hash, name, download_dir, comment, added_at, updated_at)
		VALUES (?, 'Film (2016)', 'Film (2016)', 'night download', 1, 1)`, hash)
	if err != nil {
		t.Fatal(err)
	}
	firstTaskID, _ := result.LastInsertId()
	var managed, autoRemove int
	var technicalState, operationState, comment string
	if err := db.QueryRow(`SELECT managed, auto_remove_after_complete, technical_state, operation_state, comment
		FROM torrent_tasks WHERE id = ?`, firstTaskID).
		Scan(&managed, &autoRemove, &technicalState, &operationState, &comment); err != nil {
		t.Fatal(err)
	}
	if managed != 1 || autoRemove != 0 || technicalState != "unknown" || operationState != "active" ||
		comment != "night download" {
		t.Fatalf("torrent task defaults changed: managed=%d auto=%d technical=%q operation=%q comment=%q",
			managed, autoRemove, technicalState, operationState, comment)
	}
	if _, err := db.Exec(`INSERT INTO torrent_tasks
		(info_hash, name, download_dir, added_at, updated_at)
		VALUES (?, 'Duplicate', 'Duplicate', 1, 1)`, hash); err == nil {
		t.Fatal("second active managed task with the same info hash was accepted")
	}
	if _, err := db.Exec(`INSERT INTO torrent_tasks
		(info_hash, name, download_dir, managed, added_at, updated_at)
		VALUES (?, 'External copy', 'External copy', 0, 1, 1)`, hash); err != nil {
		t.Fatalf("external read-only task rejected: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO torrent_tasks
		(info_hash, name, download_dir, comment, added_at, updated_at)
		VALUES (?, 'Too long', 'Too long', ?, 1, 1)`, strings.Repeat("b", 40), strings.Repeat("x", 501)); err == nil {
		t.Fatal("comment longer than 500 characters was accepted")
	}
	if _, err := db.Exec(`UPDATE torrent_tasks SET operation_state = 'removed', removed_at = 2 WHERE id = ?`, firstTaskID); err != nil {
		t.Fatal(err)
	}
	result, err = db.Exec(`INSERT INTO torrent_tasks
		(info_hash, name, download_dir, comment, auto_remove_after_complete, technical_state, operation_state,
		added_at, updated_at)
		VALUES (?, 'Film (2016) retry', 'Film (2016) retry', '', 1, 'downloading', 'pending_add', 3, 3)`, hash)
	if err != nil {
		t.Fatalf("new instance after removal rejected: %v", err)
	}
	secondTaskID, _ := result.LastInsertId()
	if secondTaskID == firstTaskID {
		t.Fatal("repeated info hash reused the previous task instance ID")
	}

	result, err = db.Exec(`INSERT INTO downloaded_files
		(relative_path, file_type, size_bytes, modified_at, file_identity,
		first_seen_at, last_seen_at, download_comment, updated_at)
		VALUES ('Film (2016)/Film (2016).mkv', 'video', 5, 1, 'identity-1', 1, 1, 'saved comment', 1)`)
	if err != nil {
		t.Fatal(err)
	}
	downloadedFileID, _ := result.LastInsertId()
	if _, err := db.Exec(`INSERT INTO downloaded_files
		(relative_path, modified_at, first_seen_at, last_seen_at, updated_at)
		VALUES ('Film (2016)/Film (2016).mkv', 1, 1, 1, 1)`); err == nil {
		t.Fatal("duplicate active downloaded file path was accepted")
	}
	if _, err := db.Exec(`UPDATE downloaded_files SET availability_state = 'trashed',
		original_relative_path = relative_path, trash_relative_path = '.reelshelf-trash/1/film.mkv',
		trashed_at = 2, updated_at = 2 WHERE id = ?`, downloadedFileID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO downloaded_files
		(relative_path, modified_at, first_seen_at, last_seen_at, updated_at)
		VALUES ('Film (2016)/Film (2016).mkv', 1, 1, 1, 1)`); err != nil {
		t.Fatalf("new active file after trashing old record rejected: %v", err)
	}
	result, err = db.Exec(`INSERT INTO torrent_task_files
		(task_id, file_index, expected_relative_path, size_bytes, wanted,
		downloaded_bytes, completeness_state, complete_confirmed_at, created_at, updated_at)
		VALUES (?, 0, 'Film (2016)/Film (2016).mkv', 5, 1, 5, 'confirmed_complete', 3, 3, 3)`,
		secondTaskID)
	if err != nil {
		t.Fatal(err)
	}
	taskFileID, _ := result.LastInsertId()
	if _, err := db.Exec(`INSERT INTO torrent_task_files
		(task_id, file_index, expected_relative_path, created_at, updated_at)
		VALUES (?, 0, 'other', 3, 3)`, secondTaskID); err == nil {
		t.Fatal("duplicate task file index was accepted")
	}
	result, err = db.Exec(`INSERT INTO torrent_file_links
		(task_id, task_file_id, downloaded_file_id, info_hash, task_name, file_index,
		root_kind, relative_path, file_identity, link_kind, confidence, observed_at)
		VALUES (?, ?, ?, ?, 'Film (2016)', 0, 'downloads', 'Film (2016)/Film (2016).mkv',
		'identity-1', 'path', 'confirmed', 4)`,
		secondTaskID, taskFileID, downloadedFileID, hash)
	if err != nil {
		t.Fatal(err)
	}
	linkID, _ := result.LastInsertId()
	if _, err := db.Exec(`DELETE FROM torrent_tasks WHERE id = ?`, secondTaskID); err != nil {
		t.Fatal(err)
	}
	var taskFiles, sourceTasks int
	if err := db.QueryRow(`SELECT count(*) FROM torrent_task_files WHERE task_id = ?`, secondTaskID).Scan(&taskFiles); err != nil || taskFiles != 0 {
		t.Fatalf("task files were not cascaded: %d, %v", taskFiles, err)
	}
	var linkHash string
	var linkTaskID, linkTaskFileID sql.NullInt64
	if err := db.QueryRow(`SELECT info_hash, task_id, task_file_id FROM torrent_file_links WHERE id = ?`, linkID).
		Scan(&linkHash, &linkTaskID, &linkTaskFileID); err != nil {
		t.Fatal(err)
	}
	if linkHash != hash || linkTaskID.Valid || linkTaskFileID.Valid {
		t.Fatalf("link history changed after task deletion: hash=%q task=%v file=%v",
			linkHash, linkTaskID, linkTaskFileID)
	}
	if err := db.QueryRow(`SELECT count(*) FROM downloaded_files WHERE id = ?`, downloadedFileID).Scan(&sourceTasks); err != nil || sourceTasks != 1 {
		t.Fatalf("downloaded file was deleted with task: %d, %v", sourceTasks, err)
	}

	now := int64(1)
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
		?, 5, 1, 1, 1)`, movieID)
	if err != nil {
		t.Fatal(err)
	}
	mediaID, _ := media.LastInsertId()
	operation, err := db.Exec(`INSERT INTO operation_history (type, title, status, created_at)
		VALUES ('import', 'Импорт', 'queued', 1)`)
	if err != nil {
		t.Fatal(err)
	}
	operationID, _ := operation.LastInsertId()
	importResult, err := db.Exec(`INSERT INTO file_imports
		(source_file_id, source_relative_path, source_file_identity, source_size_bytes,
		source_version, source_root_identity, target_movie_id, target_media_file_id,
		target_relative_path, target_root_identity, state, operation_history_id, created_at, updated_at)
		VALUES (?, 'Film (2016)/Film (2016).mkv', 'identity-1', 5, 1, 'downloads-root',
		?, ?, 'Film (2016)/Film (2016).mkv', 'media-root', 'queued', ?, 1, 1)`,
		downloadedFileID, movieID, mediaID, operationID)
	if err != nil {
		t.Fatal(err)
	}
	importID, _ := importResult.LastInsertId()
	if _, err := db.Exec(`INSERT INTO download_scans
		(status, trigger, started_at, discovered_files, added_files, changed_files, missing_files, error_count)
		VALUES ('completed_with_errors', 'manual', 1, 1, 1, 0, 0, 1)`); err != nil {
		t.Fatal(err)
	}
	scan, err := db.Exec(`INSERT INTO download_scans
		(status, trigger, started_at, discovered_files, added_files, changed_files, missing_files, error_count)
		VALUES ('running', 'manual', 2, 0, 0, 0, 0, 0)`)
	if err != nil {
		t.Fatal(err)
	}
	scanID, _ := scan.LastInsertId()
	if _, err := db.Exec(`INSERT INTO download_scan_errors (scan_id, relative_path, code, message)
		VALUES (?, 'bad', 'EACCES', 'denied')`, scanID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM download_scans WHERE id = ?`, scanID); err != nil {
		t.Fatal(err)
	}
	var scanErrors int
	if err := db.QueryRow(`SELECT count(*) FROM download_scan_errors`).Scan(&scanErrors); err != nil || scanErrors != 0 {
		t.Fatalf("download scan errors were not cascaded: %d, %v", scanErrors, err)
	}

	if _, err := db.Exec(`DELETE FROM media_files WHERE id = ?`, mediaID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM movies WHERE id = ?`, movieID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM downloaded_files WHERE id = ?`, downloadedFileID); err != nil {
		t.Fatal(err)
	}
	var sourceFileID, targetMovieID, targetMediaID sql.NullInt64
	var sourcePath, targetPath string
	if err := db.QueryRow(`SELECT source_file_id, target_movie_id, target_media_file_id,
		source_relative_path, target_relative_path FROM file_imports WHERE id = ?`, importID).
		Scan(&sourceFileID, &targetMovieID, &targetMediaID, &sourcePath, &targetPath); err != nil {
		t.Fatal(err)
	}
	if sourceFileID.Valid || targetMovieID.Valid || targetMediaID.Valid ||
		sourcePath != "Film (2016)/Film (2016).mkv" || targetPath != "Film (2016)/Film (2016).mkv" {
		t.Fatalf("import history was not preserved: %v %v %v %q %q",
			sourceFileID, targetMovieID, targetMediaID, sourcePath, targetPath)
	}
	if _, err := db.Exec(`DELETE FROM operation_history WHERE id = ?`, operationID); err != nil {
		t.Fatal(err)
	}
	var preservedOperation sql.NullInt64
	if err := db.QueryRow(`SELECT operation_history_id FROM file_imports WHERE id = ?`, importID).
		Scan(&preservedOperation); err != nil || preservedOperation.Valid {
		t.Fatalf("import operation reference not cleared safely: %v, %v", preservedOperation, err)
	}
}

type physicalSnapshot struct {
	hash    string
	mode    fs.FileMode
	size    int64
	modTime time.Time
}

func snapshotFiles(t *testing.T, root string) map[string]physicalSnapshot {
	t.Helper()
	snapshot := make(map[string]physicalSnapshot)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		snapshot[filepath.ToSlash(relative)] = physicalSnapshot{
			hash: hex.EncodeToString(sum[:]), mode: info.Mode(), size: info.Size(), modTime: info.ModTime(),
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func TestFreshDatabaseRescanPreservesPhysicalLibraryFiles(t *testing.T) {
	root := t.TempDir()
	media := filepath.Join(root, "media")
	for relative, content := range map[string]string{
		"Arrival (2016)/Arrival (2016).mkv": "video-one",
		"Arrival (2016)/notes.txt":          "not a video",
		"Dune (2021)/Dune (2021).mp4":       "video-two",
		"Loose/clip.webm":                   "unmatched video",
	} {
		path := filepath.Join(media, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	before := snapshotFiles(t, media)
	if len(before) != 4 {
		t.Fatalf("unexpected fixture files: %d", len(before))
	}

	db, err := OpenDatabase(filepath.Join(root, "fresh-rescan.sqlite"), "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE app_settings SET media_path = ? WHERE id = 1`, media); err != nil {
		t.Fatal(err)
	}
	lib, err := library.New(context.Background(), db, false, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.WaitForScan(); err != nil {
		t.Fatalf("initial scan failed: %v", err)
	}
	if err := lib.WaitForScan(); err != nil {
		t.Fatalf("repeat scan failed: %v", err)
	}

	var mediaCount, movieCount int
	if err := db.QueryRow("SELECT count(*) FROM media_files").Scan(&mediaCount); err != nil || mediaCount != 3 {
		t.Fatalf("media files after rescan: %d, %v", mediaCount, err)
	}
	if err := db.QueryRow("SELECT count(*) FROM movies").Scan(&movieCount); err != nil || movieCount != 2 {
		t.Fatalf("movies after rescan: %d, %v", movieCount, err)
	}
	var added, changed, removed, discovered, errorCount int
	if err := db.QueryRow(`SELECT added_files, changed_files, removed_files, discovered_files, error_count
		FROM library_scans ORDER BY id DESC LIMIT 1`).Scan(&added, &changed, &removed, &discovered, &errorCount); err != nil {
		t.Fatal(err)
	}
	if added != 0 || changed != 0 || removed != 0 || discovered != 3 || errorCount != 0 {
		t.Fatalf("repeat scan should be idempotent: added=%d changed=%d removed=%d discovered=%d errors=%d",
			added, changed, removed, discovered, errorCount)
	}
	var scans int
	if err := db.QueryRow("SELECT count(*) FROM library_scans WHERE status = 'completed'").Scan(&scans); err != nil || scans != 2 {
		t.Fatalf("completed scans: %d, %v", scans, err)
	}
	for _, table := range []string{"downloaded_files", "torrent_tasks", "file_imports"} {
		var count int
		if err := db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("library scan unexpectedly wrote %s: %d, %v", table, count, err)
		}
	}
	after := snapshotFiles(t, media)
	paths := make([]string, 0, len(before))
	for path := range before {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		if after[path] != before[path] {
			t.Fatalf("physical file changed after scan: %s before=%+v after=%+v", path, before[path], after[path])
		}
	}
	if len(after) != len(before) {
		t.Fatalf("scan changed file set: before=%d after=%d", len(before), len(after))
	}
	for _, path := range []string{"Arrival (2016)/Arrival (2016).mkv", "Dune (2021)/Dune (2021).mp4"} {
		var relative string
		if err := db.QueryRow(`SELECT mf.relative_path FROM media_files mf
			JOIN movies m ON m.id = mf.movie_id WHERE mf.relative_path = ?`, path).Scan(&relative); err != nil {
			t.Fatalf("canonical movie not linked after rescan: %s: %v", path, err)
		}
	}
	if _, err := db.Exec("UPDATE app_settings SET media_path = ? WHERE id = 1", strings.TrimSpace(media+"-missing")); err != nil {
		t.Fatal(err)
	}
	if err := lib.WaitForScan(); err == nil {
		t.Fatal("scan of missing media root succeeded")
	}
	if err := db.QueryRow("SELECT count(*) FROM media_files").Scan(&mediaCount); err != nil || mediaCount != 3 {
		t.Fatalf("unavailable root lost media records: %d, %v", mediaCount, err)
	}
}
