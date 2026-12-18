package downloads

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"reelshelf/server/internal/reconciliation"
)

func openDownloadsTestDB(t *testing.T) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.sqlite")
	db, err := reconciliation.OpenWithMode(path, "rwc")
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

func makeTestTorrent(t *testing.T, name string, length int) ([]byte, string) {
	t.Helper()
	info := fmt.Sprintf("d6:lengthi%de4:name%d:%se", length, len(name), name)
	data := []byte("d4:info" + info + "e")
	sum := sha1.Sum([]byte(info))
	return data, hex.EncodeToString(sum[:])
}

type fakeTransmission struct {
	mu             sync.Mutex
	torrents       map[string]*lifecycleTransmission
	methods        []string
	failMethod     string
	afterConfigure func()
	afterStart     func()
	onLookup       func()
	addFileName    string
	addLength      int
}

func (f *fakeTransmission) lookupTorrent(hash string) *lifecycleTransmission {
	if f.torrents == nil {
		f.torrents = make(map[string]*lifecycleTransmission)
	}
	return f.torrents[hash]
}

func (f *fakeTransmission) RoundTrip(req *http.Request) (*http.Response, error) {
	var rpc struct {
		Method    string
		Arguments map[string]any
	}
	if err := json.NewDecoder(req.Body).Decode(&rpc); err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.methods = append(f.methods, rpc.Method)
	fail := f.failMethod == rpc.Method
	hook := f.onLookup
	f.mu.Unlock()
	if fail {
		return &http.Response{StatusCode: 401, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	arguments := Object{}
	switch rpc.Method {
	case "session-get":
		arguments = Object{"version": "3.00 (fake)", "rpc-version": 16}
	case "torrent-add":
		encoded, _ := rpc.Arguments["metainfo"].(string)
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return nil, err
		}
		preview, err := ParseTorrent(data)
		if err != nil {
			return nil, err
		}
		f.mu.Lock()
		if existing := f.lookupTorrent(preview.Hash); existing != nil {
			arguments = Object{"torrent-duplicate": Object{"hashString": preview.Hash}}
			f.mu.Unlock()
			break
		}
		dir, _ := rpc.Arguments["download-dir"].(string)
		if dir == "" {
			dir, _ = rpc.Arguments["download_dir"].(string)
		}
		length := f.addLength
		if length == 0 {
			length = 5
		}
		fileName := f.addFileName
		if fileName == "" {
			fileName = "movie.mkv"
		}
		files := make([]lifecycleFile, 0, len(preview.Files))
		for _, file := range preview.Files {
			size := file.Size
			if len(preview.Files) == 1 && length != 0 {
				size = int64(length)
			}
			name := file.Name
			if len(preview.Files) == 1 && fileName != "" {
				name = fileName
			}
			files = append(files, lifecycleFile{name: name, length: size, wanted: true})
		}
		f.torrents[preview.Hash] = &lifecycleTransmission{
			mu:          sync.Mutex{},
			present:     true,
			hash:        preview.Hash,
			name:        "Film (2016)",
			downloadDir: dir,
			files:       files,
			fileName:    fileName,
		}
		f.mu.Unlock()
		arguments = Object{"torrent-added": Object{"hashString": preview.Hash, "name": "Film (2016)"}}
	case "torrent-get":
		if hook != nil {
			hook()
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		var rows []any
		byID := false
		var idHash string
		if ids, ok := rpc.Arguments["ids"].([]any); ok && len(ids) > 0 {
			byID = true
			idHash, _ = ids[0].(string)
		}
		for hash, torrent := range f.torrents {
			if byID && hash != idHash {
				continue
			}
			if !torrent.present {
				continue
			}
			var total int64
			files := make([]any, len(torrent.files))
			stats := make([]any, len(torrent.files))
			for i, file := range torrent.files {
				completed := int64(0)
				if torrent.started {
					completed = file.length
				}
				files[i] = Object{"name": file.name, "length": file.length, "bytesCompleted": completed}
				stats[i] = Object{"priority": 1, "wanted": file.wanted}
				total += file.length
			}
			rows = append(rows, Object{
				"hashString": hash, "name": torrent.name, "downloadDir": torrent.downloadDir,
				"labels": stringSliceAny(torrent.labels), "status": lifecycleStatus(torrent.started),
				"files": files, "fileStats": stats, "totalSize": total,
				"leftUntilDone": lifecycleLeft(torrent.started, total),
				"percentDone":   lifecycleProgress(torrent.started),
			})
		}
		arguments = Object{"torrents": rows}
	case "torrent-set":
		f.mu.Lock()
		ids, _ := rpc.Arguments["ids"].([]any)
		for _, raw := range ids {
			hash, _ := raw.(string)
			torrent := f.lookupTorrent(hash)
			if torrent == nil {
				continue
			}
			if labels, ok := rpc.Arguments["labels"].([]any); ok {
				torrent.labels = anyStrings(labels)
			}
			if wanted, ok := rpc.Arguments["files-wanted"]; ok {
				applyWanted(torrent.files, wanted, true)
			}
			if wanted, ok := rpc.Arguments["files_wanted"]; ok {
				applyWanted(torrent.files, wanted, true)
			}
			if unwanted, ok := rpc.Arguments["files-unwanted"]; ok {
				applyWanted(torrent.files, unwanted, false)
			}
			if unwanted, ok := rpc.Arguments["files_unwanted"]; ok {
				applyWanted(torrent.files, unwanted, false)
			}
		}
		f.mu.Unlock()
	case "torrent-rename-path":
		ids, _ := rpc.Arguments["ids"].([]any)
		path, _ := rpc.Arguments["path"].(string)
		name, _ := rpc.Arguments["name"].(string)
		f.mu.Lock()
		for _, raw := range ids {
			hash, _ := raw.(string)
			if torrent := f.lookupTorrent(hash); torrent != nil {
				for i := range torrent.files {
					if torrent.files[i].name == path {
						torrent.files[i].name = name
					}
				}
				torrent.fileName = name
			}
		}
		f.mu.Unlock()
		if callback := f.afterConfigure; callback != nil {
			callback()
		}
	case "torrent-start":
		f.mu.Lock()
		ids, _ := rpc.Arguments["ids"].([]any)
		for _, raw := range ids {
			hash, _ := raw.(string)
			if torrent := f.lookupTorrent(hash); torrent != nil {
				torrent.started = true
			}
		}
		f.mu.Unlock()
		if callback := f.afterStart; callback != nil {
			callback()
		}
	case "torrent-remove":
		f.mu.Lock()
		ids, _ := rpc.Arguments["ids"].([]any)
		for _, raw := range ids {
			hash, _ := raw.(string)
			delete(f.torrents, hash)
		}
		f.mu.Unlock()
	case "torrent-stop", "torrent-verify", "torrent-reannounce":
	}
	body, err := json.Marshal(Object{"result": "success", "arguments": arguments})
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
}

func (f *fakeTransmission) methodList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.methods...)
}

