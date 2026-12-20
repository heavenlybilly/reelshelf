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
	"syscall"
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

func TestTorrentCompletenessUsageAndMultipleTaskStates(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "Active/partial.mkv", "12345")
	env.writeFile(t, "Stopped/complete.mkv", "complete")
	env.writeFile(t, "Seeding/complete.mkv", "seeding!")
	env.writeFile(t, "Preallocated/full-size.mkv", "1234567890")
	env.writeFile(t, "Manual/partial.mkv.part", "part")
	hashActive := testHash(1)
	hashStopped := testHash(2)
	hashSeeding := testHash(3)
	hashSharedA := testHash(4)
	hashSharedB := testHash(5)
	snapshot := healthySnapshot(
		testTorrent(hashActive, "Active", env.root, 4,
			testFile(0, "Active/partial.mkv", 10, 5)),
		testTorrent(hashStopped, "Stopped", env.root, 0,
			testFile(0, "Stopped/complete.mkv", 8, 8)),
		testTorrent(hashSeeding, "Seeding", env.root, 6,
			testFile(0, "Seeding/complete.mkv", 8, 8)),
		testTorrent("ffffffffffffffffffffffffffffffffffffffff", "External", env.root, 4,
			testFile(0, "Preallocated/full-size.mkv", 10, 0)),
	)
	snapshot.Torrents = append(snapshot.Torrents,
		testTorrent(hashSharedA, "Shared A", env.root, 0, testFile(0, "Stopped/complete.mkv", 8, 8)),
		testTorrent(hashSharedB, "Shared B", env.root, 4, testFile(0, "Stopped/complete.mkv", 8, 4)),
	)
	env.source.set(snapshot, nil)
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	state, err := env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byPath := make(map[string]FileView)
	for _, file := range state.Files {
		byPath[file.RelativePath] = file
	}
	active := byPath["Active/partial.mkv"]
	if active.Usage != "torrent_linked" || active.Completeness != "known_partial" || active.OperationsAvailable {
		t.Fatalf("active partial torrent state: %+v", active)
	}
	if len(active.LinkedTorrents) != 1 || active.LinkedTorrents[0].InfoHash != hashActive ||
		active.LinkedTorrents[0].FileIndex == nil || *active.LinkedTorrents[0].FileIndex != 0 {
		t.Fatalf("active torrent link missing: %+v", active.LinkedTorrents)
	}
	if !containsReason(active.BlockingReasons, "torrent:"+hashActive) {
		t.Fatalf("missing torrent blocking reason: %v", active.BlockingReasons)
	}
	// Файл с несколькими задачами: любая неполная задача не позволяет подтвердить полноту.
	stopped := byPath["Stopped/complete.mkv"]
	if stopped.Completeness != "known_partial" || stopped.Usage != "torrent_linked" || stopped.OperationsAvailable {
		t.Fatalf("multiple task completeness should stay conservative: %+v", stopped)
	}
	if len(stopped.LinkedTorrents) != 3 {
		t.Fatalf("expected three links for stopped file, got %+v", stopped.LinkedTorrents)
	}
	seeding := byPath["Seeding/complete.mkv"]
	if seeding.Completeness != "confirmed_complete" || seeding.Usage != "torrent_linked" || seeding.OperationsAvailable {
		t.Fatalf("seeding complete file state: %+v", seeding)
	}
	preallocated := byPath["Preallocated/full-size.mkv"]
	if preallocated.Completeness != "known_partial" || preallocated.Usage != "torrent_linked" {
		t.Fatalf("full-size preallocated file must not be confirmed: %+v", preallocated)
	}
	manualPart := byPath["Manual/partial.mkv.part"]
	if manualPart.FileType != "other" || manualPart.Completeness != "known_partial" ||
		manualPart.OperationsAvailable || !containsReason(manualPart.BlockingReasons, "file_incomplete") {
		t.Fatalf("partial auxiliary file state: %+v", manualPart)
	}
}

