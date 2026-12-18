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
	"slices"
	"strings"
	"sync"
	"testing"

	"reelshelf/server/internal/storage"
)

type lifecycleFile struct {
	name   string
	length int64
	wanted bool
}

type lifecycleTransmission struct {
	mu                  sync.Mutex
	present             bool
	started             bool
	loseAdd             bool
	loseAddBeforeCreate bool
	loseStart           bool
	failRemove          bool
	partialSet          bool
	renameFailures      int
	hash                string
	name                string
	fileName            string
	downloadDir         string
	labels              []string
	files               []lifecycleFile
	addFiles            []lifecycleFile
	methods             []string
}

func (f *lifecycleTransmission) RoundTrip(req *http.Request) (*http.Response, error) {
	var rpc struct {
		Method    string
		Arguments map[string]any
	}
	if err := json.NewDecoder(req.Body).Decode(&rpc); err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.methods = append(f.methods, rpc.Method)
	arguments := Object{}
	switch rpc.Method {
	case "session-get":
		arguments = Object{"version": "3.00 (fake)", "rpc-version": 16}
	case "torrent-add":
		if f.loseAddBeforeCreate {
			f.mu.Unlock()
			return nil, context.DeadlineExceeded
		}
		encoded, _ := rpc.Arguments["metainfo"].(string)
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			f.mu.Unlock()
			return nil, err
		}
		preview, err := ParseTorrent(data)
		if err != nil {
			f.mu.Unlock()
			return nil, err
		}
		if f.present && f.hash == preview.Hash {
			arguments = Object{"torrent-duplicate": Object{"hashString": preview.Hash}}
		} else if !f.present || f.hash != preview.Hash {
			f.hash = preview.Hash
			f.name = "Film (2016)"
			f.downloadDir, _ = rpc.Arguments["download-dir"].(string)
			if f.downloadDir == "" {
				f.downloadDir, _ = rpc.Arguments["download_dir"].(string)
			}
			f.present = true
			f.started = false
			f.labels = nil
			if len(f.addFiles) > 0 {
				f.files = append([]lifecycleFile(nil), f.addFiles...)
			} else {
				f.files = make([]lifecycleFile, 0, len(preview.Files))
				for _, file := range preview.Files {
					f.files = append(f.files, lifecycleFile{name: file.Name, length: file.Size, wanted: true})
				}
			}
			for i := range f.files {
				f.files[i].wanted = true
			}
			if len(f.files) > 0 {
				f.fileName = f.files[0].name
			}
			if f.loseAdd {
				f.mu.Unlock()
				return nil, context.DeadlineExceeded
			}
			arguments = Object{"torrent-added": Object{"hashString": preview.Hash, "name": f.name}}
		}
	case "torrent-get":
		fields, _ := rpc.Arguments["fields"].([]any)
		if _, byID := rpc.Arguments["ids"]; byID {
			if !f.present {
				arguments = Object{"torrents": []any{}}
				break
			}
			files := make([]any, len(f.files))
			stats := make([]any, len(f.files))
			var total int64
			for i, file := range f.files {
				var completed int64
				if f.started {
					completed = file.length
				}
				files[i] = Object{"name": file.name, "length": file.length, "bytesCompleted": completed}
				stats[i] = Object{"priority": 1, "wanted": file.wanted}
				total += file.length
			}
			row := Object{
				"hashString": f.hash, "name": f.name, "downloadDir": f.downloadDir,
				"labels": stringSliceAny(f.labels), "status": lifecycleStatus(f.started),
				"files": files, "fileStats": stats, "totalSize": total,
				"leftUntilDone": lifecycleLeft(f.started, total),
				"percentDone":   lifecycleProgress(f.started),
			}
			_ = fields
			arguments = Object{"torrents": []any{row}}
		} else {
			torrents := []any{}
			if f.present {
				var total int64
				for _, file := range f.files {
					total += file.length
				}
				torrents = append(torrents, Object{
					"hashString": f.hash, "name": f.name, "downloadDir": f.downloadDir,
					"labels": stringSliceAny(f.labels), "status": lifecycleStatus(f.started),
					"leftUntilDone": lifecycleLeft(f.started, total),
					"percentDone":   lifecycleProgress(f.started), "totalSize": total,
				})
			}
			arguments = Object{"torrents": torrents}
		}
	case "torrent-set":
		if f.partialSet {
			// Имитируем частично применённую настройку: метка применена, выбор
			// файлов ещё нет, а ответ потерян.
			f.partialSet = false
			if labels, ok := rpc.Arguments["labels"].([]any); ok {
				f.labels = anyStrings(labels)
			}
			f.mu.Unlock()
			return nil, context.DeadlineExceeded
		}
		if labels, ok := rpc.Arguments["labels"].([]any); ok {
			f.labels = anyStrings(labels)
		}
		if wanted, ok := rpc.Arguments["files-wanted"]; ok {
			applyWanted(f.files, wanted, true)
		}
		if wanted, ok := rpc.Arguments["files_wanted"]; ok {
			applyWanted(f.files, wanted, true)
		}
		if unwanted, ok := rpc.Arguments["files-unwanted"]; ok {
			applyWanted(f.files, unwanted, false)
		}
		if unwanted, ok := rpc.Arguments["files_unwanted"]; ok {
			applyWanted(f.files, unwanted, false)
		}
	case "torrent-rename-path":
		if f.renameFailures > 0 {
			f.renameFailures--
			f.mu.Unlock()
			return nil, context.DeadlineExceeded
		}
		path, _ := rpc.Arguments["path"].(string)
		name, _ := rpc.Arguments["name"].(string)
		for i := range f.files {
			if f.files[i].name == path {
				f.files[i].name = name
			}
		}
		if name != "" {
			f.fileName = name
		}
	case "torrent-start":
		f.started = true
		if f.loseStart {
			if err := os.MkdirAll(f.downloadDir, 0777); err != nil {
				f.mu.Unlock()
				return nil, err
			}
			if err := os.WriteFile(filepath.Join(f.downloadDir, f.fileName), []byte("video"), 0600); err != nil {
				f.mu.Unlock()
				return nil, err
			}
			f.mu.Unlock()
			return nil, context.DeadlineExceeded
		}
	case "torrent-stop":
		f.started = false
	case "torrent-verify", "torrent-reannounce":
	case "torrent-remove":
		if f.failRemove {
			f.mu.Unlock()
			return nil, context.DeadlineExceeded
		}
		f.present = false
		f.started = false
	}
	body, err := json.Marshal(Object{"result": "success", "arguments": arguments})
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
}

