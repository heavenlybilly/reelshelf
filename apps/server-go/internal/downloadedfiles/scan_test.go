package downloadedfiles

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"reelshelf/server/internal/storage"
)

func TestManualFilesNestedDirectoriesAndPhysicalPreservation(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	for relative, content := range map[string]string{
		"Manual/movie.mkv":          "video-one",
		"Manual/notes.txt":          "notes",
		"Nested/One/second.mp4":     "video-two",
		"Nested/One/Deep/clip.webm": "video-three",
		"Root.avi":                  "video-four",
	} {
		env.writeFile(t, relative, content)
	}
	before := snapshotPhysical(t, env.root)
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("manual scan failed: %v", err)
	}
	if fileCount(t, env.db) != 5 {
		t.Fatalf("expected 5 indexed files, got %d", fileCount(t, env.db))
	}
	state, err := env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Files) != 5 || !state.DownloadsConfigured || state.Scan == nil || state.Scan.Status != "completed" {
		t.Fatalf("unexpected state: %+v", state)
	}
	byPath := make(map[string]FileView)
	for _, file := range state.Files {
		byPath[file.RelativePath] = file
		if file.Availability != "present" {
			t.Fatalf("manual file availability: %+v", file)
		}
		if file.Completeness != "unverified" {
			t.Fatalf("manual file must not be considered complete by size/extension: %+v", file)
		}
		if file.Usage != "free" || !file.OperationsAvailable || len(file.BlockingReasons) != 0 {
			t.Fatalf("manual file should be free: %+v", file)
		}
		if len(file.LinkedTorrents) != 0 || file.Comment != nil {
			t.Fatalf("manual file has unexpected links/comment: %+v", file)
		}
	}
	if byPath["Manual/movie.mkv"].FileType != "video" || byPath["Manual/notes.txt"].FileType != "other" {
		t.Fatalf("file types not distinguished: %+v %+v", byPath["Manual/movie.mkv"], byPath["Manual/notes.txt"])
	}
	if byPath["Manual/notes.txt"].Name != "notes.txt" || byPath["Manual/notes.txt"].Extension != ".txt" {
		t.Fatalf("name/extension mismatch: %+v", byPath["Manual/notes.txt"])
	}
	after := snapshotPhysical(t, env.root)
	if len(after) != len(before) {
		t.Fatalf("physical file set changed: %d -> %d", len(before), len(after))
	}
	for path, beforeFile := range before {
		if after[path] != beforeFile {
			t.Fatalf("physical file modified: %s", path)
		}
	}
	// Детальный маршрут возвращает тот же файл, неизвестный ID — ошибку 404.
	detail, err := env.svc.File(context.Background(), byPath["Manual/movie.mkv"].ID)
	if err != nil || detail.RelativePath != "Manual/movie.mkv" {
		t.Fatalf("file detail: %+v, %v", detail, err)
	}
	if _, err := env.svc.File(context.Background(), 999999); err == nil {
		t.Fatal("unknown downloaded file ID did not return error")
	} else {
		var apiErr *Error
		if !errors.As(err, &apiErr) || apiErr.Status != 404 {
			t.Fatalf("unexpected error: %v", err)
		}
	}
}

func TestServiceDirectoriesMarkersSymlinksSpecialFilesAndIncompleteExcluded(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "Film/movie.mkv", "video")
	env.writeFile(t, "Film/.reelshelf-download", strings.Repeat("a", 40))
	env.writeFile(t, ".reelshelf-trash/1-1/old.mkv", "old")
	env.writeFile(t, ".reelshelf-torrents/hash/staged.mkv", "stage")
	env.writeFile(t, ".reelshelf-imports/tmp/file.mkv", "tmp")
	env.writeFile(t, "incomplete/partial.mkv", "partial")
	env.writeFile(t, "IncompleteNested/keep.mkv", "keep")
	if err := os.MkdirAll(filepath.Join(env.root, "ConfiguredIncomplete", "nested"), 0755); err != nil {
		t.Fatal(err)
	}
	env.writeFile(t, "ConfiguredIncomplete/nested/partial.part", "partial")
	env.writeFile(t, "ConfiguredIncomplete/nested/other.mkv", "other")
	if err := os.Symlink(filepath.Join(env.root, "Film", "movie.mkv"), filepath.Join(env.root, "Film", "link.mkv")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(env.root, "Film"), filepath.Join(env.root, "linked-dir")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(env.root, "film.pipe"), 0644); err != nil {
		t.Logf("FIFO unavailable: %v", err)
	}
	snapshot := healthySnapshot()
	snapshot.IncompleteDirEnabled = true
	snapshot.IncompleteDir = filepath.Join(env.root, "ConfiguredIncomplete")
	env.source.set(snapshot, nil)
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	state, err := env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, file := range state.Files {
		paths = append(paths, file.RelativePath)
	}
	sort.Strings(paths)
	want := []string{"Film/movie.mkv", "IncompleteNested/keep.mkv"}
	if strings.Join(paths, ",") != strings.Join(want, ",") {
		t.Fatalf("unexpected indexed paths: %v", paths)
	}
}