func containsReason(reasons []string, want string) bool {
	for _, reason := range reasons {
		if reason == want {
			return true
		}
	}
	return false
}

func TestConfirmedCompletenessSurvivesTransientUnavailabilityAndRemovedTask(t *testing.T) {
	source := &fakeSource{}
	env := newTestEnv(t, source, nil)
	env.writeFile(t, "Film/complete.mkv", "complete")
	hash := testHash(10)
	source.set(healthySnapshot(testTorrent(hash, "Film", env.root, 0,
		testFile(0, "Film/complete.mkv", 8, 8))), nil)
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("initial scan failed: %v", err)
	}
	var id int64
	var completeness string
	if err := env.db.QueryRow("SELECT id, completeness_state FROM downloaded_files").
		Scan(&id, &completeness); err != nil {
		t.Fatal(err)
	}
	if completeness != "confirmed_complete" {
		t.Fatalf("initial completeness: %q", completeness)
	}

	// Transmission недоступен: сохранённое подтверждение и запись не теряются,
	// использование становится unknown и операции блокируются.
	source.set(downloads.SafetySnapshot{}, errors.New("transmission offline"))
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan with unavailable Transmission failed: %v", err)
	}
	state, err := env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Files) != 1 || state.Files[0].ID != id || state.Files[0].Completeness != "confirmed_complete" {
		t.Fatalf("stored confirmation lost: %+v", state.Files)
	}
	if state.Files[0].Usage != "unknown" || state.Files[0].OperationsAvailable ||
		!containsReason(state.Files[0].BlockingReasons, "transmission_snapshot_unavailable") {
		t.Fatalf("unavailable Transmission must block usage safely: %+v", state.Files[0])
	}

	// Задача исчезла из свежего снимка: ранее подтверждённый неизменённый файл
	// остаётся подтверждённым, а ссылка внешней задачи снимается.
	source.set(healthySnapshot(), nil)
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan after task disappearance failed: %v", err)
	}
	state, err = env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.Files[0].ID != id || state.Files[0].Completeness != "confirmed_complete" ||
		state.Files[0].Usage != "free" || !state.Files[0].OperationsAvailable ||
		len(state.Files[0].LinkedTorrents) != 0 {
		t.Fatalf("unexpected state after task disappearance: %+v", state.Files[0])
	}
}