func lifecycleStatus(started bool) int {
	if started {
		return 4
	}
	return 0
}

func lifecycleLeft(started bool, total int64) int64 {
	if started {
		return 0
	}
	return total
}

func lifecycleProgress(started bool) float64 {
	if started {
		return 1
	}
	return 0
}

func stringSliceAny(values []string) []any {
	result := make([]any, len(values))
	for i, value := range values {
		result[i] = value
	}
	return result
}

func anyStrings(values []any) []string {
	var result []string
	for _, value := range values {
		if text, ok := value.(string); ok {
			result = append(result, text)
		}
	}
	return result
}

func applyWanted(files []lifecycleFile, raw any, wanted bool) {
	values, ok := raw.([]any)
	if !ok {
		return
	}
	for _, value := range values {
		if index, ok := value.(float64); ok && int(index) >= 0 && int(index) < len(files) {
			files[int(index)].wanted = wanted
		}
	}
}

func (f *lifecycleTransmission) recoverRPC() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loseAdd = false
	f.loseStart = false
	f.failRemove = false
	f.partialSet = false
	f.renameFailures = 0
}

func (f *lifecycleTransmission) snapshot() (present, started bool, methods []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.present, f.started, append([]string(nil), f.methods...)
}

func (f *lifecycleTransmission) methodCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.methods)
}

func (f *lifecycleTransmission) state() (labels []string, files []lifecycleFile, location string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.labels...), append([]lifecycleFile(nil), f.files...), f.downloadDir
}

func newLifecycleService(t *testing.T, fake *lifecycleTransmission) (*Service, *sql.DB, string, string) {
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
	client := NewClient(Options{BaseURL: "http://transmission.invalid", TimeoutMs: 1000})
	client.http.Transport = fake
	return &Service{DB: db, Client: client}, db, downloads, media
}

func makeMultiTestTorrent(t *testing.T, names []string, lengths []int) ([]byte, string) {
	t.Helper()
	var list strings.Builder
	for i, name := range names {
		list.WriteString(fmt.Sprintf("d6:lengthi%de4:pathl%d:%see", lengths[i], len(name), name))
	}
	info := fmt.Sprintf("d5:filesl%se4:name%d:%se", list.String(), len("Multi"), "Multi")
	data := []byte("d4:info" + info + "e")
	sum := sha1.Sum([]byte(info))
	return data, hex.EncodeToString(sum[:])
}

