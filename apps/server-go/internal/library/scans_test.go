package library

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"reelshelf/server/internal/reconciliation"
	"reelshelf/server/internal/storage"
)

func openLibraryTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := reconciliation.OpenWithMode(filepath.Join(t.TempDir(), "library.sqlite"), "rwc")
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	for _, file := range files {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, statement := range strings.Split(string(source), "--> statement-breakpoint") {
			if strings.TrimSpace(statement) == "" {
				continue
			}
			if _, err := db.Exec(statement); err != nil {
				t.Fatalf("%s: %v", filepath.Base(file), err)
			}
		}
	}
	if _, err := db.Exec(`INSERT INTO app_settings
		(id, schema_version, revision, scan_interval_seconds) VALUES (1, 1, 1, 300)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestWaitForScanReturnsFailureAndPartialResult(t *testing.T) {
	db := openLibraryTestDB(t)
	media, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE app_settings SET media_path = ? WHERE id = 1`, media); err != nil {
		t.Fatal(err)
	}
	film := filepath.Join(media, "Film (2016)", "Film (2016).mkv")
	if err := os.MkdirAll(filepath.Dir(film), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(film, []byte("video"), 0644); err != nil {
		t.Fatal(err)
	}
	lib, err := New(context.Background(), db, false, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.WaitForScan(); err != nil {
		t.Fatalf("successful scan returned error: %v", err)
	}
	countFiles := func() int {
		t.Helper()
		var count int
		if err := db.QueryRow("SELECT count(*) FROM media_files WHERE trashed_at IS NULL").Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	if countFiles() != 1 {
		t.Fatal("successful scan did not index the file")
	}

	offline := media + "-offline"
	if err := os.Rename(media, offline); err != nil {
		t.Fatal(err)
	}
	if err := lib.WaitForScan(); err == nil {
		t.Fatal("WaitForScan returned nil for an unavailable media root")
	}
	if countFiles() != 1 {
		t.Fatal("failed scan removed existing records")
	}

	notDirectory := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(notDirectory, []byte("file"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE app_settings SET media_path = ? WHERE id = 1`, notDirectory); err != nil {
		t.Fatal(err)
	}
	if err := lib.WaitForScan(); err == nil {
		t.Fatal("WaitForScan returned nil for a partial scan")
	}
	if countFiles() != 1 {
		t.Fatal("partial scan removed existing records")
	}
	var scanStatus, operationStatus string
	if err := db.QueryRow(`SELECT status FROM library_scans ORDER BY id DESC LIMIT 1`).Scan(&scanStatus); err != nil || scanStatus != "completed_with_errors" {
		t.Fatalf("partial scan status: %q, %v", scanStatus, err)
	}
	if err := db.QueryRow(`SELECT status FROM operation_history WHERE type = 'scan' ORDER BY id DESC LIMIT 1`).Scan(&operationStatus); err != nil || operationStatus != "partial" {
		t.Fatalf("partial scan operation status: %q, %v", operationStatus, err)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	stopped, err := New(cancelled, db, false, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if err := stopped.WaitForScan(); err == nil {
		t.Fatal("WaitForScan returned nil for a cancelled context")
	}
}

func TestScanDetectsStorageLossDuringWalkAndRecovers(t *testing.T) {
	db := openLibraryTestDB(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(root, "media")
	if err := os.Mkdir(media, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE app_settings SET media_path = ? WHERE id = 1`, media); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(media, "First (2000)", "First (2000).mkv")
	if err := os.MkdirAll(filepath.Dir(first), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(first, []byte("one"), 0644); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	calls, failAt := 0, 0
	provider := func() ([]storage.MountEntry, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if failAt > 0 && calls >= failAt {
			return []storage.MountEntry{{Target: "/"}}, nil
		}
		return []storage.MountEntry{{Target: root}}, nil
	}
	guard := storage.NewWithMountInfo(root, root, provider)
	lib, err := New(context.Background(), db, false, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	lib.SetStorage(guard)
	if err := lib.WaitForScan(); err != nil {
		t.Fatalf("initial scan: %v", err)
	}
	second := filepath.Join(media, "Second (2001)", "Second (2001).mkv")
	if err := os.MkdirAll(filepath.Dir(second), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("two"), 0644); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	calls, failAt = 0, 3
	mu.Unlock()
	if err := lib.WaitForScan(); err == nil {
		t.Fatal("scan succeeded while mandatory mount disappeared during walk")
	}
	var count int
	var scanStatus, errorCode string
	if err := db.QueryRow("SELECT count(*) FROM media_files WHERE trashed_at IS NULL").Scan(&count); err != nil || count != 1 {
		t.Fatalf("existing index changed on storage loss: %d, %v", count, err)
	}
	if err := db.QueryRow("SELECT status FROM library_scans ORDER BY id DESC LIMIT 1").Scan(&scanStatus); err != nil || scanStatus != "failed" {
		t.Fatalf("scan status: %q, %v", scanStatus, err)
	}
	if err := db.QueryRow(`SELECT code FROM library_scan_errors WHERE scan_id =
		(SELECT max(id) FROM library_scans) ORDER BY id DESC LIMIT 1`).Scan(&errorCode); err != nil || errorCode != "MEDIA_STORAGE_UNAVAILABLE" {
		t.Fatalf("scan error code: %q, %v", errorCode, err)
	}
	mu.Lock()
	failAt = 0
	calls = 0
	mu.Unlock()
	if err := lib.WaitForScan(); err != nil {
		t.Fatalf("scan did not recover after mount restoration: %v", err)
	}
	if err := db.QueryRow("SELECT count(*) FROM media_files WHERE trashed_at IS NULL").Scan(&count); err != nil || count != 2 {
		t.Fatalf("index after storage recovery: %d, %v", count, err)
	}
}

func TestScanBlocksNestedForeignMountAndPreservesIndex(t *testing.T) {
	db := openLibraryTestDB(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(root, "media")
	nested := filepath.Join(media, "Nested (2001)")
	for path, content := range map[string]string{
		filepath.Join(media, "Existing (2000)", "Existing (2000).mkv"): "one",
		filepath.Join(nested, "Nested (2001).mkv"):                     "two",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`UPDATE app_settings SET media_path = ? WHERE id = 1`, media); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	entries := []storage.MountEntry{{ID: 10, Target: root, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"}}
	provider := func() ([]storage.MountEntry, error) {
		mu.Lock()
		defer mu.Unlock()
		return append([]storage.MountEntry(nil), entries...), nil
	}
	guard := storage.NewWithIdentity(root, "", "", "", provider)
	lib, err := New(context.Background(), db, false, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	lib.SetStorage(guard)
	if err := lib.WaitForScan(); err != nil {
		t.Fatalf("initial scan: %v", err)
	}
	countFiles := func() int {
		var count int
		if err := db.QueryRow("SELECT count(*) FROM media_files WHERE trashed_at IS NULL").Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	if countFiles() != 2 {
		t.Fatal("initial scan did not index files")
	}
	mu.Lock()
	entries = append(entries, storage.MountEntry{ID: 11, Target: nested, Device: "8:17", Root: "/", FSType: "ext4", Source: "/dev/sdb1"})
	mu.Unlock()
	err = lib.WaitForScan()
	var public *apiError
	if !errors.As(err, &public) || public.Code != "MEDIA_STORAGE_MISMATCH" {
		t.Fatalf("nested mount scan error: %v", err)
	}
	if countFiles() != 2 {
		t.Fatalf("scan changed existing index on nested mount: %d", countFiles())
	}
	mu.Lock()
	entries = entries[:1]
	mu.Unlock()
	if err := lib.WaitForScan(); err != nil {
		t.Fatalf("scan did not recover after nested mount removal: %v", err)
	}
	if countFiles() != 2 {
		t.Fatalf("index after recovery: %d", countFiles())
	}
}