func TestReplacementIncrementsVersionResetsConfirmationAndMissingPreservesID(t *testing.T) {
	source := &fakeSource{}
	env := newTestEnv(t, source, nil)
	path := env.writeFile(t, "Film/replace.mkv", "original")
	hash := testHash(11)
	source.set(healthySnapshot(testTorrent(hash, "Film", env.root, 0,
		testFile(0, "Film/replace.mkv", 8, 8))), nil)
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("initial scan failed: %v", err)
	}
	var id int64
	var version int
	var identity, completeness string
	if err := env.db.QueryRow(`SELECT id, version, file_identity, completeness_state
		FROM downloaded_files`).Scan(&id, &version, &identity, &completeness); err != nil {
		t.Fatal(err)
	}
	if completeness != "confirmed_complete" || version != 1 {
		t.Fatalf("initial state: completeness=%q version=%d", completeness, version)
	}

	// Замена файла по тому же пути: ID сохраняется, версия растёт, подтверждение
	// не переносится со старого файла, даже если снимок Transmission устарел.
	if err := os.WriteFile(path, []byte("different-size"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("replacement scan failed: %v", err)
	}
	var newIdentity string
	var newSize int64
	if err := env.db.QueryRow(`SELECT id, version, file_identity, size_bytes, completeness_state
		FROM downloaded_files`).Scan(&id, &version, &newIdentity, &newSize, &completeness); err != nil {
		t.Fatal(err)
	}
	if version != 2 || newIdentity == identity || newSize != int64(len("different-size")) ||
		completeness != "unverified" {
		t.Fatalf("replacement not detected: version=%d identity=%q size=%d completeness=%q",
			version, newIdentity, newSize, completeness)
	}
	scanID, status, _, added, changed, missing, errorCount, _ := latestScan(t, env.db)
	_ = scanID
	if status != "completed" || added != 0 || changed != 1 || missing != 0 || errorCount != 0 {
		t.Fatalf("replacement scan counters: status=%s added=%d changed=%d missing=%d errors=%d",
			status, added, changed, missing, errorCount)
	}

	// Исчезновение файла: запись сохраняется с availability=missing и тем же ID.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("missing scan failed: %v", err)
	}
	if _, _, _, _, _, missing, _, _ := latestScan(t, env.db); missing != 1 {
		t.Fatalf("missing_files counter: %d", missing)
	}
	var availability string
	if err := env.db.QueryRow("SELECT id, availability_state FROM downloaded_files").
		Scan(&id, &availability); err != nil {
		t.Fatal(err)
	}
	if availability != "missing" || id == 0 {
		t.Fatalf("missing state not preserved: id=%d availability=%q", id, availability)
	}
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("repeated missing scan failed: %v", err)
	}
	if _, _, _, _, _, missing, _, _ := latestScan(t, env.db); missing != 0 {
		t.Fatal("repeated scan counted already missing file again")
	}
	state, err := env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Files) != 1 || state.Files[0].Availability != "missing" ||
		state.Files[0].OperationsAvailable || !containsReason(state.Files[0].BlockingReasons, "file_missing") {
		t.Fatalf("missing API view: %+v", state.Files)
	}

	// Новый файл по прежнему пути получает тот же стабильный ID и новую версию.
	env.writeFile(t, "Film/replace.mkv", "new-file")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("return scan failed: %v", err)
	}
	var returnedID int64
	var returnedVersion int
	if err := env.db.QueryRow("SELECT id, version, availability_state FROM downloaded_files").
		Scan(&returnedID, &returnedVersion, &availability); err != nil {
		t.Fatal(err)
	}
	if returnedID != id || returnedVersion != 3 || availability != "present" {
		t.Fatalf("returned file identity: id=%d want=%d version=%d availability=%q",
			returnedID, id, returnedVersion, availability)
	}
}