func TestRepeatAddKeepsExistingTorrentWhenAddResponseLost(t *testing.T) {
	t.Run("existing SQLite job", func(t *testing.T) {
		fake := &lifecycleTransmission{}
		service, db, downloads, _ := newLifecycleService(t, fake)
		torrent, hash := makeTestTorrent(t, "movie.mkv", 5)
		input := AddDownload{Hash: hash, Title: "Film", Year: 2016, Index: 0, Torrent: torrent}
		if _, err := service.Add(context.Background(), input); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(downloads, "Film (2016)")
		dataFile := filepath.Join(dir, "downloaded.part")
		if err := os.WriteFile(dataFile, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		before := fake.methodCount()
		fake.mu.Lock()
		fake.loseAdd = true
		fake.mu.Unlock()
		_, err := service.Add(context.Background(), input)
		var public *Error
		if !errors.As(err, &public) || public.Code != "TORRENT_DUPLICATE" {
			t.Fatalf("expected duplicate rejection, got %v", err)
		}
		if got := fake.methodCount(); got != before {
			t.Fatalf("repeated Add made RPC calls before ownership check: %v", fake.snapshotMethods())
		}
		present, started, methods := fake.snapshot()
		if !present || !started {
			t.Fatalf("existing torrent changed: present=%v started=%v", present, started)
		}
		if slices.Contains(methods, "torrent-remove") {
			t.Fatalf("existing torrent was removed: %v", methods)
		}
		if data, err := os.ReadFile(filepath.Join(dir, ownerMarker)); err != nil || strings.TrimSpace(string(data)) != hash {
			t.Fatalf("marker changed: %q, %v", data, err)
		}
		if data, err := os.ReadFile(dataFile); err != nil || string(data) != "keep" {
			t.Fatalf("download data changed: %q, %v", data, err)
		}
		var jobs, files int
		if err := db.QueryRow("SELECT count(*) FROM download_jobs").Scan(&jobs); err != nil || jobs != 1 {
			t.Fatalf("download jobs: %d, %v", jobs, err)
		}
		if err := db.QueryRow("SELECT count(*) FROM download_job_files").Scan(&files); err != nil || files != 1 {
			t.Fatalf("download job files: %d, %v", files, err)
		}
	})

	t.Run("existing torrent only in Transmission", func(t *testing.T) {
		fake := &lifecycleTransmission{}
		service, db, downloads, _ := newLifecycleService(t, fake)
		_, hash := makeTestTorrent(t, "movie.mkv", 5)
		dir := filepath.Join(downloads, "Film (2016)")
		fake.mu.Lock()
		fake.present = true
		fake.started = true
		fake.hash = hash
		fake.name = "Film (2016)"
		fake.downloadDir = dir
		fake.fileName = "Film (2016).mkv"
		fake.labels = []string{"reelshelf"}
		fake.files = []lifecycleFile{{name: "Film (2016).mkv", length: 8, wanted: true}}
		fake.mu.Unlock()
		_, err := service.Add(context.Background(), AddDownload{
			Hash: hash, Title: "Film", Year: 2016, Index: 0, Torrent: mustTorrent(t, "movie.mkv", 5),
		})
		var public *Error
		if !errors.As(err, &public) || public.Code != "TORRENT_DUPLICATE" {
			t.Fatalf("expected duplicate rejection before adopt, got %v", err)
		}
		var jobs int
		if err := db.QueryRow("SELECT count(*) FROM download_jobs").Scan(&jobs); err != nil || jobs != 0 {
			t.Fatalf("foreign torrent was adopted: %d jobs, %v", jobs, err)
		}
		present, started, methods := fake.snapshot()
		if !present || !started || slices.Contains(methods, "torrent-remove") {
			t.Fatalf("existing torrent changed: present=%v started=%v methods=%v", present, started, methods)
		}
	})
}

func (f *lifecycleTransmission) snapshotMethods() []string {
	_, _, methods := f.snapshot()
	return methods
}

func mustTorrent(t *testing.T, name string, length int) []byte {
	t.Helper()
	data, _ := makeTestTorrent(t, name, length)
	return data
}

func TestAddPersistsSelectionBeforeRpcAndRecoversLostTorrentAdd(t *testing.T) {
	fake := &lifecycleTransmission{loseAdd: true}
	service, db, downloads, _ := newLifecycleService(t, fake)
	torrent, hash := makeMultiTestTorrent(t, []string{"a.mkv", "b.mkv"}, []int{5, 7})
	tmdb := int64(42)
	input := AddDownload{Hash: hash, Title: "Film", Year: 2016, Index: 1, TMDB: &tmdb, Torrent: torrent}
	_, err := service.Add(context.Background(), input)
	if err == nil {
		t.Fatal("Add succeeded despite lost torrent-add response")
	}
	// Torrent действительно создан до потери HTTP-ответа.
	present, started, methods := fake.snapshot()
	if !present || started {
		t.Fatalf("torrent-add must create paused torrent before response loss: present=%v started=%v", present, started)
	}
	if slices.Contains(methods, "torrent-remove") {
		t.Fatalf("uncertain torrent-add removed torrent: %v", methods)
	}
	assertPendingMultiVideo(t, db, downloads, hash, hash, true)
	fake.recoverRPC()
	restarted := &Service{DB: db, Client: service.Client}
	if err := restarted.Prepare(); err != nil {
		t.Fatalf("Prepare with pending add: %v", err)
	}
	result, err := restarted.Add(context.Background(), input)
	if err != nil {
		t.Fatalf("repeat Add did not resume pending operation: %v", err)
	}
	if result["hash"] != hash || result["name"] != "Film (2016)" {
		t.Fatalf("resumed add result: %v", result)
	}
	present, started, methods = fake.snapshot()
	if !present || !started || slices.Contains(methods, "torrent-remove") {
		t.Fatalf("resumed torrent state: present=%v started=%v methods=%v", present, started, methods)
	}
	labels, files, location := fake.state()
	if !slices.Contains(labels, "reelshelf") || location != filepath.Join(downloads, "Film (2016)") {
		t.Fatalf("torrent configuration after resume: labels=%v location=%q", labels, location)
	}
	if len(files) != 2 || files[0].wanted || !files[1].wanted || files[1].name != "Film (2016).mkv" {
		t.Fatalf("file selection after resume: %+v", files)
	}
	assertPendingMultiVideo(t, db, downloads, hash, hash, false)
}

func assertPendingMultiVideo(t *testing.T, db *sql.DB, downloads, storedHash, wantHash string, wantPending bool) {
	t.Helper()
	var status, selectedName string
	var selectedIndex, pending int
	var tmdbID sql.NullInt64
	if err := db.QueryRow(`SELECT status, selected_file_index, selected_file_name, tmdb_id, add_pending
		FROM download_jobs WHERE hash = ?`, storedHash).Scan(&status, &selectedIndex, &selectedName, &tmdbID, &pending); err != nil {
		t.Fatalf("pending job missing: %v", err)
	}
	if wantPending && pending == 0 {
		t.Fatal("job was not marked as pending before first RPC")
	}
	if !wantPending && pending != 0 {
		t.Fatal("pending flag was not cleared after successful add")
	}
	if status != "downloading" || selectedIndex != 1 || selectedName != "b.mkv" || !tmdbID.Valid || tmdbID.Int64 != 42 {
		t.Fatalf("job state: %q %d %q %v", status, selectedIndex, selectedName, tmdbID)
	}
	var files, wantedFiles int
	if err := db.QueryRow(`SELECT count(*), coalesce(sum(wanted), 0) FROM download_job_files WHERE download_hash = ?`,
		storedHash).Scan(&files, &wantedFiles); err != nil || files != 2 || wantedFiles != 1 {
		t.Fatalf("job files: count=%d wanted=%d err=%v", files, wantedFiles, err)
	}
	marker := filepath.Join(downloads, "Film (2016)", ownerMarker)
	if data, err := os.ReadFile(marker); err != nil || strings.TrimSpace(string(data)) != wantHash {
		t.Fatalf("ownership marker missing after failure: %q, %v", data, err)
	}
}

func TestAddResumesWhenRequestDidNotReachTransmission(t *testing.T) {
	fake := &lifecycleTransmission{loseAddBeforeCreate: true}
	service, db, downloads, _ := newLifecycleService(t, fake)
	torrent, hash := makeTestTorrent(t, "movie.mkv", 5)
	input := AddDownload{Hash: hash, Title: "Film", Year: 2016, Index: 0, Torrent: torrent}
	if _, err := service.Add(context.Background(), input); err == nil {
		t.Fatal("Add succeeded despite transport failure before torrent creation")
	}
	present, _, _ := fake.snapshot()
	if present {
		t.Fatal("torrent unexpectedly created")
	}
	var pending int
	if err := db.QueryRow("SELECT add_pending FROM download_jobs WHERE hash = ?", hash).Scan(&pending); err != nil || pending != 1 {
		t.Fatalf("pending job lost after failed request: %d, %v", pending, err)
	}
	fake.recoverRPC()
	fake.mu.Lock()
	fake.loseAddBeforeCreate = false
	fake.mu.Unlock()
	if _, err := service.Add(context.Background(), input); err != nil {
		t.Fatalf("repeat Add after transport recovery failed: %v", err)
	}
	present, started, _ := fake.snapshot()
	if !present || !started {
		t.Fatalf("torrent not started after resume: present=%v started=%v", present, started)
	}
	if err := db.QueryRow("SELECT add_pending FROM download_jobs WHERE hash = ?", hash).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("pending flag after resume: %d, %v", pending, err)
	}
	marker := filepath.Join(downloads, "Film (2016)", ownerMarker)
	if data, err := os.ReadFile(marker); err != nil || strings.TrimSpace(string(data)) != hash {
		t.Fatalf("marker after resume: %q, %v", data, err)
	}
}

