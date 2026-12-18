package downloads

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"reelshelf/server/internal/library"
	"reelshelf/server/internal/oplock"
)

func waitForDownloadsGate(t *testing.T, gate *oplock.Gate, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if gate.Waiters() >= want {
			return
		}
		runtime.Gosched()
	}
	t.Fatalf("operation did not wait for shared gate: waiters=%d want=%d", gate.Waiters(), want)
}

func waitResult(t *testing.T, ch <-chan error, label string) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not finish: possible deadlock", label)
		return nil
	}
}

func TestImportedTorrentBlocksLibraryMutationsForDirectAndHardlinkPaths(t *testing.T) {
	for _, tc := range []struct {
		name      string
		fileName  string
		hardlinks bool
	}{
		{name: "direct", fileName: "Film (2016).mkv"},
		{name: "hardlink", fileName: "release/Film (2016).mkv", hardlinks: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newImportFixtureWithName(t, true, tc.fileName)
			fixture.service.Scan = fixture.library.WaitForScan
			if err := fixture.service.Import(context.Background(), fixture.hash, true); err != nil {
				t.Fatalf("import failed: %v", err)
			}
			var mediaID int64
			if err := fixture.db.QueryRow(`SELECT id FROM media_files
				WHERE relative_path = 'Film (2016)/Film (2016).mkv' AND trashed_at IS NULL`).Scan(&mediaID); err != nil {
				t.Fatal(err)
			}
			if tc.hardlinks {
				mediaFile := filepath.Join(fixture.mediaDir, "Film (2016).mkv")
				stageFile := filepath.Join(fixture.media, stagingDirectory, fixture.hash, filepath.FromSlash(tc.fileName))
				original, err := os.Stat(mediaFile)
				if err != nil {
					t.Fatal(err)
				}
				staged, err := os.Stat(stageFile)
				if err != nil {
					t.Fatalf("staging hardlink missing: %v", err)
				}
				if !os.SameFile(original, staged) {
					t.Fatal("imported media file and staging file are not the same inode")
				}
			}
			_, err := fixture.library.Execute("rename", mediaID, library.MovieInput{Title: "Renamed", Year: 2016})
			var public *library.APIError
			if !errors.As(err, &public) || public.Code != "MEDIA_TORRENT_ACTIVE" || public.Message == "" {
				t.Fatalf("rename of seeding media was not blocked clearly: %v", err)
			}
			_, err = fixture.library.Execute("trash", mediaID, library.MovieInput{})
			if !errors.As(err, &public) || public.Code != "MEDIA_TORRENT_ACTIVE" {
				t.Fatalf("trash of seeding media was not blocked clearly: %v", err)
			}
			if err := fixture.service.Control(context.Background(), "finish", fixture.hash); err != nil {
				t.Fatalf("finish seeding failed: %v", err)
			}
			if tc.hardlinks {
				if _, err := os.Stat(filepath.Join(fixture.media, stagingDirectory, fixture.hash)); !os.IsNotExist(err) {
					t.Fatalf("staging hardlink directory not cleaned: %v", err)
				}
			}
			if _, err := fixture.library.Execute("rename", mediaID, library.MovieInput{Title: "Renamed", Year: 2016}); err != nil {
				t.Fatalf("rename after finish failed: %v", err)
			}
			var renamed string
			if err := fixture.db.QueryRow("SELECT relative_path FROM media_files WHERE id = ?", mediaID).Scan(&renamed); err != nil || renamed != "Renamed (2016)/Renamed (2016).mkv" {
				t.Fatalf("renamed path: %q, %v", renamed, err)
			}
			var status string
			if err := fixture.db.QueryRow("SELECT status FROM download_jobs WHERE hash = ?", fixture.hash).Scan(&status); err != nil || status != "completed" {
				t.Fatalf("download history lost: %q, %v", status, err)
			}
		})
	}
}

