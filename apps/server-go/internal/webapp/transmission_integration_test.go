package webapp

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/fileguard"
	"reelshelf/server/internal/torrents"
)

// The real integration suite is opt-in. The accompanying script supplies a
// private Docker network, a fresh shared volume and two disposable RPC peers.
func TestStage8CRealTransmission(t *testing.T) {
	root := os.Getenv("REELSHELF_STAGE8C_ROOT")
	if root == "" {
		t.Skip("run scripts/check-transmission-integration.sh for isolated real RPC")
	}
	seedURL, leechURL := os.Getenv("REELSHELF_STAGE8C_SEED"), os.Getenv("REELSHELF_STAGE8C_LEECH")
	if root != "/stage8c" || seedURL != "http://seed:9091/transmission/rpc" || leechURL != "http://leech:9091/transmission/rpc" {
		t.Fatal("integration requires the isolated test network and volume")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	seed := downloads.NewClient(stage8CRPCOptions(seedURL))
	leech := downloads.NewClient(stage8CRPCOptions(leechURL))
	stage8CWait(t, "seed RPC ready", 30*time.Second, func() bool {
		snapshot, err := seed.ReadSafetySnapshot(ctx)
		return err == nil && snapshot.IncompleteDirKnown && !snapshot.IncompleteDirEnabled && len(snapshot.Torrents) == 0
	})
	stage8CWait(t, "leech RPC ready", 30*time.Second, func() bool {
		snapshot, err := leech.ReadSafetySnapshot(ctx)
		return err == nil && snapshot.IncompleteDirKnown && !snapshot.IncompleteDirEnabled && len(snapshot.Torrents) == 0
	})
	stage8CTracker(t)
	work, err := os.MkdirTemp(root, "workflow-")
	if err != nil {
		t.Fatal(err)
	}
	seedRoot, downloadsRoot, mediaRoot := filepath.Join(work, "seed"), filepath.Join(work, "downloads"), filepath.Join(work, "media")
	for _, path := range []string{seedRoot, downloadsRoot, mediaRoot} {
		if err = os.Mkdir(path, 0775); err != nil {
			t.Fatal(err)
		}
	}
	// A switchable HTTP proxy forwards to the real daemon. It lets us exercise
	// loss of RPC without touching any other Transmission instance.
	downstream, err := url.Parse(leechURL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(downstream)
	originalDirector := proxy.Director
	proxy.Director = func(r *http.Request) { originalDirector(r); r.URL.Path = downstream.Path; r.Host = downstream.Host }
	var offline atomic.Bool
	rpc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if offline.Load() {
			http.Error(w, "fixture RPC unavailable", http.StatusServiceUnavailable)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	defer rpc.Close()
	config := Config{SessionTTL: 3600, Assets: work, Transmission: stage8CRPCOptions(rpc.URL)}
	dbPath := filepath.Join(work, "reelshelf.sqlite")
	db, err := OpenDatabase(dbPath, "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	server, err := New(config, db)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	app := &settingsTestApp{t: t, app: server, db: db, root: work, media: mediaRoot, downloads: downloadsRoot, revision: 1}
	defer func() { app.app.Stop(); app.app.Drain(); app.db.Close() }()
	setup := httptest.NewRecorder()
	app.app.ServeHTTP(setup, httptest.NewRequest(http.MethodPost, "/api/auth/setup", strings.NewReader(fmt.Sprintf(`{"username":"admin","password":"integration-password","setupSecret":%q}`, testSetupSecret(t, db)))))
	if setup.Code != http.StatusOK {
		t.Fatalf("auth setup: %d %s", setup.Code, setup.Body.String())
	}
	var auth struct {
		CSRF string `json:"csrfToken"`
	}
	if err = json.Unmarshal(setup.Body.Bytes(), &auth); err != nil {
		t.Fatal(err)
	}
	app.cookie, app.csrf = setup.Result().Cookies()[0], auth.CSRF
	app.putPath(true, mediaRoot, http.StatusOK)
	app.putPath(false, downloadsRoot, http.StatusOK)
	// The last selected piece overlaps the unselected file.
	manualContent := append(bytes.Repeat([]byte("manual-film-8c!x"), 4096), 42)
	otherContent := bytes.Repeat([]byte("ignored-file-8c!"), 4096)
	manual := stage8CMakeTorrent(t, "manual-release", [][]byte{manualContent, otherContent}, []string{"film.mkv", "ignored.mkv"})
	stage8CSeed(t, ctx, seed, seedRoot, manual)
	task := stage8CAdd(t, app, manual, false, []int{0}, "manual comment")
	stage8CWait(t, "real multifile download", 60*time.Second, func() bool {
		snapshot, e := leech.ReadSafetySnapshot(ctx)
		if e != nil {
			return false
		}
		for _, remote := range snapshot.Torrents {
			if remote.Hash == manual.hash {
				return fileguard.TorrentCompleteness(remote) == fileguard.CompletenessConfirmedComplete && len(remote.Files) == 2 && remote.Files[0].Wanted && !remote.Files[1].Wanted
			}
		}
		return false
	})
	source := filepath.Join(task.Directory, manual.name, "film.mkv")
	stage8CEqualFile(t, source, manualContent)
	if err = app.app.downloaded.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	id := stage8CFileID(t, app, source)
	part := filepath.Join(task.Directory, manual.name, "ignored.mkv.part")
	if _, err = os.Stat(part); err != nil {
		t.Fatalf("expected boundary piece .part file: %v", err)
	}
	partID := stage8CFileID(t, app, part)
	app.downloadedRequest(t, http.MethodPost, fmt.Sprintf("/api/downloaded-files/%d/trash-preview", partID), "", true, true, http.StatusConflict)
	choice := `{"mode":"manual","originalTitle":"Manual Film","releaseYear":2016}`
	previewImport(t, app, id, choice, http.StatusConflict)
	stage8CRemove(t, app, task.ID, "keep_files")
	stage8CEqualFile(t, source, manualContent)
	// Transmission may retain the boundary file or remove it when releasing the task.
	if _, err = os.Stat(part); err == nil {
		stage8CConfirmOperation(t, app, partID, "trash", stage8COperationPreview(t, app, partID, "trash"))
		stage8CConfirmOperation(t, app, partID, "delete", stage8COperationPreview(t, app, partID, "delete"))
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err = app.app.downloaded.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	state, err := app.app.downloaded.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range state.Files {
		if file.ID == partID {
			t.Fatalf("removed part still listed: %+v", file)
		}
	}
	id = stage8CFileID(t, app, source)
	// The file cannot be acted on if the live daemon cannot be queried.
	offline.Store(true)
	previewImport(t, app, id, choice, http.StatusConflict)
	stage8CEqualFile(t, source, manualContent)
	offline.Store(false)
	preview := previewImport(t, app, id, choice, http.StatusOK)
	if preview["requiresCompletenessConfirmation"] != false || preview["source"].(map[string]any)["comment"] != "manual comment" {
		t.Fatalf("release lost confirmed provenance: %v", preview)
	}
	t.Log("real transfer, selected files, protection during RPC loss, manual release and provenance verified")
	// Restart ReelShelf before importing a released file; the old session and
	// stable file ID continue to work after reopening SQLite.
	app.app.Stop()
	app.app.Drain()
	if err = app.db.Close(); err != nil {
		t.Fatal(err)
	}
	app.db, err = OpenDatabase(dbPath, "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	app.app, err = New(config, app.db)
	if err != nil {
		t.Fatal(err)
	}
	app.downloadedRequest(t, http.MethodGet, "/api/settings", "", true, false, http.StatusOK)
	if resumedID := stage8CFileID(t, app, source); resumedID != id {
		t.Fatal("downloaded file ID changed after restart")
	}
	job := stage8CImport(t, app, id, choice, false)
	stage8CEqualFile(t, filepath.Join(mediaRoot, job), manualContent)
	if _, err = os.Stat(source); !os.IsNotExist(err) {
		t.Fatalf("source still present: %v", err)
	}
	stage8CWait(t, "empty released task directory cleanup", 5*time.Second, func() bool {
		_, err := os.Stat(task.Directory)
		return os.IsNotExist(err)
	})
	t.Log("restart, asynchronous import and source/target integrity verified")

	autoContent := bytes.Repeat([]byte("automatic-film!x"), 4096)
	auto := stage8CMakeTorrent(t, "auto.mkv", [][]byte{autoContent}, nil)
	stage8CSeed(t, ctx, seed, seedRoot, auto)
	automatic := stage8CAdd(t, app, auto, true, []int{0}, "automatic comment")
	stage8CWait(t, "automatic release", 60*time.Second, func() bool {
		var state string
		return app.db.QueryRow(`SELECT operation_state FROM torrent_tasks WHERE id=?`, automatic.ID).Scan(&state) == nil && state == "removed"
	})
	autoSource := filepath.Join(automatic.Directory, auto.name)
	stage8CEqualFile(t, autoSource, autoContent)
	stage8CWait(t, "automatic release scan", 10*time.Second, func() bool {
		relative, _ := filepath.Rel(downloadsRoot, autoSource)
		var count int
		return app.db.QueryRow(`SELECT count(*) FROM downloaded_files WHERE relative_path=? AND completeness_state='confirmed_complete'`, filepath.ToSlash(relative)).Scan(&count) == nil && count == 1
	})
	autoID := stage8CFileID(t, app, autoSource)
	autoJob := stage8CImport(t, app, autoID, `{"mode":"manual","originalTitle":"Auto Film","releaseYear":2021}`, false)
	stage8CEqualFile(t, filepath.Join(mediaRoot, autoJob), autoContent)
	t.Log("automatic release, independent import and content verified")

	// Complete a real task and remove its owned files permanently. An unrelated
	// file outside its task directory must remain unchanged.
	rejectContent := bytes.Repeat([]byte("discard-film-8c!"), 4096)
	rejected := stage8CMakeTorrent(t, "discard.mkv", [][]byte{rejectContent}, nil)
	stage8CSeed(t, ctx, seed, seedRoot, rejected)
	rejectedTask := stage8CAdd(t, app, rejected, false, []int{0}, "")
	stage8CWait(t, "discard download", 60*time.Second, func() bool {
		snapshot, e := leech.ReadSafetySnapshot(ctx)
		if e != nil {
			return false
		}
		for _, remote := range snapshot.Torrents {
			if remote.Hash == rejected.hash {
				return fileguard.TorrentCompleteness(remote) == fileguard.CompletenessConfirmedComplete
			}
		}
		return false
	})
	discardSource := filepath.Join(rejectedTask.Directory, rejected.name)
	stage8CEqualFile(t, discardSource, rejectContent)
	unrelated := filepath.Join(downloadsRoot, "manual.txt")
	if err = os.WriteFile(unrelated, []byte("preserve"), 0644); err != nil {
		t.Fatal(err)
	}
	stage8CRemove(t, app, rejectedTask.ID, "delete_files")
	if _, err = os.Stat(rejectedTask.Directory); !os.IsNotExist(err) {
		t.Fatalf("owned task directory remains: %v", err)
	}
	stage8CEqualFile(t, unrelated, []byte("preserve"))
	snapshot, err := leech.ReadSafetySnapshot(ctx)
	if err != nil || len(snapshot.Torrents) != 0 {
		t.Fatalf("expected empty real queue: %+v %v", snapshot, err)
	}
	t.Log("permanent removal of owned task files and empty real torrent queue verified")
	stage8CPartialRemoval(t, ctx, app, leech)
	stage8CBatchAndMissingRoot(t, app)

}

func stage8CPartialRemoval(t *testing.T, ctx context.Context, app *settingsTestApp, leech *downloads.Client) {
	t.Helper()
	meta := stage8CMakeTorrent(t, "partial.mkv", [][]byte{bytes.Repeat([]byte("unavailable fixture"), 4096)}, nil)
	task := stage8CAdd(t, app, meta, false, []int{0}, "wrong task")
	app.downloadedRequest(t, http.MethodPost, fmt.Sprintf("/api/torrents/%d/control", task.ID), fmt.Sprintf(`{"revision":%d,"action":"stop"}`, task.Revision), true, true, http.StatusOK)
	stage8CWait(t, "stop of incomplete torrent", 10*time.Second, func() bool {
		snapshot, err := leech.ReadSafetySnapshot(ctx)
		if err != nil {
			return false
		}
		for _, remote := range snapshot.Torrents {
			if remote.Hash == meta.hash {
				return remote.Status == 0
			}
		}
		return false
	})
	// Model the bytes already on disk after an interrupted transfer. There is
	// no seed for this task, so Transmission cannot complete it in the test.
	partial := filepath.Join(task.Directory, meta.name+".part")
	if err := os.WriteFile(partial, []byte("partial bytes"), 0644); err != nil {
		t.Fatal(err)
	}
	stage8CRemove(t, app, task.ID, "delete_files")
	if _, err := os.Stat(task.Directory); !os.IsNotExist(err) {
		t.Fatalf("partial task directory remains: %v", err)
	}
	snapshot, err := leech.ReadSafetySnapshot(ctx)
	if err != nil || len(snapshot.Torrents) != 0 {
		t.Fatalf("partial task still in RPC: %+v %v", snapshot, err)
	}
	t.Log("real stopped incomplete task with a partial file removed safely")
}

func stage8CBatchAndMissingRoot(t *testing.T, app *settingsTestApp) {
	t.Helper()
	first := filepath.Join(app.downloads, "batch-a.mkv")
	second := filepath.Join(app.downloads, "batch-b.mkv")
	trashA := filepath.Join(app.downloads, "trash-a.mkv")
	trashB := filepath.Join(app.downloads, "trash-b.mkv")
	for path, content := range map[string]string{first: "alpha", second: "beta", trashA: "trash alpha", trashB: "trash beta"} {
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.app.downloaded.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	firstID, secondID := stage8CFileID(t, app, first), stage8CFileID(t, app, second)
	firstChoice := `{"mode":"manual","originalTitle":"Batch Alpha","releaseYear":2020}`
	secondChoice := `{"mode":"manual","originalTitle":"Batch Beta","releaseYear":2021}`
	firstPreview := previewImport(t, app, firstID, firstChoice, http.StatusOK)
	secondPreview := previewImport(t, app, secondID, secondChoice, http.StatusOK)
	// Same independent preview/submission calls used by the bounded UI queue.
	firstJob := stage8CEnqueue(t, app, firstID, firstChoice, firstPreview, true)
	secondJob := stage8CEnqueue(t, app, secondID, secondChoice, secondPreview, true)
	for i, jobID := range []int64{firstJob, secondJob} {
		job := waitImport(t, app.app, jobID)
		stage8CEqualFile(t, filepath.Join(app.media, job.TargetPath), []byte([]string{"alpha", "beta"}[i]))
	}
	for _, source := range []string{first, second} {
		if _, err := os.Stat(source); !os.IsNotExist(err) {
			t.Fatalf("batch source remains: %s %v", source, err)
		}
	}
	// Rename only the isolated test root to emulate loss of its mount path.
	// The production filesystem and mount table are not touched.
	trashAID := stage8CFileID(t, app, trashA)
	lostRoot := app.downloads + "-offline"
	if err := os.Rename(app.downloads, lostRoot); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := os.Stat(lostRoot); err == nil {
			_ = os.Rename(lostRoot, app.downloads)
		}
	}()
	app.downloadedRequest(t, http.MethodPost, fmt.Sprintf("/api/downloaded-files/%d/trash-preview", trashAID), "", true, true, http.StatusServiceUnavailable)
	stage8CEqualFile(t, filepath.Join(lostRoot, filepath.Base(trashA)), []byte("trash alpha"))
	if err := os.Rename(lostRoot, app.downloads); err != nil {
		t.Fatal(err)
	}
	if err := app.app.downloaded.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	if stage8CFileID(t, app, trashA) != trashAID {
		t.Fatal("file identity changed after storage recovery")
	}
	trashBID := stage8CFileID(t, app, trashB)
	aPreview := stage8COperationPreview(t, app, trashAID, "trash")
	bPreview := stage8COperationPreview(t, app, trashBID, "trash")
	stage8CConfirmOperation(t, app, trashAID, "trash", aPreview)
	stage8CConfirmOperation(t, app, trashBID, "trash", bPreview)
	stage8CEqualFile(t, filepath.Join(app.downloads, aPreview["targetPath"].(string)), []byte("trash alpha"))
	stage8CEqualFile(t, filepath.Join(app.downloads, bPreview["targetPath"].(string)), []byte("trash beta"))
	stage8CConfirmOperation(t, app, trashAID, "restore", stage8COperationPreview(t, app, trashAID, "restore"))
	stage8CEqualFile(t, trashA, []byte("trash alpha"))
	stage8CConfirmOperation(t, app, trashAID, "trash", stage8COperationPreview(t, app, trashAID, "trash"))
	aDelete := stage8COperationPreview(t, app, trashAID, "delete")
	bDelete := stage8COperationPreview(t, app, trashBID, "delete")
	stage8CConfirmOperation(t, app, trashAID, "delete", aDelete)
	stage8CConfirmOperation(t, app, trashBID, "delete", bDelete)
	for _, preview := range []map[string]any{aDelete, bDelete} {
		if _, err := os.Stat(filepath.Join(app.downloads, preview["sourcePath"].(string))); !os.IsNotExist(err) {
			t.Fatalf("deleted trash file remains: %v", err)
		}
	}
	t.Log("two queued imports, root loss/recovery, confirmed trash, restore and permanent deletion verified")
}

func stage8COperationPreview(t *testing.T, app *settingsTestApp, id int64, operation string) map[string]any {
	t.Helper()
	return app.downloadedRequest(t, http.MethodPost, fmt.Sprintf("/api/downloaded-files/%d/%s-preview", id, operation), "", true, true, http.StatusOK)
}
func stage8CConfirmOperation(t *testing.T, app *settingsTestApp, id int64, operation string, preview map[string]any) {
	t.Helper()
	body := fmt.Sprintf(`{"expectedVersion":%.0f,"fileIdentity":%q,"rootIdentity":%q}`, preview["expectedVersion"], preview["fileIdentity"], preview["rootIdentity"])
	app.downloadedRequest(t, http.MethodPost, fmt.Sprintf("/api/downloaded-files/%d/%s", id, operation), body, true, true, http.StatusOK)
}

func stage8CRPCOptions(address string) downloads.Options {
	return downloads.Options{BaseURL: address, Username: "integration", Password: "integration-only", TimeoutMs: 2000}
}

func stage8CWait(t *testing.T, what string, timeout time.Duration, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func stage8CTracker(t *testing.T) {
	t.Helper()
	addresses, err := net.LookupIP("seed")
	if err != nil {
		t.Fatal(err)
	}
	var ip net.IP
	for _, addr := range addresses {
		if addr.To4() != nil {
			ip = addr.To4()
			break
		}
	}
	if ip == nil {
		t.Fatal("seed IPv4 address unavailable")
	}
	peer := make([]byte, 6)
	copy(peer, ip)
	binary.BigEndian.PutUint16(peer[4:], 51413)
	listener, err := net.Listen("tcp", ":18080")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = fmt.Fprintf(w, "d8:intervali2e5:peers6:%se", peer)
	}), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
}

type stage8CMetainfo struct {
	name, hash string
	raw        []byte
	contents   [][]byte
	names      []string
}

func stage8CMakeTorrent(t *testing.T, name string, contents [][]byte, names []string) stage8CMetainfo {
	t.Helper()
	const pieceLength = 16384
	bstr := func(s string) string { return fmt.Sprintf("%d:%s", len(s), s) }
	all := bytes.Join(contents, nil)
	var pieces bytes.Buffer
	for start := 0; start < len(all); start += pieceLength {
		sum := sha1.Sum(all[start:min(start+pieceLength, len(all))])
		pieces.Write(sum[:])
	}
	info := "d"
	if len(names) == 0 {
		info += fmt.Sprintf("6:lengthi%de", len(all))
	} else {
		info += "5:filesl"
		for i, file := range names {
			info += fmt.Sprintf("d6:lengthi%de4:pathl%see", len(contents[i]), bstr(file))
		}
		info += "e"
	}
	info += "4:name" + bstr(name) + fmt.Sprintf("12:piece lengthi%de6:pieces", pieceLength) + bstr(pieces.String()) + "e"
	raw := []byte("d8:announce" + bstr("http://checks:18080/announce") + "4:info" + info + "e")
	preview, err := downloads.ParseTorrent(raw)
	if err != nil {
		t.Fatal(err)
	}
	return stage8CMetainfo{name: name, hash: preview.Hash, raw: raw, contents: contents, names: names}
}
func stage8CSeed(t *testing.T, ctx context.Context, seed *downloads.Client, root string, meta stage8CMetainfo) {
	t.Helper()
	for i, content := range meta.contents {
		path := filepath.Join(root, meta.name)
		if len(meta.names) > 0 {
			path = filepath.Join(path, meta.names[i])
		}
		if err := os.MkdirAll(filepath.Dir(path), 0775); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := seed.AddTaskPaused(ctx, root, meta.raw); err != nil {
		t.Fatal(err)
	}
	var id int64
	stage8CWait(t, "seed task present", 10*time.Second, func() bool {
		snapshot, err := seed.ReadSafetySnapshot(ctx)
		if err != nil {
			return false
		}
		for _, task := range snapshot.Torrents {
			if task.Hash == meta.hash {
				id = task.RPCID
				return true
			}
		}
		return false
	})
	if err := seed.ActionTask(ctx, id, "verify"); err != nil {
		t.Fatal(err)
	}
	stage8CWait(t, "seed verified", 20*time.Second, func() bool {
		snapshot, err := seed.ReadSafetySnapshot(ctx)
		if err != nil {
			return false
		}
		for _, task := range snapshot.Torrents {
			if task.Hash == meta.hash {
				return fileguard.TorrentCompleteness(task) == fileguard.CompletenessConfirmedComplete
			}
		}
		return false
	})
	if err := seed.ActionTask(ctx, id, "start"); err != nil {
		t.Fatal(err)
	}
}
func stage8CAdd(t *testing.T, app *settingsTestApp, meta stage8CMetainfo, auto bool, selected []int, comment string) torrents.Task {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("torrent", "fixture.torrent")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(meta.raw); err != nil {
		t.Fatal(err)
	}
	indices, _ := json.Marshal(selected)
	for key, value := range map[string]string{"infoHash": meta.hash, "selectedFileIndices": string(indices), "comment": comment, "autoRemoveAfterComplete": fmt.Sprint(auto)} {
		if err = writer.WriteField(key, value); err != nil {
			t.Fatal(err)
		}
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/torrents", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.AddCookie(app.cookie)
	req.Header.Set("X-CSRF-Token", app.csrf)
	response := httptest.NewRecorder()
	app.app.ServeHTTP(response, req)
	if response.Code != http.StatusOK {
		t.Fatalf("real torrent add: %d %s", response.Code, response.Body.String())
	}
	var task torrents.Task
	if err = json.Unmarshal(response.Body.Bytes(), &task); err != nil {
		t.Fatal(err)
	}
	return task
}
func stage8CRemove(t *testing.T, app *settingsTestApp, id int64, mode string) {
	t.Helper()
	route := fmt.Sprintf("/api/torrents/%d", id)
	preview := app.downloadedRequest(t, http.MethodGet, route+"/remove-preview", "", true, false, http.StatusOK)
	body := fmt.Sprintf(`{"revision":%.0f,"mode":%q,"token":%q}`, preview["revision"], mode, preview["token"])
	app.downloadedRequest(t, http.MethodPost, route+"/remove", body, true, true, http.StatusOK)
}
func stage8CFileID(t *testing.T, app *settingsTestApp, absolute string) int64 {
	t.Helper()
	relative, err := filepath.Rel(app.downloads, absolute)
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	if err = app.db.QueryRow(`SELECT id FROM downloaded_files WHERE relative_path=? AND trashed_at IS NULL`, filepath.ToSlash(relative)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}
func stage8CImport(t *testing.T, app *settingsTestApp, id int64, choice string, confirm bool) string {
	t.Helper()
	preview := previewImport(t, app, id, choice, http.StatusOK)
	job := waitImport(t, app.app, stage8CEnqueue(t, app, id, choice, preview, confirm))
	return job.TargetPath
}
func stage8CEnqueue(t *testing.T, app *settingsTestApp, id int64, choice string, preview map[string]any, confirm bool) int64 {
	t.Helper()
	body := fmt.Sprintf(`{"selection":%s,"token":%q,"confirmCompleteness":%t}`, choice, preview["token"], confirm)
	answer := app.downloadedRequest(t, http.MethodPost, fmt.Sprintf("/api/downloaded-files/%d/import", id), body, true, true, http.StatusAccepted)
	return int64(answer["id"].(float64))
}
func stage8CEqualFile(t *testing.T, path string, want []byte) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, want) {
		t.Fatalf("content mismatch %s: %d/%d bytes, %v", path, len(data), len(want), err)
	}
}