func TestAddResumesPartiallyConfiguredSelectionAndRename(t *testing.T) {
	t.Run("partial selection", func(t *testing.T) {
		fake := &lifecycleTransmission{
			partialSet: true,
			addFiles: []lifecycleFile{
				{name: "a.mkv", length: 5},
				{name: "b.mkv", length: 7},
			},
		}
		service, db, _, _ := newLifecycleService(t, fake)
		torrent, hash := makeMultiTestTorrent(t, []string{"a.mkv", "b.mkv"}, []int{5, 7})
		input := AddDownload{Hash: hash, Title: "Film", Year: 2016, Index: 1, Torrent: torrent}
		if _, err := service.Add(context.Background(), input); err == nil {
			t.Fatal("Add succeeded despite partial torrent-set failure")
		}
		var pending int
		if err := db.QueryRow("SELECT add_pending FROM download_jobs WHERE hash = ?", hash).Scan(&pending); err != nil || pending != 1 {
			t.Fatalf("pending job lost: %d, %v", pending, err)
		}
		fake.recoverRPC()
		if _, err := service.Add(context.Background(), input); err != nil {
			t.Fatalf("resume after partial set failed: %v", err)
		}
		_, files, _ := fake.state()
		if len(files) != 2 || files[0].wanted || !files[1].wanted {
			t.Fatalf("selection not completed: %+v", files)
		}
		if err := db.QueryRow("SELECT add_pending FROM download_jobs WHERE hash = ?", hash).Scan(&pending); err != nil || pending != 0 {
			t.Fatalf("pending flag: %d, %v", pending, err)
		}
	})

	t.Run("rename failure", func(t *testing.T) {
		fake := &lifecycleTransmission{
			renameFailures: 1,
			addFiles: []lifecycleFile{
				{name: "a.mkv", length: 5},
				{name: "b.mkv", length: 7},
			},
		}
		service, db, _, _ := newLifecycleService(t, fake)
		torrent, hash := makeMultiTestTorrent(t, []string{"a.mkv", "b.mkv"}, []int{5, 7})
		input := AddDownload{Hash: hash, Title: "Film", Year: 2016, Index: 1, Torrent: torrent}
		if _, err := service.Add(context.Background(), input); err == nil {
			t.Fatal("Add succeeded despite rename failure")
		}
		_, files, _ := fake.state()
		if len(files) != 2 || files[1].name != "b.mkv" {
			t.Fatalf("rename unexpectedly applied: %+v", files)
		}
		fake.recoverRPC()
		if _, err := service.Add(context.Background(), input); err != nil {
			t.Fatalf("resume after rename failure failed: %v", err)
		}
		_, files, _ = fake.state()
		if len(files) != 2 || files[1].name != "Film (2016).mkv" || !files[1].wanted || files[0].wanted {
			t.Fatalf("rename/selection after resume: %+v", files)
		}
		var pending int
		if err := db.QueryRow("SELECT add_pending FROM download_jobs WHERE hash = ?", hash).Scan(&pending); err != nil || pending != 0 {
			t.Fatalf("pending flag: %d, %v", pending, err)
		}
	})
}