func TestImportScanAndConcurrentScanDoNotDeadlock(t *testing.T) {
	fixture := newImportFixture(t, false)
	fixture.service.Gate = fixture.library.Gate()
	fixture.service.Scan = fixture.library.WaitForScan
	fixture.service.ScanLocked = fixture.library.WaitForScanLocked
	entered := make(chan struct{})
	release := make(chan struct{})
	fixture.fake.onMethod = func(method string) {
		if method == "torrent-stop" {
			close(entered)
			<-release
		}
	}
	importResult := make(chan error, 1)
	go func() { importResult <- fixture.service.Import(context.Background(), fixture.hash, false) }()
	<-entered
	scanResult := make(chan error, 1)
	go func() { scanResult <- fixture.library.WaitForScan() }()
	waitForDownloadsGate(t, fixture.library.Gate(), 1)
	close(release)
	if err := waitResult(t, importResult, "import"); err != nil {
		t.Fatalf("import failed: %v", err)
	}
	if err := waitResult(t, scanResult, "concurrent scan"); err != nil {
		t.Fatalf("concurrent scan failed: %v", err)
	}
	var count int
	if err := fixture.db.QueryRow("SELECT count(*) FROM media_files WHERE trashed_at IS NULL").Scan(&count); err != nil || count != 1 {
		t.Fatalf("media index after import and concurrent scan: %d, %v", count, err)
	}
}

type multiImportTorrent struct {
	hash, fileName, location string
	size                     int64
	present                  bool
}

type multiImportTransmission struct {
	mu       sync.Mutex
	torrents map[string]*multiImportTorrent
	methods  []string
	onStop   func(hash string)
}