func TestStorageUnavailableMissingAndSubstitutedVolumePreserveIndex(t *testing.T) {
	var mu sync.Mutex
	mountRoot := ""
	mounted := true
	mismatch := false
	provider := func() ([]storage.MountEntry, error) {
		mu.Lock()
		defer mu.Unlock()
		if !mounted {
			return []storage.MountEntry{{Target: "/"}}, nil
		}
		entry := storage.MountEntry{ID: 10, Target: mountRoot, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"}
		if mismatch {
			entry.Device, entry.Source = "8:2", "/dev/sdb1"
		}
		return []storage.MountEntry{entry}, nil
	}
	var guard *storage.Guard
	env := newTestEnv(t, &fakeSource{}, func(root string, _ *sql.DB) *storage.Guard {
		mountRoot = root
		guard = storage.NewWithMountInfo(root, root, provider)
		return guard
	})
	_ = guard
	env.writeFile(t, "Film/movie.mkv", "video")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("initial scan with guard failed: %v", err)
	}
	var id int64
	var availability string
	if err := env.db.QueryRow("SELECT id, availability_state FROM downloaded_files").Scan(&id, &availability); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	mounted = false
	mu.Unlock()
	if err := env.svc.WaitForScan("manual"); err == nil {
		t.Fatal("scan succeeded while mandatory mount disappeared")
	}
	_, status, _, _, _, _, errorCount, message := latestScan(t, env.db)
	if status != "failed" || errorCount != 1 || !message.Valid || !strings.Contains(message.String, "сохранены") {
		t.Fatalf("storage failure scan row: status=%q errors=%d message=%v", status, errorCount, message)
	}
	if err := env.db.QueryRow("SELECT id, availability_state FROM downloaded_files").Scan(&id, &availability); err != nil {
		t.Fatal(err)
	}
	if availability != "storage_unavailable" || fileCount(t, env.db) != 1 {
		t.Fatalf("record lost or wrong state on unavailable storage: availability=%q count=%d",
			availability, fileCount(t, env.db))
	}
	state, err := env.svc.State(context.Background())
	if err != nil {
		t.Fatalf("read API failed while storage unavailable: %v", err)
	}
	if len(state.Files) != 1 || state.Files[0].Availability != "storage_unavailable" ||
		state.Files[0].Usage != "unknown" || state.Files[0].OperationsAvailable ||
		!containsReason(state.Files[0].BlockingReasons, "storage_unavailable") {
		t.Fatalf("unavailable storage view: %+v", state.Files)
	}

	// Подмена HDD определяется сохранённой идентичностью тома.
	mu.Lock()
	mounted = true
	mismatch = true
	mu.Unlock()
	if err := env.svc.WaitForScan("manual"); err == nil {
		t.Fatal("scan succeeded on substituted volume")
	}
	var errorCode string
	if err := env.db.QueryRow(`SELECT code FROM download_scan_errors
		WHERE scan_id = (SELECT max(id) FROM download_scans) ORDER BY id DESC LIMIT 1`).Scan(&errorCode); err != nil {
		t.Fatal(err)
	}
	if errorCode != "DOWNLOADS_STORAGE_MISMATCH" {
		t.Fatalf("substituted volume error code: %q", errorCode)
	}
	if err := env.db.QueryRow("SELECT availability_state FROM downloaded_files WHERE id = ?", id).
		Scan(&availability); err != nil || availability != "storage_unavailable" {
		t.Fatalf("availability after substitution: %q, %v", availability, err)
	}

	mu.Lock()
	mismatch = false
	mu.Unlock()
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan did not recover after mount restoration: %v", err)
	}
	if err := env.db.QueryRow("SELECT availability_state FROM downloaded_files WHERE id = ?", id).
		Scan(&availability); err != nil || availability != "present" {
		t.Fatalf("availability after recovery: %q, %v", availability, err)
	}
}