func TestAddPreservesJobOnLostStartResponse(t *testing.T) {
	fake := &lifecycleTransmission{loseStart: true, failRemove: true}
	service, db, downloads, _ := newLifecycleService(t, fake)
	torrent, hash := makeTestTorrent(t, "movie.mkv", 5)
	input := AddDownload{Hash: hash, Title: "Film", Year: 2016, Index: 0, Torrent: torrent}
	_, err := service.Add(context.Background(), input)
	if err == nil {
		t.Fatal("Add succeeded despite lost torrent-start response")
	}
	var status, selectedName string
	var selectedIndex, pending int
	if err := db.QueryRow(`SELECT status, selected_file_index, selected_file_name, add_pending
		FROM download_jobs WHERE hash = ?`, hash).Scan(&status, &selectedIndex, &selectedName, &pending); err != nil {
		t.Fatalf("job was not preserved: %v", err)
	}
	if status != "downloading" || selectedIndex != 0 || selectedName != "movie.mkv" || pending != 1 {
		t.Fatalf("preserved job: %q %d %q pending=%d", status, selectedIndex, selectedName, pending)
	}
	var files int
	if err := db.QueryRow(`SELECT count(*) FROM download_job_files WHERE download_hash = ?`, hash).Scan(&files); err != nil || files != 1 {
		t.Fatalf("download job files lost: %d, %v", files, err)
	}
	marker := filepath.Join(downloads, "Film (2016)", ownerMarker)
	if data, err := os.ReadFile(marker); err != nil || strings.TrimSpace(string(data)) != hash {
		t.Fatalf("marker lost after start failure: %q, %v", data, err)
	}
	present, started, methods := fake.snapshot()
	if !present || !started {
		t.Fatalf("torrent state after lost start: present=%v started=%v", present, started)
	}
	if slices.Contains(methods, "torrent-remove") {
		t.Fatalf("torrent was removed on uncertain start: %v", methods)
	}

	fake.recoverRPC()
	restarted := &Service{DB: db, Client: service.Client}
	if err := restarted.Prepare(); err != nil {
		t.Fatalf("Prepare after restart: %v", err)
	}
	if _, err := restarted.Add(context.Background(), input); err != nil {
		t.Fatalf("repeat Add after lost start failed: %v", err)
	}
	if err := restarted.poll(context.Background()); err != nil {
		t.Fatalf("watcher poll failed: %v", err)
	}
	if err := db.QueryRow(`SELECT status, add_pending FROM download_jobs WHERE hash = ?`, hash).Scan(&status, &pending); err != nil || status != "ready" || pending != 0 {
		t.Fatalf("status after recovery: %q pending=%d err=%v", status, pending, err)
	}
}