func (f *multiImportTransmission) RoundTrip(req *http.Request) (*http.Response, error) {
	var rpc struct {
		Method    string
		Arguments map[string]any
	}
	if err := json.NewDecoder(req.Body).Decode(&rpc); err != nil {
		return nil, err
	}
	if rpc.Method == "torrent-stop" && f.onStop != nil {
		if ids, ok := rpc.Arguments["ids"].([]any); ok && len(ids) > 0 {
			hash, _ := ids[0].(string)
			f.onStop(hash)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.methods = append(f.methods, rpc.Method)
	arguments := Object{}
	switch rpc.Method {
	case "session-get":
		arguments = Object{"version": "4.0"}
	case "free-space":
		arguments = Object{"size_bytes": 1 << 30}
	case "torrent-get":
		fields, _ := rpc.Arguments["fields"].([]any)
		ids, byID := rpc.Arguments["ids"].([]any)
		if byID {
			hash, _ := ids[0].(string)
			torrent := f.torrents[hash]
			if torrent == nil || !torrent.present {
				arguments = Object{"torrents": []any{}}
				break
			}
			if slices.Contains(fields, any("files")) {
				arguments = Object{"torrents": []any{Object{
					"files":      []any{Object{"name": torrent.fileName, "length": torrent.size, "bytes_completed": torrent.size}},
					"file_stats": []any{Object{"priority": 1}},
				}}}
			} else {
				arguments = Object{"torrents": []any{Object{"download_dir": torrent.location}}}
			}
			break
		}
		rows := []any{}
		for _, torrent := range f.torrents {
			if !torrent.present {
				continue
			}
			rows = append(rows, Object{
				"hash_string": torrent.hash, "name": "Film (2016)", "labels": []any{"reelshelf"},
				"download_dir": torrent.location, "left_until_done": 0, "percent_done": 1,
				"total_size": torrent.size, "status": 0,
			})
		}
		arguments = Object{"torrents": rows}
	case "torrent-set-location":
		ids, _ := rpc.Arguments["ids"].([]any)
		location, _ := rpc.Arguments["location"].(string)
		if len(ids) > 0 && location != "" {
			hash, _ := ids[0].(string)
			if torrent := f.torrents[hash]; torrent != nil && location != torrent.location {
				from := filepath.Join(torrent.location, torrent.fileName)
				to := filepath.Join(location, torrent.fileName)
				if err := os.MkdirAll(filepath.Dir(to), 0777); err != nil {
					return nil, err
				}
				if err := os.Rename(from, to); err != nil && !errors.Is(err, os.ErrNotExist) {
					return nil, err
				}
				torrent.location = location
			}
		}
	case "torrent-remove":
		ids, _ := rpc.Arguments["ids"].([]any)
		if len(ids) > 0 {
			hash, _ := ids[0].(string)
			if torrent := f.torrents[hash]; torrent != nil {
				torrent.present = false
			}
		}
	case "torrent-stop", "torrent-start":
	}
	body, err := json.Marshal(Object{"result": "success", "arguments": arguments})
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
}

func TestTwoImportsWithSameTargetSerializeAndDoNotOverwrite(t *testing.T) {
	db := openDownloadsTestDB(t)
	downloadsDir, mediaDir := t.TempDir(), t.TempDir()
	downloadsDir, err := filepath.EvalSymlinks(downloadsDir)
	if err != nil {
		t.Fatal(err)
	}
	mediaDir, err = filepath.EvalSymlinks(mediaDir)
	if err != nil {
		t.Fatal(err)
	}
	configureDownloadsPaths(t, db, downloadsDir, mediaDir)
	_, hashA := makeTestTorrent(t, "first.mkv", 5)
	_, hashB := makeTestTorrent(t, "second.mkv", 5)
	if hashA == hashB {
		t.Fatal("fixture hashes must differ")
	}
	for _, hash := range []string{hashA, hashB} {
		if _, err := db.Exec(`INSERT INTO download_jobs
			(hash, original_title, release_year, selected_file_index, selected_file_name,
			status, created_at, updated_at)
			VALUES (?, 'Film', 2016, 0, 'Film (2016).mkv', 'ready', 1, 1)`, hash); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO download_job_files
			(download_hash, file_index, name, size_bytes, wanted) VALUES (?, 0, 'Film (2016).mkv', 5, 1)`, hash); err != nil {
			t.Fatal(err)
		}
	}
	sourceDir := filepath.Join(downloadsDir, "Film (2016)")
	if err := os.MkdirAll(sourceDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourceDir, "Film (2016).mkv"), []byte("video"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourceDir, ownerMarker), []byte(hashA+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fake := &multiImportTransmission{torrents: map[string]*multiImportTorrent{
		hashA: {hash: hashA, fileName: "Film (2016).mkv", location: sourceDir, size: 5, present: true},
		hashB: {hash: hashB, fileName: "Film (2016).mkv", location: sourceDir, size: 5, present: true},
	}}
	client := NewClient(Options{BaseURL: "http://transmission.invalid", TimeoutMs: 1000})
	client.http.Transport = fake
	lib, err := library.New(context.Background(), db, false, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{DB: db, Client: client, Gate: lib.Gate(), ScanLocked: lib.WaitForScanLocked, Scan: lib.WaitForScan}
	entered := make(chan struct{})
	release := make(chan struct{})
	fake.onStop = func(hash string) {
		if hash == hashA {
			close(entered)
			<-release
		}
	}
	resultA := make(chan error, 1)
	go func() { resultA <- service.Import(context.Background(), hashA, false) }()
	<-entered
	resultB := make(chan error, 1)
	go func() { resultB <- service.Import(context.Background(), hashB, false) }()
	waitForDownloadsGate(t, lib.Gate(), 1)
	close(release)
	if err := waitResult(t, resultA, "first import"); err != nil {
		t.Fatalf("first import failed: %v", err)
	}
	err = waitResult(t, resultB, "second import")
	var public *Error
	if !errors.As(err, &public) || public.Code != "DOWNLOAD_TARGET_CONFLICT" {
		t.Fatalf("second import should receive target conflict, got %v", err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM media_files WHERE relative_path = 'Film (2016)/Film (2016).mkv'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("media records after concurrent imports: %d, %v", count, err)
	}
	data, err := os.ReadFile(filepath.Join(mediaDir, "Film (2016)", "Film (2016).mkv"))
	if err != nil || string(data) != "video" {
		t.Fatalf("imported media content changed: %q, %v", data, err)
	}
	var statusA, statusB string
	if err := db.QueryRow("SELECT status FROM download_jobs WHERE hash = ?", hashA).Scan(&statusA); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT status FROM download_jobs WHERE hash = ?", hashB).Scan(&statusB); err != nil {
		t.Fatal(err)
	}
	if statusA != "completed" || statusB != "ready" {
		t.Fatalf("job statuses after concurrent imports: %q %q", statusA, statusB)
	}
	var operationCount int
	if err := db.QueryRow("SELECT count(*) FROM operation_history WHERE type = 'import'").Scan(&operationCount); err != nil || operationCount != 1 {
		t.Fatalf("import history rows: %d, %v", operationCount, err)
	}
}