func TestNestedForeignMountRejectedWithoutWalk(t *testing.T) {
	var mu sync.Mutex
	mountRoot := ""
	nested := false
	provider := func() ([]storage.MountEntry, error) {
		mu.Lock()
		defer mu.Unlock()
		entries := []storage.MountEntry{{ID: 10, Target: mountRoot, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"}}
		if nested {
			entries = append(entries, storage.MountEntry{
				ID: 11, Target: filepath.Join(mountRoot, "downloads", "Inner"), Device: "8:9",
				Root: "/", FSType: "ext4", Source: "/dev/sdz9",
			})
		}
		return entries, nil
	}
	env := newTestEnv(t, &fakeSource{}, func(root string, _ *sql.DB) *storage.Guard {
		mountRoot = root
		return storage.NewWithMountInfo(root, root, provider)
	})
	env.writeFile(t, "Outer/ok.mkv", "video")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("initial scan failed: %v", err)
	}
	env.writeFile(t, "Inner/foreign.mkv", "foreign")
	mu.Lock()
	nested = true
	mu.Unlock()
	if err := env.svc.WaitForScan("manual"); err == nil {
		t.Fatal("nested foreign mount was traversed")
	}
	var count int
	if err := env.db.QueryRow("SELECT count(*) FROM downloaded_files WHERE relative_path = 'Inner/foreign.mkv'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("file under nested mount was indexed: %d, %v", count, err)
	}
	if err := env.db.QueryRow("SELECT count(*) FROM downloaded_files WHERE relative_path = 'Outer/ok.mkv'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("existing record lost after nested mount rejection: %d, %v", count, err)
	}
}

func TestSubdirectoryAccessErrorIsPartialWalk(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission checks are bypassed by root")
	}
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "Good/ok.mkv", "good")
	env.writeFile(t, "Denied/secret.mkv", "secret")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("initial scan failed: %v", err)
	}
	denied := filepath.Join(env.root, "Denied")
	if err := os.Chmod(denied, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(denied, 0755) })
	if err := env.svc.WaitForScan("manual"); err == nil {
		t.Fatal("partial scan returned nil error")
	}
	_, status, _, _, _, missing, errorCount, _ := latestScan(t, env.db)
	if status != "completed_with_errors" || missing != 0 || errorCount != 1 {
		t.Fatalf("partial scan counters: status=%q missing=%d errors=%d", status, missing, errorCount)
	}
	var availability, relative, code string
	if err := env.db.QueryRow(`SELECT d.relative_path, d.availability_state, e.code
		FROM downloaded_files d
		JOIN download_scan_errors e ON e.scan_id = (SELECT max(id) FROM download_scans)
		WHERE d.relative_path = 'Denied/secret.mkv'`).
		Scan(&relative, &availability, &code); err != nil {
		t.Fatalf("denied record or scan error missing: %v", err)
	}
	if relative != "Denied/secret.mkv" || availability != "present" || code != "EACCES" {
		t.Fatalf("partial walk state: %q %q %q", relative, availability, code)
	}
	state, err := env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.Scan == nil || state.Scan.Status != "completed_with_errors" || len(state.Scan.Errors) != 1 ||
		state.Scan.Errors[0].RelativePath != "Denied" || state.Scan.Errors[0].Code != "EACCES" {
		t.Fatalf("scan errors not exposed: %+v", state.Scan)
	}
	if strings.Contains(state.Scan.Errors[0].Message, env.root) ||
		strings.Contains(state.Scan.Errors[0].Message, filepath.Join(env.root, "Denied")) ||
		strings.Contains(state.Scan.Errors[0].Message, "/") {
		t.Fatalf("scan error message exposes server path: %q", state.Scan.Errors[0].Message)
	}
	var storedMessage string
	if err := env.db.QueryRow(`SELECT message FROM download_scan_errors
		WHERE scan_id = (SELECT max(id) FROM download_scans) LIMIT 1`).Scan(&storedMessage); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(storedMessage, env.root) || strings.Contains(storedMessage, "/") {
		t.Fatalf("stored scan error message exposes server path: %q", storedMessage)
	}
	if err := os.Chmod(denied, 0755); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan did not recover after permission fix: %v", err)
	}
	if _, status, _, _, _, _, errorCount, _ := latestScan(t, env.db); status != "completed" || errorCount != 0 {
		t.Fatalf("recovered scan status: %q errors=%d", status, errorCount)
	}
}