func TestAddPreservesMultiVideoSelectionOnLostStartResponse(t *testing.T) {
	fake := &lifecycleTransmission{
		loseStart:  true,
		failRemove: true,
		addFiles: []lifecycleFile{
			{name: "a.mkv", length: 5},
			{name: "b.mkv", length: 7},
		},
	}
	service, db, downloads, _ := newLifecycleService(t, fake)
	torrent, hash := makeMultiTestTorrent(t, []string{"a.mkv", "b.mkv"}, []int{5, 7})
	tmdb := int64(42)
	input := AddDownload{Hash: hash, Title: "Film", Year: 2016, Index: 1, TMDB: &tmdb, Torrent: torrent}
	_, err := service.Add(context.Background(), input)
	if err == nil {
		t.Fatal("Add succeeded despite lost torrent-start response")
	}
	assertPendingMultiVideo(t, db, downloads, hash, hash, true)
	if _, err := os.Stat(filepath.Join(downloads, "Film (2016)", "Film (2016).mkv")); err != nil {
		t.Fatalf("started data missing: %v", err)
	}
	fake.recoverRPC()
	restarted := &Service{DB: db, Client: service.Client}
	if err := restarted.Prepare(); err != nil {
		t.Fatalf("Prepare after restart: %v", err)
	}
	if _, err := restarted.Add(context.Background(), input); err != nil {
		t.Fatalf("repeat Add failed: %v", err)
	}
	if err := restarted.poll(context.Background()); err != nil {
		t.Fatalf("poll failed: %v", err)
	}
	var status, selectedName string
	var selectedIndex int
	if err := db.QueryRow(`SELECT status, selected_file_index, selected_file_name FROM download_jobs WHERE hash = ?`, hash).
		Scan(&status, &selectedIndex, &selectedName); err != nil {
		t.Fatal(err)
	}
	if status != "ready" || selectedIndex != 1 || selectedName != "b.mkv" {
		t.Fatalf("after recovery: %q %d %q", status, selectedIndex, selectedName)
	}
}