func TestCommentsMetadataAndIdempotentRescan(t *testing.T) {
	source := &fakeSource{}
	env := newTestEnv(t, source, nil)
	env.writeFile(t, "Film/comment.mkv", "video")
	hash := testHash(12)
	result, err := env.db.Exec(`INSERT INTO torrent_tasks
		(info_hash, name, download_dir, comment, added_at, updated_at)
		VALUES (?, 'Film', ?, 'saved torrent comment', 1, 1)`, hash, env.root)
	if err != nil {
		t.Fatal(err)
	}
	taskID, _ := result.LastInsertId()
	source.set(healthySnapshot(testTorrent(hash, "Film", env.root, 0,
		testFile(0, "Film/comment.mkv", 5, 5))), nil)
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	var id int64
	var comment sql.NullString
	var taskLink sql.NullInt64
	if err := env.db.QueryRow("SELECT id, download_comment FROM downloaded_files").
		Scan(&id, &comment); err != nil {
		t.Fatal(err)
	}
	if !comment.Valid || comment.String != "saved torrent comment" {
		t.Fatalf("torrent comment not saved: %v", comment)
	}
	if err := env.db.QueryRow("SELECT task_id FROM torrent_file_links LIMIT 1").Scan(&taskLink); err != nil {
		t.Fatal(err)
	}
	if !taskLink.Valid || taskLink.Int64 != taskID {
		t.Fatalf("torrent link task_id: %v want %d", taskLink, taskID)
	}
	if _, err := env.db.Exec(`UPDATE downloaded_files SET download_comment = 'manual comment',
		movie_hint_title = 'Film', movie_hint_year = 2020, movie_hint_tmdb_id = 42,
		original_relative_path = 'Old/path.mkv' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec("UPDATE torrent_tasks SET comment = 'changed upstream comment' WHERE id = ?", taskID); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("repeat scan failed: %v", err)
	}
	scanID, status, discovered, added, changed, missing, errorCount, _ := latestScan(t, env.db)
	_ = scanID
	if status != "completed" || discovered != 1 || added != 0 || changed != 0 || missing != 0 || errorCount != 0 {
		t.Fatalf("repeat scan not idempotent: status=%s discovered=%d added=%d changed=%d missing=%d errors=%d",
			status, discovered, added, changed, missing, errorCount)
	}
	var newID int64
	var count int
	var hintTitle, original sql.NullString
	var hintYear, hintTMDB sql.NullInt64
	if err := env.db.QueryRow("SELECT count(*) FROM downloaded_files").Scan(&count); err != nil || count != 1 {
		t.Fatalf("duplicate records after repeat scan: %d, %v", count, err)
	}
	if err := env.db.QueryRow(`SELECT id, download_comment, movie_hint_title,
		movie_hint_year, movie_hint_tmdb_id, original_relative_path FROM downloaded_files`).
		Scan(&newID, &comment, &hintTitle, &hintYear, &hintTMDB, &original); err != nil {
		t.Fatal(err)
	}
	if newID != id || comment.String != "manual comment" || hintTitle.String != "Film" ||
		hintYear.Int64 != 2020 || hintTMDB.Int64 != 42 || original.String != "Old/path.mkv" {
		t.Fatalf("metadata overwritten by rescan: id=%d comment=%q hint=%q/%d/%d original=%q",
			newID, comment.String, hintTitle.String, hintYear.Int64, hintTMDB.Int64, original.String)
	}
	var links int
	if err := env.db.QueryRow("SELECT count(*) FROM torrent_file_links").Scan(&links); err != nil || links != 1 {
		t.Fatalf("duplicate torrent links after rescan: %d, %v", links, err)
	}
	detail, err := env.svc.File(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Comment == nil || *detail.Comment != "manual comment" || detail.MovieHint == nil ||
		detail.MovieHint.Title == nil || *detail.MovieHint.Title != "Film" ||
		detail.MovieHint.Year == nil || *detail.MovieHint.Year != 2020 ||
		detail.MovieHint.TMDBID == nil || *detail.MovieHint.TMDBID != 42 {
		t.Fatalf("API did not return preserved metadata: %+v", detail)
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

func TestSnapshotFetchedOncePerScanAndStateNotPerFile(t *testing.T) {
	source := &fakeSource{}
	env := newTestEnv(t, source, nil)
	for index := 0; index < 6; index++ {
		env.writeFile(t, fmt.Sprintf("Dir/file-%d.mkv", index), "video")
	}
	source.set(healthySnapshot(), nil)
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	if source.callCount() != 1 {
		t.Fatalf("scan made %d RPC snapshots instead of one", source.callCount())
	}
	before := source.callCount()
	state, err := env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Files) != 6 {
		t.Fatalf("files in state: %d", len(state.Files))
	}
	if source.callCount() != before+1 {
		t.Fatalf("state API made %d extra snapshot calls", source.callCount()-before)
	}
}

func TestConcurrentScanStartSerializesAndCancellationDiscardsPartialWalk(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "Film/movie.mkv", "video")
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	env.svc.afterWalk = func(context.Context) error {
		once.Do(func() { close(entered) })
		<-release
		return nil
	}
	firstID, err := env.svc.StartScan("manual")
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	secondID, err := env.svc.StartScan("manual")
	if err != nil {
		t.Fatal(err)
	}
	if secondID != firstID {
		t.Fatalf("concurrent scan started separately: first=%d second=%d", firstID, secondID)
	}
	var scans int
	if err := env.db.QueryRow("SELECT count(*) FROM download_scans").Scan(&scans); err != nil || scans != 1 {
		t.Fatalf("concurrent scan rows: %d, %v", scans, err)
	}
	close(release)
	env.svc.Drain()
	if fileCount(t, env.db) != 1 {
		t.Fatal("completed concurrent scan did not index file")
	}

	// Отмена контекста сервера во время обхода не применяет частичный снимок.
	cancelledSource := &fakeSource{}
	cancelRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cancelDownloads := filepath.Join(cancelRoot, "downloads")
	if err := os.MkdirAll(cancelDownloads, 0755); err != nil {
		t.Fatal(err)
	}
	db := openTestDB(t)
	if _, err := db.Exec("UPDATE app_settings SET downloads_path = ? WHERE id = 1", cancelDownloads); err != nil {
		t.Fatal(err)
	}
	newFile := filepath.Join(cancelDownloads, "Film", "new.mkv")
	if err := os.MkdirAll(filepath.Dir(newFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newFile, []byte("video"), 0644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	svc, err := New(ctx, db, cancelledSource, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	hookEntered := make(chan struct{})
	svc.afterWalk = func(ctx context.Context) error {
		close(hookEntered)
		<-ctx.Done()
		return ctx.Err()
	}
	scan, err := svc.start("manual")
	if err != nil {
		t.Fatal(err)
	}
	<-hookEntered
	cancel()
	select {
	case <-scan.done:
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled scan did not finish in time")
	}
	if !errors.Is(scan.err, context.Canceled) {
		t.Fatalf("cancellation error: %v", scan.err)
	}
	var status string
	var message sql.NullString
	if err := db.QueryRow("SELECT status, error_message FROM download_scans ORDER BY id DESC LIMIT 1").
		Scan(&status, &message); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || !message.Valid || !strings.Contains(message.String, "остановлено") {
		t.Fatalf("cancelled scan state: %q %v", status, message)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM downloaded_files").Scan(&count); err != nil || count != 0 {
		t.Fatalf("cancelled scan applied files: %d, %v", count, err)
	}
	var operationStatus string
	if err := db.QueryRow(`SELECT status FROM operation_history WHERE type = 'download_scan' ORDER BY id DESC LIMIT 1`).
		Scan(&operationStatus); err != nil || operationStatus != "error" {
		t.Fatalf("cancelled scan operation state: %q, %v", operationStatus, err)
	}
	svc.Drain()
}

func TestScheduledScanRunsAndCanBeDisabled(t *testing.T) {
	source := &fakeSource{}
	env := newTestEnv(t, source, nil)
	env.writeFile(t, "Film/movie.mkv", "video")
	source.set(healthySnapshot(), nil)
	go env.svc.Schedule(25 * time.Millisecond)
	waitFor(t, 2*time.Second, func() bool {
		var count int
		return env.db.QueryRow(`SELECT count(*) FROM download_scans WHERE trigger = 'scheduled'`).Scan(&count) == nil && count > 0
	})
	env.svc.UpdateSchedule(0)
	env.svc.Drain()
	var stable int
	if err := env.db.QueryRow("SELECT count(*) FROM download_scans").Scan(&stable); err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	var after int
	if err := env.db.QueryRow("SELECT count(*) FROM download_scans").Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != stable {
		t.Fatalf("disabled scheduler still started scans: %d -> %d", stable, after)
	}
	var trigger string
	if err := env.db.QueryRow("SELECT trigger FROM download_scans ORDER BY id LIMIT 1").Scan(&trigger); err != nil || trigger != "scheduled" {
		t.Fatalf("scheduled trigger not recorded: %q, %v", trigger, err)
	}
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

func TestPendingOperationsAndRecoveryUsageStates(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "Film/running.mkv", "video")
	env.writeFile(t, "Film/recovery.mkv", "video")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	if _, err := env.db.Exec(`INSERT INTO operation_history
		(type, title, status, phase, source_path, created_at) VALUES
		('import', 'Импорт', 'running', 'prepared', 'Film/running.mkv', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`INSERT INTO file_imports
		(source_relative_path, target_relative_path, state, phase, created_at, updated_at)
		VALUES ('Film/recovery.mkv', 'Film (2020)/Film (2020).mkv', 'recovery_required', 'ambiguous', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	state, err := env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byPath := make(map[string]FileView)
	for _, file := range state.Files {
		byPath[file.RelativePath] = file
	}
	running := byPath["Film/running.mkv"]
	if running.Usage != "operation_in_progress" || running.OperationsAvailable || len(running.BlockingReasons) == 0 {
		t.Fatalf("operation_in_progress usage not reflected: %+v", running)
	}
	recovery := byPath["Film/recovery.mkv"]
	if recovery.Usage != "recovery_required" || recovery.OperationsAvailable || len(recovery.BlockingReasons) == 0 {
		t.Fatalf("recovery_required usage not reflected: %+v", recovery)
	}
}

func TestManualFileWithoutConfiguredTransmissionIsBlockedUnknown(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	env.writeFile(t, "Manual/movie.mkv", "video")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan without Transmission failed: %v", err)
	}
	state, err := env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Files) != 1 {
		t.Fatalf("expected one manual file: %+v", state.Files)
	}
	file := state.Files[0]
	if file.Availability != "present" || file.Completeness != "unverified" {
		t.Fatalf("manual file states changed: %+v", file)
	}
	if file.Usage != "unknown" || file.OperationsAvailable ||
		!containsReason(file.BlockingReasons, "transmission_not_configured") {
		t.Fatalf("file without Transmission source must stay blocked unknown: %+v", file)
	}
}

func TestExternalRenamePreservesStableIDWhenIdentityIsUnambiguous(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	oldPath := env.writeFile(t, "Old/name.mkv", "video")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("initial scan failed: %v", err)
	}
	var id int64
	var version int
	if err := env.db.QueryRow("SELECT id, version FROM downloaded_files").
		Scan(&id, &version); err != nil {
		t.Fatal(err)
	}
	newDir := filepath.Join(env.root, "New")
	if err := os.MkdirAll(newDir, 0755); err != nil {
		t.Fatal(err)
	}
	newPath := filepath.Join(newDir, "name.mkv")
	if err := os.Rename(oldPath, newPath); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("rename scan failed: %v", err)
	}
	var count int
	if err := env.db.QueryRow("SELECT count(*) FROM downloaded_files").Scan(&count); err != nil || count != 1 {
		t.Fatalf("rename created duplicate record: %d, %v", count, err)
	}
	var newID int64
	var newVersion int
	var relative string
	if err := env.db.QueryRow("SELECT id, version, relative_path FROM downloaded_files").
		Scan(&newID, &newVersion, &relative); err != nil {
		t.Fatal(err)
	}
	if newID != id || newVersion != version+1 || relative != "New/name.mkv" {
		t.Fatalf("rename did not preserve stable ID: id=%d want=%d version=%d path=%q",
			newID, id, newVersion, relative)
	}
	_, status, _, added, changed, missing, errorCount, _ := latestScan(t, env.db)
	if status != "completed" || added != 0 || changed != 1 || missing != 0 || errorCount != 0 {
		t.Fatalf("rename counters: status=%s added=%d changed=%d missing=%d errors=%d",
			status, added, changed, missing, errorCount)
	}
}

func TestNewMarksInterruptedDownloadScanFailed(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()
	result, err := db.Exec(`INSERT INTO download_scans
		(status, trigger, started_at, discovered_files, added_files, changed_files, missing_files, error_count)
		VALUES ('running', 'manual', 1, 0, 0, 0, 0, 0)`)
	if err != nil {
		t.Fatal(err)
	}
	scanID, _ := result.LastInsertId()
	if _, err := db.Exec(`INSERT INTO operation_history (type, title, status, created_at)
		VALUES ('download_scan', 'Сканирование скачанных файлов', 'running', 1)`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	svc, err := New(ctx, db, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); svc.Drain() }()
	var status, message string
	if err := db.QueryRow("SELECT status, error_message FROM download_scans WHERE id = ?", scanID).
		Scan(&status, &message); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || !strings.Contains(message, "прервано") {
		t.Fatalf("interrupted scan not failed on startup: %q %q", status, message)
	}
	var operationStatus string
	if err := db.QueryRow(`SELECT status FROM operation_history WHERE type = 'download_scan' ORDER BY id DESC LIMIT 1`).
		Scan(&operationStatus); err != nil || operationStatus != "error" {
		t.Fatalf("interrupted operation not failed: %q, %v", operationStatus, err)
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

func TestSnapshotMatchingIndexUsesPathHardlinkAndRejectsSymlink(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "downloads")
	for _, relative := range []string{"Film/movie.mkv", "Alias/movie.mkv", "Link"} {
		target := filepath.Join(root, filepath.FromSlash(relative))
		if relative == "Link" {
			if err := os.MkdirAll(target, 0755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			t.Fatal(err)
		}
		if relative == "Film/movie.mkv" {
			if err := os.WriteFile(target, []byte("video"), 0644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Link(filepath.Join(root, "Film", "movie.mkv"), filepath.Join(root, "Alias", "movie.mkv")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "Film", "movie.mkv"), filepath.Join(root, "Link", "movie.mkv")); err != nil {
		t.Fatal(err)
	}
	walked, err := walkDownloads(context.Background(), root, walkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	hashPath := testHash(501)
	hashAlias := testHash(502)
	hashSymlink := testHash(503)
	snapshot := healthySnapshot(
		testTorrent(hashPath, "Path", root, 0, testFile(0, "Film/movie.mkv", 5, 5)),
		testTorrent(hashAlias, "Alias", root, 0, testFile(1, "Alias/movie.mkv", 5, 5)),
		testTorrent(hashSymlink, "Symlink", root, 0, testFile(2, "Link/movie.mkv", 5, 5)),
	)
	matched := matchSnapshotFiles(root, walked.files, snapshot, true)
	byPath := make(map[string]ScannedFile)
	for _, file := range matched {
		byPath[file.RelativePath] = file
	}
	film, ok := byPath["Film/movie.mkv"]
	if !ok {
		t.Fatalf("Film file missing from matched result: %+v", matched)
	}
	filmLinks := make(map[string]LinkObservation)
	for _, link := range film.Links {
		filmLinks[link.InfoHash] = link
	}
	if link, ok := filmLinks[hashPath]; !ok || link.LinkKind != "path" {
		t.Fatalf("path match missing: %+v", film.Links)
	}
	if link, ok := filmLinks[hashAlias]; !ok || link.LinkKind != "hardlink" {
		t.Fatalf("hardlink match missing: %+v", film.Links)
	}
	if _, found := filmLinks[hashSymlink]; found {
		t.Fatalf("symlink candidate was matched: %+v", film.Links)
	}
	alias, ok := byPath["Alias/movie.mkv"]
	if !ok {
		t.Fatalf("Alias file missing from matched result: %+v", matched)
	}
	aliasLinks := make(map[string]LinkObservation)
	for _, link := range alias.Links {
		aliasLinks[link.InfoHash] = link
	}
	if link, ok := aliasLinks[hashAlias]; !ok || link.LinkKind != "path" {
		t.Fatalf("alias path match missing: %+v", alias.Links)
	}
	if link, ok := aliasLinks[hashPath]; !ok || link.LinkKind != "hardlink" {
		t.Fatalf("alias hardlink match missing: %+v", alias.Links)
	}
	if _, found := aliasLinks[hashSymlink]; found {
		t.Fatalf("symlink candidate matched alias file: %+v", alias.Links)
	}
}