func TestDirectorySwappedForSymlinkBetweenEntryAndRecursionIsNotTraversed(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	env.writeFile(t, "Keep/keep.mkv", "keep")
	victim := filepath.Join(env.root, "Victim")
	env.writeFile(t, "Victim/inside.mkv", "inside")
	outside := filepath.Join(filepath.Dir(env.root), "outside-secret")
	if err := os.MkdirAll(outside, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.mkv"), []byte("secret"), 0644); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(filepath.Dir(env.root), "victim-moved")
	swapped := false
	var hookErr error
	env.svc.beforeOpenDirectory = func(relative string) {
		if relative != "Victim" || swapped {
			return
		}
		swapped = true
		if err := os.Rename(victim, moved); err != nil {
			hookErr = err
			return
		}
		hookErr = os.Symlink(outside, victim)
	}
	if err := env.svc.WaitForScan("manual"); err == nil {
		t.Fatal("scan with swapped directory reported success")
	}
	if hookErr != nil {
		t.Fatalf("test hook failed: %v", hookErr)
	}
	var count int
	if err := env.db.QueryRow(`SELECT count(*) FROM downloaded_files
		WHERE relative_path LIKE 'Victim/%' OR relative_path LIKE '%secret.mkv%'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("symlink-swapped directory leaked external files into index: %d", count)
	}
	if fileCount(t, env.db) != 1 {
		t.Fatalf("expected only unaffected file in index, got %d", fileCount(t, env.db))
	}
	_, status, _, _, _, _, errorCount, _ := latestScan(t, env.db)
	if status != "completed_with_errors" || errorCount == 0 {
		t.Fatalf("swapped directory should be reported as scan error: status=%q errors=%d", status, errorCount)
	}
	state, err := env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.Scan == nil || len(state.Scan.Errors) == 0 || state.Scan.Errors[0].RelativePath != "Victim" {
		t.Fatalf("scan errors do not identify swapped directory: %+v", state.Scan)
	}
}

func TestDirectoryReplacedWithDifferentDirectoryBetweenEntryAndOpenIsRejected(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	victim := filepath.Join(env.root, "Victim")
	env.writeFile(t, "Victim/inside.mkv", "inside")
	moved := filepath.Join(filepath.Dir(env.root), "victim-original")
	swapped := false
	var hookErr error
	env.svc.beforeOpenDirectory = func(relative string) {
		if relative != "Victim" || swapped {
			return
		}
		swapped = true
		if err := os.Rename(victim, moved); err != nil {
			hookErr = err
			return
		}
		if err := os.Mkdir(victim, 0755); err != nil {
			hookErr = err
			return
		}
		hookErr = os.WriteFile(filepath.Join(victim, "foreign.mkv"), []byte("foreign"), 0644)
	}
	if err := env.svc.WaitForScan("manual"); err == nil {
		t.Fatal("scan with replaced directory reported success")
	}
	if hookErr != nil {
		t.Fatalf("test hook failed: %v", hookErr)
	}
	if fileCount(t, env.db) != 0 {
		t.Fatalf("replaced directory content was indexed: %d", fileCount(t, env.db))
	}
	var code string
	if err := env.db.QueryRow(`SELECT code FROM download_scan_errors
		WHERE scan_id = (SELECT max(id) FROM download_scans) ORDER BY id LIMIT 1`).Scan(&code); err != nil {
		t.Fatal(err)
	}
	if code != "DIRECTORY_CHANGED" {
		t.Fatalf("replaced directory error code: %q", code)
	}
}

func TestFileSwappedForSymlinkBeforeApplyingWalkResultsIsRejected(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	path := env.writeFile(t, "Film/movie.mkv", "video")
	outside := filepath.Join(filepath.Dir(env.root), "outside-file-secret.mkv")
	if err := os.WriteFile(outside, []byte("secret"), 0644); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(filepath.Dir(env.root), "movie-original.mkv")
	swapped := false
	var hookErr error
	env.svc.beforeVerify = func(relative string) {
		if relative != "Film/movie.mkv" || swapped {
			return
		}
		swapped = true
		if err := os.Rename(path, moved); err != nil {
			hookErr = err
			return
		}
		hookErr = os.Symlink(outside, path)
	}
	if err := env.svc.WaitForScan("manual"); err == nil {
		t.Fatal("scan with file swapped for symlink reported success")
	}
	if hookErr != nil {
		t.Fatalf("test hook failed: %v", hookErr)
	}
	if fileCount(t, env.db) != 0 {
		t.Fatalf("symlink-swapped file was indexed: %d", fileCount(t, env.db))
	}
	var code string
	if err := env.db.QueryRow(`SELECT code FROM download_scan_errors
		WHERE scan_id = (SELECT max(id) FROM download_scans) ORDER BY id LIMIT 1`).Scan(&code); err != nil {
		t.Fatal(err)
	}
	if code != "FILE_CHANGED_DURING_SCAN" {
		t.Fatalf("swapped file error code: %q", code)
	}
}

func TestRootContentChangeDuringScanIsNotStorageUnavailable(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	env.writeFile(t, "Sub/file.mkv", "video")
	created := false
	var hookErr error
	env.svc.beforeOpenDirectory = func(relative string) {
		if relative != "Sub" || created {
			return
		}
		created = true
		hookErr = os.WriteFile(filepath.Join(env.root, "NewTop.mkv"), []byte("top"), 0644)
	}
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan failed when root content changed: %v", err)
	}
	if hookErr != nil {
		t.Fatalf("test hook failed: %v", hookErr)
	}
	var unavailable int
	if err := env.db.QueryRow(`SELECT count(*) FROM downloaded_files
		WHERE availability_state = 'storage_unavailable'`).Scan(&unavailable); err != nil {
		t.Fatal(err)
	}
	if unavailable != 0 {
		t.Fatalf("root content change marked files storage_unavailable: %d", unavailable)
	}
	if fileCount(t, env.db) != 1 {
		t.Fatalf("expected original file indexed: %d", fileCount(t, env.db))
	}
	_, status, _, _, _, _, errorCount, _ := latestScan(t, env.db)
	if status != "completed" || errorCount != 0 {
		t.Fatalf("root content change changed scan status: %q errors=%d", status, errorCount)
	}
}

func TestDirectorySwappedForFIFODoesNotBlockTargetWalk(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	env.writeFile(t, "Keep/keep.mkv", "keep")
	victim := filepath.Join(env.root, "Victim")
	env.writeFile(t, "Victim/inside.mkv", "inside")
	moved := filepath.Join(filepath.Dir(env.root), "victim-fifo-target")
	swapped := false
	var hookErr error
	env.svc.beforeOpenDirectory = func(relative string) {
		if relative != "Victim" || swapped {
			return
		}
		swapped = true
		if err := os.Rename(victim, moved); err != nil {
			hookErr = err
			return
		}
		hookErr = syscall.Mkfifo(victim, 0600)
	}
	done := make(chan error, 1)
	go func() {
		done <- env.svc.WaitForScan("manual")
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("scan with FIFO-substituted directory reported success")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("scan blocked on FIFO-substituted directory")
	}
	if hookErr != nil {
		t.Fatalf("test hook failed: %v", hookErr)
	}
	if fileCount(t, env.db) != 1 {
		t.Fatalf("expected only unaffected file in index, got %d", fileCount(t, env.db))
	}
	var substituted int
	if err := env.db.QueryRow(`SELECT count(*) FROM downloaded_files
		WHERE relative_path LIKE 'Victim/%'`).Scan(&substituted); err != nil {
		t.Fatal(err)
	}
	if substituted != 0 {
		t.Fatalf("FIFO-substituted directory content was indexed: %d", substituted)
	}
	_, status, _, _, _, _, errorCount, _ := latestScan(t, env.db)
	if status != "completed_with_errors" || errorCount == 0 {
		t.Fatalf("FIFO substitution not reported as scan error: status=%q errors=%d", status, errorCount)
	}
}