func TestAddSaveFailureBeforeRpcDoesNotTouchTransmission(t *testing.T) {
	fake := &lifecycleTransmission{failRemove: true}
	service, db, downloads, _ := newLifecycleService(t, fake)
	if _, err := db.Exec(`INSERT INTO movies (original_title, release_year, tmdb_id, created_at, updated_at)
		VALUES ('Other', 2000, 42, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	torrent, hash := makeTestTorrent(t, "movie.mkv", 5)
	tmdb := int64(42)
	_, err := service.Add(context.Background(), AddDownload{
		Hash: hash, Title: "Film", Year: 2016, Index: 0, TMDB: &tmdb, Torrent: torrent,
	})
	var public *Error
	if !errors.As(err, &public) || public.Code != "MOVIE_CONFLICT" {
		t.Fatalf("expected save conflict before RPC, got %v", err)
	}
	present, started, methods := fake.snapshot()
	if present || started || slices.Contains(methods, "torrent-add") {
		t.Fatalf("Transmission mutated before pending job was saved: present=%v started=%v methods=%v", present, started, methods)
	}
	var jobs int
	if err := db.QueryRow("SELECT count(*) FROM download_jobs").Scan(&jobs); err != nil || jobs != 0 {
		t.Fatalf("failed save left job: %d, %v", jobs, err)
	}
	if _, err := os.Stat(filepath.Join(downloads, "Film (2016)", ownerMarker)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker left after failed pre-RPC save: %v", err)
	}
}

func TestPrepareKeepsServerAvailableWhenDownloadsRootMissing(t *testing.T) {
	db := openDownloadsTestDB(t)
	downloads := filepath.Join(t.TempDir(), "missing-downloads")
	media := t.TempDir()
	configureDownloadsPaths(t, db, downloads, media)
	_, hash := makeTestTorrent(t, "movie.mkv", 5)
	if _, err := db.Exec(`INSERT INTO download_jobs
		(hash, original_title, release_year, selected_file_index, selected_file_name,
		status, created_at, updated_at) VALUES (?, 'Film', 2016, 0, 'Film (2016).mkv', 'ready', 1, 1)`,
		hash); err != nil {
		t.Fatal(err)
	}
	service := &Service{DB: db, Client: newFakeClient(&fakeTransmission{})}
	if err := service.Prepare(); err != nil {
		t.Fatalf("Prepare failed because downloads root is missing: %v", err)
	}
	if _, err := os.Stat(downloads); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Prepare created missing downloads root: %v", err)
	}
	var status string
	if err := db.QueryRow("SELECT status FROM download_jobs WHERE hash = ?", hash).Scan(&status); err != nil || status != "ready" {
		t.Fatalf("job changed while downloads root is missing: %q, %v", status, err)
	}
}

func TestRecoverOrphanRejectsMismatchedSavePath(t *testing.T) {
	db := openDownloadsTestDB(t)
	downloads, media := t.TempDir(), t.TempDir()
	configureDownloadsPaths(t, db, downloads, media)
	_, hash := makeTestTorrent(t, "movie.mkv", 5)
	other := t.TempDir()
	service := &Service{DB: db, Client: newFakeClient(&fakeTransmission{})}
	err := service.recover(context.Background(), hash, Object{
		"name": "Film (2016)", "leftUntilDoneBytes": 0, "savePath": other,
	}, downloads)
	var public *Error
	if !errors.As(err, &public) || public.Code != "DOWNLOAD_RECOVERY_UNSAFE" {
		t.Fatalf("expected recovery path rejection, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(downloads, "Film (2016)")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recovery created directory for mismatched savePath: %v", err)
	}
}

func TestAddBlockedWhenMandatoryDownloadsMountUnavailable(t *testing.T) {
	fake := &lifecycleTransmission{}
	service, db, downloads, media := newLifecycleService(t, fake)
	mounted := false
	guard := storage.NewWithMountInfo(media, downloads, func() ([]storage.MountEntry, error) {
		if mounted {
			return []storage.MountEntry{{Target: media}, {Target: downloads}}, nil
		}
		return []storage.MountEntry{{Target: "/"}}, nil
	})
	service.Storage = guard
	service.Scan = func() error { return nil }
	torrent, hash := makeTestTorrent(t, "movie.mkv", 5)
	input := AddDownload{Hash: hash, Title: "Film", Year: 2016, Index: 0, Torrent: torrent}
	_, err := service.Add(context.Background(), input)
	var public *Error
	if !errors.As(err, &public) || public.Code != "DOWNLOADS_STORAGE_UNAVAILABLE" {
		t.Fatalf("expected storage unavailable on ordinary directory, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(downloads, "Film (2016)")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("download directory created while mount missing: %v", err)
	}
	present, _, methods := fake.snapshot()
	if present || slices.Contains(methods, "torrent-add") {
		t.Fatalf("Transmission mutated while mount missing: %v", methods)
	}
	var jobs int
	if err := db.QueryRow("SELECT count(*) FROM download_jobs").Scan(&jobs); err != nil || jobs != 0 {
		t.Fatalf("job created while mount missing: %d, %v", jobs, err)
	}

	mounted = true
	if _, err := service.Add(context.Background(), input); err != nil {
		t.Fatalf("Add did not recover after mount restoration: %v", err)
	}
	present, started, _ := fake.snapshot()
	if !present || !started {
		t.Fatalf("torrent not started after mount recovery: present=%v started=%v", present, started)
	}
	var pending int
	if err := db.QueryRow("SELECT add_pending FROM download_jobs WHERE hash = ?", hash).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("pending flag after recovery: %d, %v", pending, err)
	}
}

func TestWatcherResumesPendingAddAfterRestart(t *testing.T) {
	fake := &lifecycleTransmission{loseStart: true}
	service, db, _, _ := newLifecycleService(t, fake)
	torrent, hash := makeTestTorrent(t, "movie.mkv", 5)
	if _, err := service.Add(context.Background(), AddDownload{
		Hash: hash, Title: "Film", Year: 2016, Index: 0, Torrent: torrent,
	}); err == nil {
		t.Fatal("Add succeeded despite lost start response")
	}
	fake.recoverRPC()
	restarted := &Service{DB: db, Client: service.Client}
	if err := restarted.Prepare(); err != nil {
		t.Fatal(err)
	}
	if err := restarted.poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	var status string
	var pending int
	if err := db.QueryRow("SELECT status, add_pending FROM download_jobs WHERE hash = ?", hash).Scan(&status, &pending); err != nil {
		t.Fatal(err)
	}
	if pending != 0 || status != "ready" {
		t.Fatalf("pending add not recovered by watcher: status=%q pending=%d", status, pending)
	}
}

func TestControlStartBlockedWhenMandatoryDownloadsMountUnavailable(t *testing.T) {
	fake := &lifecycleTransmission{}
	service, _, downloads, media := newLifecycleService(t, fake)
	mounted := true
	provider := func() ([]storage.MountEntry, error) {
		if mounted {
			return []storage.MountEntry{
				{ID: 10, Target: media, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"},
				{ID: 11, Target: downloads, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"},
			}, nil
		}
		return []storage.MountEntry{{ID: 1, Target: "/", Device: "0:1", Root: "/", FSType: "overlay", Source: "overlay"}}, nil
	}
	service.Storage = storage.NewWithIdentity(media, downloads, "", "", provider)
	torrent, hash := makeTestTorrent(t, "movie.mkv", 5)
	if _, err := service.Add(context.Background(), AddDownload{
		Hash: hash, Title: "Film", Year: 2016, Index: 0, Torrent: torrent,
	}); err != nil {
		t.Fatal(err)
	}
	mounted = false
	if err := service.Control(context.Background(), "stop", hash); err != nil {
		t.Fatalf("stop must remain available without storage: %v", err)
	}
	_, _, before := fake.snapshot()
	err := service.Control(context.Background(), "start", hash)
	var public *Error
	if !errors.As(err, &public) || public.Code != "DOWNLOADS_STORAGE_UNAVAILABLE" {
		t.Fatalf("expected storage unavailable on start, got %v", err)
	}
	_, _, after := fake.snapshot()
	count := func(methods []string) int {
		total := 0
		for _, method := range methods {
			if method == "torrent-start" {
				total++
			}
		}
		return total
	}
	if count(after) != count(before) {
		t.Fatalf("torrent-start was sent without mandatory storage: %v", after)
	}
}

func TestDismissMissingPreservesPendingAddBeforeLabelAssignment(t *testing.T) {
	fake := &lifecycleTransmission{loseAdd: true}
	service, db, downloads, _ := newLifecycleService(t, fake)
	torrent, hash := makeMultiTestTorrent(t, []string{"a.mkv", "b.mkv"}, []int{5, 7})
	tmdb := int64(42)
	input := AddDownload{Hash: hash, Title: "Film", Year: 2016, Index: 1, TMDB: &tmdb, Torrent: torrent}
	if _, err := service.Add(context.Background(), input); err == nil {
		t.Fatal("Add succeeded despite lost torrent-add response")
	}
	labels, files, _ := fake.state()
	if len(labels) != 0 || len(files) != 2 {
		t.Fatalf("expected unlabeled created torrent, labels=%v files=%+v", labels, files)
	}
	err := service.Control(context.Background(), "dismiss-missing", hash)
	var public *Error
	if !errors.As(err, &public) || public.Code != "DOWNLOAD_STILL_PRESENT" {
		t.Fatalf("dismiss-missing removed existing unlabeled torrent: %v", err)
	}
	assertPendingMultiVideo(t, db, downloads, hash, hash, true)
	fake.recoverRPC()
	if err := service.Control(context.Background(), "retry-import", hash); err != nil {
		t.Fatalf("pending add was not recoverable after dismiss: %v", err)
	}
	assertPendingMultiVideo(t, db, downloads, hash, hash, false)
	labels, files, _ = fake.state()
	if !slices.Contains(labels, "reelshelf") || len(files) != 2 || files[0].wanted || !files[1].wanted || files[1].name != "Film (2016).mkv" {
		t.Fatalf("selection lost after dismiss recovery: labels=%v files=%+v", labels, files)
	}
}

func TestControlStartBlockedWhenTorrentDirectoryOnNestedForeignMount(t *testing.T) {
	fake := &lifecycleTransmission{}
	service, _, downloads, media := newLifecycleService(t, fake)
	nested := filepath.Join(downloads, "Film (2016)")
	var nestedEnabled bool
	provider := func() ([]storage.MountEntry, error) {
		entries := []storage.MountEntry{
			{ID: 10, Target: media, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"},
			{ID: 11, Target: downloads, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"},
		}
		if nestedEnabled {
			entries = append(entries, storage.MountEntry{
				ID: 12, Target: nested, Device: "8:17", Root: "/", FSType: "ext4", Source: "/dev/sdb1",
			})
		}
		return entries, nil
	}
	service.Storage = storage.NewWithIdentity(media, downloads, "", "", provider)
	torrent, hash := makeTestTorrent(t, "movie.mkv", 5)
	if _, err := service.Add(context.Background(), AddDownload{
		Hash: hash, Title: "Film", Year: 2016, Index: 0, Torrent: torrent,
	}); err != nil {
		t.Fatal(err)
	}
	nestedEnabled = true
	_, _, before := fake.snapshot()
	err := service.Control(context.Background(), "start", hash)
	var public *Error
	if !errors.As(err, &public) || public.Code != "DOWNLOADS_STORAGE_MISMATCH" {
		t.Fatalf("expected nested mount rejection, got %v", err)
	}
	_, _, after := fake.snapshot()
	countStarts := func(methods []string) int {
		total := 0
		for _, method := range methods {
			if method == "torrent-start" {
				total++
			}
		}
		return total
	}
	if countStarts(after) != countStarts(before) {
		t.Fatalf("torrent-start sent when torrent directory is on foreign nested mount: before=%v after=%v", before, after)
	}
}

func TestDeleteChecksActualTorrentTreeBeforeTransmissionRemoval(t *testing.T) {
	for _, action := range []string{"delete-download", "delete-orphan"} {
		t.Run(action, func(t *testing.T) {
			fake := &lifecycleTransmission{}
			service, db, downloads, _ := newLifecycleService(t, fake)
			torrent, hash := makeTestTorrent(t, "movie.mkv", 5)
			if _, err := service.Add(context.Background(), AddDownload{
				Hash: hash, Title: "Film", Year: 2016, Index: 0, Torrent: torrent,
			}); err != nil {
				t.Fatal(err)
			}
			if action == "delete-orphan" {
				if _, err := db.Exec("DELETE FROM download_jobs WHERE hash = ?", hash); err != nil {
					t.Fatal(err)
				}
			}
			savePath := filepath.Join(downloads, "Film (2016)")
			nestedPath := filepath.Join(savePath, "extra")
			if err := os.Mkdir(nestedPath, 0755); err != nil {
				t.Fatal(err)
			}
			for _, mountPath := range []string{savePath, nestedPath} {
				service.Storage = storage.NewWithMountInfo("", downloads, func() ([]storage.MountEntry, error) {
					return []storage.MountEntry{
						{ID: 10, Target: downloads, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"},
						{ID: 11, Target: mountPath, Device: "8:17", Root: "/", FSType: "ext4", Source: "/dev/sdb1"},
					}, nil
				})
				before := fake.methodCount()
				err := service.Control(context.Background(), action, hash)
				var public *Error
				if !errors.As(err, &public) || public.Code != "DOWNLOADS_STORAGE_MISMATCH" {
					t.Fatalf("expected storage mismatch at %q, got %v", mountPath, err)
				}
				present, _, methods := fake.snapshot()
				if !present || slices.Contains(methods[before:], "torrent-remove") {
					t.Fatalf("torrent-remove sent for foreign mount %q: %v", mountPath, methods[before:])
				}
			}
		})
	}
}
