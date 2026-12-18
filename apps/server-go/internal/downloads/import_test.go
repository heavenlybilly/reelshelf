package downloads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"reelshelf/server/internal/library"
	"reelshelf/server/internal/storage"
)

type importTransmission struct {
	mu                       sync.Mutex
	hash, fileName, location string
	size                     int64
	present                  bool
	failRemove               bool
	failRemoveAfterDelete    bool
	methods                  []string
	onMethod                 func(string)
}

func (f *importTransmission) RoundTrip(req *http.Request) (*http.Response, error) {
	var rpc struct {
		Method    string
		Arguments map[string]any
	}
	if err := json.NewDecoder(req.Body).Decode(&rpc); err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.methods = append(f.methods, rpc.Method)
	hook := f.onMethod
	f.mu.Unlock()
	if hook != nil {
		hook(rpc.Method)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	arguments := Object{}
	switch rpc.Method {
	case "session-get":
		arguments = Object{"version": "4.0"}
	case "free-space":
		arguments = Object{"size_bytes": 1 << 30}
	case "torrent-get":
		fields, _ := rpc.Arguments["fields"].([]any)
		if _, byID := rpc.Arguments["ids"]; byID {
			if !f.present {
				arguments = Object{"torrents": []any{}}
			} else if slices.Contains(fields, any("files")) {
				arguments = Object{"torrents": []any{Object{
					"files":      []any{Object{"name": f.fileName, "length": f.size, "bytes_completed": f.size}},
					"file_stats": []any{Object{"priority": 1}},
				}}}
			} else {
				arguments = Object{"torrents": []any{Object{"download_dir": f.location}}}
			}
		} else {
			torrents := []any{}
			if f.present {
				torrents = append(torrents, Object{
					"hash_string": f.hash, "name": "Film (2016)", "labels": []any{"reelshelf"},
					"download_dir": f.location, "left_until_done": 0, "percent_done": 1,
					"total_size": f.size, "status": 0,
				})
			}
			arguments = Object{"torrents": torrents}
		}
	case "torrent-set-location":
		location, _ := rpc.Arguments["location"].(string)
		if location != "" && location != f.location {
			from := filepath.Join(f.location, f.fileName)
			to := filepath.Join(location, f.fileName)
			if err := os.MkdirAll(filepath.Dir(to), 0777); err != nil {
				return nil, err
			}
			if err := os.Rename(from, to); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			f.location = location
		}
	case "torrent-remove":
		if f.failRemove {
			return nil, context.DeadlineExceeded
		}
		f.present = false
		if f.failRemoveAfterDelete {
			return nil, context.DeadlineExceeded
		}
	case "torrent-stop", "torrent-start":
	}
	body, err := json.Marshal(Object{"result": "success", "arguments": arguments})
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
}

func (f *importTransmission) snapshot() (bool, string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.present, f.location, append([]string(nil), f.methods...)
}

type importFixture struct {
	db                    *sql.DB
	downloads, media      string
	hash, fileName        string
	fake                  *importTransmission
	service               *Service
	library               *library.Service
	downloadDir, mediaDir string
	extraFile             string
	markerPath            string
}

func newImportFixture(t *testing.T, seed bool) *importFixture {
	t.Helper()
	return newImportFixtureWithName(t, seed, "Film (2016).mkv")
}

func newImportFixtureWithName(t *testing.T, seed bool, fileName string) *importFixture {
	t.Helper()
	db := openDownloadsTestDB(t)
	downloads, media := t.TempDir(), t.TempDir()
	downloads, err := filepath.EvalSymlinks(downloads)
	if err != nil {
		t.Fatal(err)
	}
	media, err = filepath.EvalSymlinks(media)
	if err != nil {
		t.Fatal(err)
	}
	configureDownloadsPaths(t, db, downloads, media)
	_, hash := makeTestTorrent(t, "movie.mkv", 5)
	downloadDir := filepath.Join(downloads, "Film (2016)")
	if err := os.MkdirAll(downloadDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(filepath.Join(downloadDir, fileName)), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(downloadDir, fileName), []byte("video"), 0600); err != nil {
		t.Fatal(err)
	}
	extraFile := filepath.Join(downloadDir, "extra.part")
	if err := os.WriteFile(extraFile, []byte("part"), 0600); err != nil {
		t.Fatal(err)
	}
	markerPath := filepath.Join(downloadDir, ownerMarker)
	if err := os.WriteFile(markerPath, []byte(hash+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	mediaDir := filepath.Join(media, "Film (2016)")
	if _, err := db.Exec(`INSERT INTO download_jobs
		(hash, original_title, release_year, selected_file_index, selected_file_name,
		status, tmdb_id, created_at, updated_at, import_keep_seeding)
		VALUES (?, 'Film', 2016, 0, ?, 'ready', NULL, 1000, 1000, ?)`,
		hash, fileName, seed); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO download_job_files (download_hash, file_index, name, size_bytes, wanted)
		VALUES (?, 0, ?, 5, 1)`, hash, fileName); err != nil {
		t.Fatal(err)
	}
	fake := &importTransmission{
		hash: hash, fileName: fileName, location: downloadDir, size: 5, present: true,
	}
	client := NewClient(Options{BaseURL: "http://transmission.invalid", TimeoutMs: 1000})
	client.http.Transport = fake
	lib, err := library.New(context.Background(), db, false, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{DB: db, Client: client}
	return &importFixture{
		db: db, downloads: downloads, media: media, hash: hash, fileName: fileName,
		fake: fake, service: service, library: lib,
		downloadDir: downloadDir, mediaDir: mediaDir, extraFile: extraFile, markerPath: markerPath,
	}
}

func TestImportPreservesSourceOnScanFailureAndRetrySucceeds(t *testing.T) {
	fixture := newImportFixture(t, false)
	ctx := context.Background()
	fixture.service.Scan = func() error { return errors.New("scan failed") }
	err := fixture.service.Import(ctx, fixture.hash, false)
	if err == nil {
		t.Fatal("import succeeded despite scan failure")
	}
	for _, path := range []string{fixture.extraFile, fixture.markerPath} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("source data removed after scan failure: %s: %v", path, err)
		}
	}
	var status string
	var mediaFile sql.NullInt64
	if err := fixture.db.QueryRow(`SELECT status, media_file_id FROM download_jobs WHERE hash = ?`, fixture.hash).
		Scan(&status, &mediaFile); err != nil {
		t.Fatal(err)
	}
	if status != "error" || mediaFile.Valid {
		t.Fatalf("job after scan failure: %q, %v", status, mediaFile)
	}
	if present, location, _ := fixture.fake.snapshot(); !present || location != fixture.mediaDir {
		t.Fatalf("torrent state after move: present=%v location=%q", present, location)
	}

	// Даже если сканирование формально завершилось без ошибки, отсутствие
	// записи media_files запрещает очистку каталога загрузки.
	fixture.service.Scan = func() error { return nil }
	err = fixture.service.Import(ctx, fixture.hash, false)
	var public *Error
	if !errors.As(err, &public) || public.Code != "DOWNLOAD_IMPORT_UNCONFIRMED" {
		t.Fatalf("expected confirmation error, got %v", err)
	}
	for _, path := range []string{fixture.extraFile, fixture.markerPath} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("source data removed before confirmation: %s: %v", path, err)
		}
	}

	fixture.service.Scan = fixture.library.WaitForScan
	if err := fixture.service.Control(ctx, "retry-import", fixture.hash); err != nil {
		t.Fatalf("retry import failed: %v", err)
	}
	var operationStatus string
	if err := fixture.db.QueryRow(`SELECT status FROM operation_history WHERE type = 'import' ORDER BY id DESC LIMIT 1`).Scan(&operationStatus); err != nil || operationStatus != "completed" {
		t.Fatalf("operation status: %q, %v", operationStatus, err)
	}
	if err := fixture.db.QueryRow(`SELECT status, media_file_id FROM download_jobs WHERE hash = ?`, fixture.hash).
		Scan(&status, &mediaFile); err != nil {
		t.Fatal(err)
	}
	var mediaID int64
	if err := fixture.db.QueryRow(`SELECT id FROM media_files WHERE relative_path = 'Film (2016)/Film (2016).mkv'`).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	if status != "completed" || !mediaFile.Valid || mediaFile.Int64 != mediaID {
		t.Fatalf("job after retry: %q, %v (want %d)", status, mediaFile, mediaID)
	}
	if _, err := os.Stat(fixture.downloadDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("download directory not cleaned after confirmed import: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fixture.mediaDir, fixture.fileName)); err != nil {
		t.Fatalf("imported file missing: %v", err)
	}
	if present, _, _ := fixture.fake.snapshot(); present {
		t.Fatal("completed torrent was not removed from Transmission")
	}
}

func TestImportRetryPreservesSeedModeAndFinishCompletes(t *testing.T) {
	fixture := newImportFixture(t, false)
	ctx := context.Background()
	fixture.service.Scan = func() error { return errors.New("scan failed") }
	if err := fixture.service.Import(ctx, fixture.hash, true); err == nil {
		t.Fatal("import succeeded despite scan failure")
	}
	var keepSeeding int
	if err := fixture.db.QueryRow(`SELECT import_keep_seeding FROM download_jobs WHERE hash = ?`, fixture.hash).
		Scan(&keepSeeding); err != nil || keepSeeding != 1 {
		t.Fatalf("seed mode was not persisted: %d, %v", keepSeeding, err)
	}
	fixture.service.Scan = fixture.library.WaitForScan
	if err := fixture.service.Control(ctx, "retry-import", fixture.hash); err != nil {
		t.Fatalf("retry import failed: %v", err)
	}
	var status string
	var mediaFile sql.NullInt64
	if err := fixture.db.QueryRow(`SELECT status, media_file_id FROM download_jobs WHERE hash = ?`, fixture.hash).
		Scan(&status, &mediaFile); err != nil {
		t.Fatal(err)
	}
	if status != "seeding_library" || !mediaFile.Valid {
		t.Fatalf("seed import result: %q, %v", status, mediaFile)
	}
	present, location, methods := fixture.fake.snapshot()
	if !present || location != fixture.mediaDir {
		t.Fatalf("seeding torrent state: present=%v location=%q", present, location)
	}
	if !slices.Contains(methods, "torrent-start") {
		t.Fatalf("torrent was not restarted for seeding: %v", methods)
	}
	if err := fixture.service.Control(ctx, "finish", fixture.hash); err != nil {
		t.Fatalf("finish failed: %v", err)
	}
	if err := fixture.db.QueryRow(`SELECT status FROM download_jobs WHERE hash = ?`, fixture.hash).Scan(&status); err != nil || status != "completed" {
		t.Fatalf("finish status: %q, %v", status, err)
	}
	if present, _, _ := fixture.fake.snapshot(); present {
		t.Fatal("finished torrent still present")
	}
}

func TestImportBlocksCleanupWhenStorageBecomesUnavailable(t *testing.T) {
	fixture := newImportFixture(t, false)
	var mu sync.Mutex
	mounted := true
	provider := func() ([]storage.MountEntry, error) {
		mu.Lock()
		defer mu.Unlock()
		if !mounted {
			return []storage.MountEntry{{Target: "/"}}, nil
		}
		return []storage.MountEntry{{Target: fixture.downloads}, {Target: fixture.media}}, nil
	}
	guard := storage.NewWithMountInfo(fixture.media, fixture.downloads, provider)
	fixture.service.Storage = guard
	fixture.library.SetStorage(guard)
	fixture.service.Scan = func() error {
		err := fixture.library.WaitForScan()
		mu.Lock()
		mounted = false
		mu.Unlock()
		return err
	}
	err := fixture.service.Import(context.Background(), fixture.hash, false)
	var public *Error
	if !errors.As(err, &public) || public.Code != "DOWNLOADS_STORAGE_UNAVAILABLE" {
		t.Fatalf("expected storage unavailable error, got %v", err)
	}
	for _, path := range []string{fixture.extraFile, fixture.markerPath} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("source data removed while storage was unavailable: %s: %v", path, err)
		}
	}
	var status string
	var mediaFile sql.NullInt64
	if err := fixture.db.QueryRow(`SELECT status, media_file_id FROM download_jobs WHERE hash = ?`, fixture.hash).
		Scan(&status, &mediaFile); err != nil {
		t.Fatal(err)
	}
	if status != "error" || mediaFile.Valid {
		t.Fatalf("job after storage loss: %q, %v", status, mediaFile)
	}
	var operationStatus string
	if err := fixture.db.QueryRow(`SELECT status FROM operation_history WHERE type = 'import' ORDER BY id DESC LIMIT 1`).
		Scan(&operationStatus); err != nil || operationStatus != "error" {
		t.Fatalf("operation status after storage loss: %q, %v", operationStatus, err)
	}

	mu.Lock()
	mounted = true
	mu.Unlock()
	fixture.service.Scan = fixture.library.WaitForScan
	if err := fixture.service.Control(context.Background(), "retry-import", fixture.hash); err != nil {
		t.Fatalf("import retry after mount recovery failed: %v", err)
	}
	if err := fixture.db.QueryRow(`SELECT status, media_file_id FROM download_jobs WHERE hash = ?`, fixture.hash).
		Scan(&status, &mediaFile); err != nil || status != "completed" || !mediaFile.Valid {
		t.Fatalf("job after storage recovery: %q %v %v", status, mediaFile, err)
	}
	if _, err := os.Stat(fixture.downloadDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("download directory not cleaned after recovery: %v", err)
	}
}
