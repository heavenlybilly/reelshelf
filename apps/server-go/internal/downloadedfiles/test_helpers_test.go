package downloadedfiles

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/fileguard"
	"reelshelf/server/internal/reconciliation"
	"reelshelf/server/internal/storage"
)

type fakeSource struct {
	mu       sync.Mutex
	snapshot downloads.SafetySnapshot
	err      error
	calls    int
}

func healthySnapshot(torrents ...downloads.SafetyTorrent) downloads.SafetySnapshot {
	return downloads.SafetySnapshot{
		Torrents: torrents, IncompleteDirKnown: true, IncompleteDirEnabled: false,
	}
}

func (f *fakeSource) set(snapshot downloads.SafetySnapshot, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snapshot = snapshot
	f.err = err
}

func (f *fakeSource) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeSource) ReadSafetySnapshot(context.Context) (downloads.SafetySnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return downloads.SafetySnapshot{}, f.err
	}
	return f.snapshot, nil
}

func (f *fakeSource) ReadSafetyTorrents(ctx context.Context) ([]downloads.SafetyTorrent, error) {
	snapshot, err := f.ReadSafetySnapshot(ctx)
	if err != nil {
		return nil, err
	}
	return snapshot.Torrents, nil
}

func testHash(value int) string {
	return fmt.Sprintf("%040x", value)
}

var testStates = []string{"stopped", "checkingQueued", "checking", "downloadQueued",
	"downloading", "seedQueued", "uploading"}

func testTorrent(hash, name, downloadDir string, status int, files ...downloads.SafetyTorrentFile) downloads.SafetyTorrent {
	var total, downloaded int64
	for index := range files {
		if !files[index].WantedKnown {
			files[index].Wanted = true
			files[index].WantedKnown = true
		}
		if files[index].Size > 0 {
			files[index].Progress = float64(files[index].Downloaded) / float64(files[index].Size)
		}
		total += files[index].Size
		downloaded += files[index].Downloaded
	}
	state := ""
	if status >= 0 && status < len(testStates) {
		state = testStates[status]
	}
	return downloads.SafetyTorrent{
		Hash: hash, Name: name, DownloadDir: downloadDir, Status: status, State: state,
		Files: files, TotalSize: total, LeftUntilDoneBytes: max(0, total-downloaded),
	}
}

func testFile(index int, name string, size, downloaded int64) downloads.SafetyTorrentFile {
	return downloads.SafetyTorrentFile{
		Index: index, Name: name, Size: size, Downloaded: downloaded,
		Wanted: true, WantedKnown: true,
	}
}

type testEnv struct {
	svc    *Service
	db     *sql.DB
	root   string
	media  string
	cancel context.CancelFunc
	source *fakeSource
}

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := reconciliation.OpenWithMode(filepath.Join(t.TempDir(), "downloads.sqlite"), "rwc")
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
	return db
}

func newTestEnv(t *testing.T, source *fakeSource, configure func(root string, db *sql.DB) *storage.Guard) *testEnv {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	downloadsRoot := filepath.Join(root, "downloads")
	mediaRoot := filepath.Join(root, "media")
	for _, directory := range []string{downloadsRoot, mediaRoot} {
		if err := os.MkdirAll(directory, 0755); err != nil {
			t.Fatal(err)
		}
	}
	db := openTestDB(t)
	if _, err := db.Exec("UPDATE app_settings SET downloads_path = ?, media_path = ? WHERE id = 1",
		downloadsRoot, mediaRoot); err != nil {
		t.Fatal(err)
	}
	var guard *storage.Guard
	if configure != nil {
		guard = configure(root, db)
	}
	if source != nil {
		source.set(healthySnapshot(), nil)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var torrentSource fileguard.TorrentSource
	if source != nil {
		torrentSource = source
	}
	svc, err := New(ctx, db, torrentSource, guard, nil)
	if err != nil {
		t.Fatal(err)
	}
	env := &testEnv{svc: svc, db: db, root: downloadsRoot, media: mediaRoot, cancel: cancel, source: source}
	t.Cleanup(func() {
		cancel()
		svc.Drain()
		db.Close()
	})
	return env
}

func (e *testEnv) writeFile(t *testing.T, relative, content string) string {
	t.Helper()
	path := filepath.Join(e.root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func (e *testEnv) scan(t *testing.T, trigger string) {
	t.Helper()
	if err := e.svc.WaitForScan(trigger); err != nil {
		var apiErr *Error
		if !errors.As(err, &apiErr) {
			t.Logf("scan finished with partial/expected result: %v", err)
		}
	}
}

func latestScan(t *testing.T, db *sql.DB) (id int64, status string, discovered, added, changed, missing, errorCount int, message sql.NullString) {
	t.Helper()
	err := db.QueryRow(`SELECT id, status, discovered_files, added_files, changed_files,
		missing_files, error_count, error_message FROM download_scans ORDER BY id DESC LIMIT 1`).
		Scan(&id, &status, &discovered, &added, &changed, &missing, &errorCount, &message)
	if err != nil {
		t.Fatal(err)
	}
	return
}

func fileCount(t *testing.T, db *sql.DB) int {
	t.Helper()
	var count int
	if err := db.QueryRow("SELECT count(*) FROM downloaded_files").Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

type physicalFile struct {
	hash    string
	mode    fs.FileMode
	size    int64
	modTime time.Time
}

func snapshotPhysical(t *testing.T, root string) map[string]physicalFile {
	t.Helper()
	result := make(map[string]physicalFile)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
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
		result[filepath.ToSlash(relative)] = physicalFile{
			hash: hex.EncodeToString(sum[:]), mode: info.Mode(), size: info.Size(), modTime: info.ModTime(),
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func containsReason(reasons []string, want string) bool {
	for _, reason := range reasons {
		if reason == want {
			return true
		}
	}
	return false
}

func waitFor(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if condition() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("condition was not met before timeout")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