func newFakeClient(fake *fakeTransmission) *Client {
	client := NewClient(Options{BaseURL: "http://transmission.invalid", TimeoutMs: 1000})
	client.http.Transport = fake
	return client
}

func configureDownloadsPaths(t *testing.T, db *sql.DB, downloads, media string) {
	t.Helper()
	if _, err := db.Exec(`UPDATE app_settings SET downloads_path = ?, media_path = ? WHERE id = 1`,
		downloads, media); err != nil {
		t.Fatal(err)
	}
}

func TestAddRejectsExistingNonEmptyDirectory(t *testing.T) {
	db := openDownloadsTestDB(t)
	downloads, media := t.TempDir(), t.TempDir()
	configureDownloadsPaths(t, db, downloads, media)
	name := "Film (2016)"
	dir := filepath.Join(downloads, name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	userFile := filepath.Join(dir, "user.txt")
	if err := os.WriteFile(userFile, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	torrent, hash := makeTestTorrent(t, "movie.mkv", 5)
	fake := &fakeTransmission{}
	service := &Service{DB: db, Client: newFakeClient(fake)}
	_, err := service.Add(context.Background(), AddDownload{
		Hash: hash, Title: "Film", Year: 2016, Index: 0, Torrent: torrent,
	})
	var public *Error
	if !errors.As(err, &public) || public.Code != "DOWNLOAD_DIRECTORY_CONFLICT" {
		t.Fatalf("expected directory conflict, got %v", err)
	}
	if methods := fake.methodList(); len(methods) != 0 {
		t.Fatalf("Transmission called before reservation: %v", methods)
	}
	if data, err := os.ReadFile(userFile); err != nil || string(data) != "keep" {
		t.Fatalf("user file changed: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(dir, ownerMarker)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker created in foreign directory: %v", err)
	}
}

func TestAddPreventsConflictingOwnersAndAllowsRepeatedRequest(t *testing.T) {
	db := openDownloadsTestDB(t)
	downloads, media := t.TempDir(), t.TempDir()
	configureDownloadsPaths(t, db, downloads, media)
	torrentA, hashA := makeTestTorrent(t, "movie.mkv", 5)
	torrentB, hashB := makeTestTorrent(t, "movie.mkv", 6)
	fake := &fakeTransmission{}
	service := &Service{DB: db, Client: newFakeClient(fake)}
	if _, err := service.Add(context.Background(), AddDownload{
		Hash: hashA, Title: "Film", Year: 2016, Index: 0, Torrent: torrentA,
	}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(downloads, "Film (2016)")
	marker := filepath.Join(dir, ownerMarker)
	data, err := os.ReadFile(marker)
	if err != nil || strings.TrimSpace(string(data)) != hashA {
		t.Fatalf("initial marker: %q, %v", data, err)
	}
	before := len(fake.methodList())
	_, err = service.Add(context.Background(), AddDownload{
		Hash: hashB, Title: "Film", Year: 2016, Index: 0, Torrent: torrentB,
	})
	var public *Error
	if !errors.As(err, &public) || public.Code != "DOWNLOAD_DIRECTORY_CONFLICT" {
		t.Fatalf("expected owner conflict, got %v", err)
	}
	if got := len(fake.methodList()); got != before {
		t.Fatalf("Transmission called for conflicting owner: %v", fake.methodList())
	}
	data, err = os.ReadFile(marker)
	if err != nil || strings.TrimSpace(string(data)) != hashA {
		t.Fatalf("marker overwritten: %q, %v", data, err)
	}
	// Повторный запрос с тем же hash не должен удалять уже принадлежащий
	// каталог и маркер, даже если Transmission сообщает о дубликате.
	_, err = service.Add(context.Background(), AddDownload{
		Hash: hashA, Title: "Film", Year: 2016, Index: 0, Torrent: torrentA,
	})
	if !errors.As(err, &public) || public.Code != "TORRENT_DUPLICATE" {
		t.Fatalf("expected duplicate torrent, got %v", err)
	}
	data, err = os.ReadFile(marker)
	if err != nil || strings.TrimSpace(string(data)) != hashA {
		t.Fatalf("marker lost after repeat: %q, %v", data, err)
	}
	for _, method := range fake.methodList() {
		if method == "torrent-remove" {
			t.Fatal("repeated request removed existing torrent")
		}
	}
	var jobs int
	if err := db.QueryRow("SELECT count(*) FROM download_jobs").Scan(&jobs); err != nil || jobs != 1 {
		t.Fatalf("download jobs: %d, %v", jobs, err)
	}
}

func TestAddFailureDoesNotDeleteUserFiles(t *testing.T) {
	t.Run("rpc failure with existing owned files", func(t *testing.T) {
		db := openDownloadsTestDB(t)
		downloads, media := t.TempDir(), t.TempDir()
		configureDownloadsPaths(t, db, downloads, media)
		torrent, hash := makeTestTorrent(t, "movie.mkv", 5)
		dir := filepath.Join(downloads, "Film (2016)")
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		userFile := filepath.Join(dir, "user.txt")
		if err := os.WriteFile(userFile, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ownerMarker), []byte(hash+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		fake := &fakeTransmission{failMethod: "torrent-start"}
		service := &Service{DB: db, Client: newFakeClient(fake)}
		if _, err := service.Add(context.Background(), AddDownload{
			Hash: hash, Title: "Film", Year: 2016, Index: 0, Torrent: torrent,
		}); err == nil {
			t.Fatal("expected RPC failure")
		}
		if data, err := os.ReadFile(userFile); err != nil || string(data) != "keep" {
			t.Fatalf("user file deleted after RPC failure: %q, %v", data, err)
		}
		if data, err := os.ReadFile(filepath.Join(dir, ownerMarker)); err != nil || strings.TrimSpace(string(data)) != hash {
			t.Fatalf("existing marker deleted after RPC failure: %q, %v", data, err)
		}
	})

	t.Run("save failure leaves non-empty directory", func(t *testing.T) {
		db := openDownloadsTestDB(t)
		downloads, media := t.TempDir(), t.TempDir()
		configureDownloadsPaths(t, db, downloads, media)
		if _, err := db.Exec(`INSERT INTO movies (original_title, release_year, tmdb_id, created_at, updated_at)
			VALUES ('Other', 2000, 42, 1, 1)`); err != nil {
			t.Fatal(err)
		}
		torrent, hash := makeTestTorrent(t, "movie.mkv", 5)
		fake := &fakeTransmission{}
		fake.onLookup = func() {
			if err := os.WriteFile(filepath.Join(downloads, "Film (2016)", "user.txt"), []byte("keep"), 0600); err != nil {
				t.Errorf("write user file: %v", err)
			}
		}
		service := &Service{DB: db, Client: newFakeClient(fake)}
		tmdb := int64(42)
		_, err := service.Add(context.Background(), AddDownload{
			Hash: hash, Title: "Film", Year: 2016, Index: 0, TMDB: &tmdb, Torrent: torrent,
		})
		var public *Error
		if !errors.As(err, &public) || public.Code != "MOVIE_CONFLICT" {
			t.Fatalf("expected save conflict, got %v", err)
		}
		if data, err := os.ReadFile(filepath.Join(downloads, "Film (2016)", "user.txt")); err != nil || string(data) != "keep" {
			t.Fatalf("user file deleted after save failure: %q, %v", data, err)
		}
		if _, err := os.Stat(filepath.Join(downloads, "Film (2016)", ownerMarker)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("created marker was not rolled back: %v", err)
		}
	})
}

func TestPrepareDoesNotClaimForeignDirectory(t *testing.T) {
	db := openDownloadsTestDB(t)
	downloads, media := t.TempDir(), t.TempDir()
	configureDownloadsPaths(t, db, downloads, media)
	_, hash := makeTestTorrent(t, "movie.mkv", 5)
	if _, err := db.Exec(`INSERT INTO download_jobs
		(hash, original_title, release_year, selected_file_index, selected_file_name,
		status, created_at, updated_at) VALUES (?, 'Film', 2016, 0, 'movie.mkv', 'downloading', 1, 1)`,
		hash); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(downloads, "Film (2016)")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	userFile := filepath.Join(dir, "user.txt")
	if err := os.WriteFile(userFile, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	service := &Service{DB: db, Client: newFakeClient(&fakeTransmission{})}
	if err := service.Prepare(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ownerMarker)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Prepare created marker in foreign directory: %v", err)
	}
	if data, err := os.ReadFile(userFile); err != nil || string(data) != "keep" {
		t.Fatalf("Prepare changed user file: %q, %v", data, err)
	}
	var status string
	if err := db.QueryRow(`SELECT status FROM download_jobs WHERE hash = ?`, hash).Scan(&status); err != nil || status != "error" {
		t.Fatalf("conflicting job status: %q, %v", status, err)
	}
}

func TestRecoverOrphanRejectsForeignDirectory(t *testing.T) {
	db := openDownloadsTestDB(t)
	downloads, media := t.TempDir(), t.TempDir()
	configureDownloadsPaths(t, db, downloads, media)
	_, hash := makeTestTorrent(t, "movie.mkv", 5)
	dir := filepath.Join(downloads, "Film (2016)")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	userFile := filepath.Join(dir, "user.txt")
	if err := os.WriteFile(userFile, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	client := NewClient(Options{BaseURL: "http://transmission.invalid", TimeoutMs: 1000})
	client.http.Transport = roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		body := `{"result":"success","arguments":{"torrents":[{"files":[{"name":"movie.mkv","length":5,"bytesCompleted":5}],"fileStats":[{"priority":1}]}]}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	service := &Service{DB: db, Client: client}
	err := service.recover(context.Background(), hash, Object{
		"name": "Film (2016)", "leftUntilDoneBytes": 0,
		"savePath": filepath.Join(downloads, "Film (2016)"),
	}, downloads)
	var public *Error
	if !errors.As(err, &public) || public.Code != "DOWNLOAD_DIRECTORY_CONFLICT" {
		t.Fatalf("expected foreign directory conflict, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ownerMarker)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recover created marker in foreign directory: %v", err)
	}
	if data, err := os.ReadFile(userFile); err != nil || string(data) != "keep" {
		t.Fatalf("recover changed user file: %q, %v", data, err)
	}
}
