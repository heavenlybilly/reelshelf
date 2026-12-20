package webapp

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"reelshelf/server/internal/library"
	"reelshelf/server/internal/storage"
)

func TestReadinessAndSettingsReflectMandatoryMountState(t *testing.T) {
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(root, "media")
	downloads := filepath.Join(root, "downloads")
	for _, directory := range []string{media, downloads} {
		if err := os.Mkdir(directory, 0755); err != nil {
			t.Fatal(err)
		}
	}
	db, err := OpenDatabase(filepath.Join(root, "mounts.sqlite"), "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE app_settings SET media_path = ?, downloads_path = ? WHERE id = 1`,
		media, downloads); err != nil {
		t.Fatal(err)
	}
	var mu sync.RWMutex
	mounted := true
	provider := func() ([]storage.MountEntry, error) {
		mu.RLock()
		defer mu.RUnlock()
		if !mounted {
			return []storage.MountEntry{{Target: "/"}}, nil
		}
		return []storage.MountEntry{{Target: root}}, nil
	}
	app, err := New(Config{
		SessionTTL: 3600, Assets: root,
		MediaMount: root, DownloadsMount: root, MountInfo: provider,
	}, db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { app.Stop(); app.Drain() }()

	readiness := func(want int) map[string]any {
		t.Helper()
		recorder := httptest.NewRecorder()
		app.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/health/ready", nil))
		if recorder.Code != want {
			t.Fatalf("readiness: got %d want %d: %s", recorder.Code, want, recorder.Body.String())
		}
		var result map[string]any
		if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	result := readiness(http.StatusOK)
	if result["media"].(map[string]any)["status"] != "ok" || result["downloads"].(map[string]any)["status"] != "ok" {
		t.Fatalf("unexpected readiness: %v", result)
	}
	settings, err := app.readSettings()
	if err != nil || settings.MediaStorage == nil || settings.MediaStorage.Status != "ok" {
		t.Fatalf("settings storage state: %+v, %v", settings, err)
	}

	mu.Lock()
	mounted = false
	mu.Unlock()
	result = readiness(http.StatusServiceUnavailable)
	if result["media"].(map[string]any)["code"] != "MEDIA_STORAGE_UNAVAILABLE" ||
		result["downloads"].(map[string]any)["code"] != "DOWNLOADS_STORAGE_UNAVAILABLE" {
		t.Fatalf("missing mount not reflected: %v", result)
	}
	settings, err = app.readSettings()
	if err != nil || settings.MediaStorage == nil || settings.MediaStorage.Status != "error" ||
		settings.DownloadsStorage == nil || settings.DownloadsStorage.Status != "error" {
		t.Fatalf("settings error state: %+v, %v", settings, err)
	}

	mu.Lock()
	mounted = true
	mu.Unlock()
	result = readiness(http.StatusOK)
	if result["status"] != "ready" {
		t.Fatalf("readiness did not recover: %v", result)
	}
	if _, err := app.resolveDirectory(media, true); err != nil {
		t.Fatalf("media directory rejected after recovery: %v", err)
	}
	mu.Lock()
	mounted = false
	mu.Unlock()
	if _, err := app.resolveDirectory(media, true); err == nil {
		t.Fatal("media path accepted while mount is missing")
	}
}

func TestSettingsAPIRejectsPathOutsideMandatoryMount(t *testing.T) {
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	mount := filepath.Join(root, "mount")
	media := filepath.Join(mount, "media")
	outside := filepath.Join(root, "local")
	for _, directory := range []string{media, outside} {
		if err := os.MkdirAll(directory, 0755); err != nil {
			t.Fatal(err)
		}
	}
	db, err := OpenDatabase(filepath.Join(root, "mount-settings.sqlite"), "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app, err := New(Config{
		SessionTTL: 3600, Assets: root, MediaMount: mount,
		MountInfo: func() ([]storage.MountEntry, error) {
			return []storage.MountEntry{{Target: mount}}, nil
		},
	}, db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { app.Stop(); app.Drain() }()
	setupSecret := testSetupSecret(t, db)
	setup := httptest.NewRecorder()
	app.ServeHTTP(setup, httptest.NewRequest(http.MethodPost, "/api/auth/setup",
		strings.NewReader(`{"username":"admin","password":"testing-password","setupSecret":"`+setupSecret+`"}`)))
	if setup.Code != 200 {
		t.Fatalf("setup: %d %s", setup.Code, setup.Body.String())
	}
	cookie := setup.Result().Cookies()[0]
	var state struct {
		CSRF string `json:"csrfToken"`
	}
	if err := json.Unmarshal(setup.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	put := func(path string, want int) {
		t.Helper()
		body, _ := json.Marshal(object{"mediaPath": path, "revision": 1})
		request := httptest.NewRequest(http.MethodPut, "/api/settings/media-path", strings.NewReader(string(body)))
		request.AddCookie(cookie)
		request.Header.Set("X-CSRF-Token", state.CSRF)
		recorder := httptest.NewRecorder()
		app.ServeHTTP(recorder, request)
		if recorder.Code != want {
			t.Fatalf("PUT media %s: got %d want %d: %s", path, recorder.Code, want, recorder.Body.String())
		}
	}
	put(media, http.StatusOK)
	put(outside, http.StatusConflict)
}

func TestMountIdentityPersistsAcrossRestartAndRejectsDifferentDisk(t *testing.T) {
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(root, "media")
	downloads := filepath.Join(root, "downloads")
	if err := os.Mkdir(media, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(downloads, 0755); err != nil {
		t.Fatal(err)
	}
	db, err := OpenDatabase(filepath.Join(root, "identity.sqlite"), "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE app_settings SET media_path = ?, downloads_path = ? WHERE id = 1`,
		media, downloads); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	entries := []storage.MountEntry{{ID: 10, Target: root, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"}}
	provider := func() ([]storage.MountEntry, error) {
		mu.Lock()
		defer mu.Unlock()
		return append([]storage.MountEntry(nil), entries...), nil
	}
	setEntries := func(device, source string, id int) {
		mu.Lock()
		entries = []storage.MountEntry{{ID: id, Target: root, Device: device, Root: "/", FSType: "ext4", Source: source}}
		mu.Unlock()
	}
	config := Config{
		SessionTTL: 3600, Assets: root,
		MediaMount: root, DownloadsMount: root, MountInfo: provider,
	}
	app, err := New(config, db)
	if err != nil {
		t.Fatal(err)
	}
	readiness := func(app *Server, want int) map[string]any {
		t.Helper()
		recorder := httptest.NewRecorder()
		app.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/health/ready", nil))
		if recorder.Code != want {
			t.Fatalf("readiness: got %d want %d: %s", recorder.Code, want, recorder.Body.String())
		}
		var result map[string]any
		if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	if result := readiness(app, http.StatusOK); result["status"] != "ready" {
		t.Fatalf("initial readiness: %v", result)
	}
	var mediaIdentity, downloadsIdentity sql.NullString
	if err := db.QueryRow(`SELECT media_mount_identity, downloads_mount_identity FROM app_settings WHERE id = 1`).
		Scan(&mediaIdentity, &downloadsIdentity); err != nil || !mediaIdentity.Valid || !downloadsIdentity.Valid {
		t.Fatalf("identity not persisted: %v %v %v", mediaIdentity, downloadsIdentity, err)
	}

	setEntries("8:17", "/dev/sdb1", 11)
	result := readiness(app, http.StatusServiceUnavailable)
	if result["media"].(map[string]any)["code"] != "MEDIA_STORAGE_MISMATCH" ||
		result["downloads"].(map[string]any)["code"] != "DOWNLOADS_STORAGE_MISMATCH" {
		t.Fatalf("different disk not reflected: %v", result)
	}
	if _, err := app.resolveDirectory(media, true); err == nil {
		t.Fatal("file operation plan accepted different disk")
	}
	if _, err := app.library.Execute("start-scan", 0, library.MovieInput{}); err == nil {
		t.Fatal("scan started on different disk")
	}
	app.Stop()
	app.Drain()

	restarted, err := New(config, db)
	if err != nil {
		t.Fatal(err)
	}
	result = readiness(restarted, http.StatusServiceUnavailable)
	if result["media"].(map[string]any)["code"] != "MEDIA_STORAGE_MISMATCH" {
		t.Fatalf("restarted server accepted different disk: %v", result)
	}
	// Возврат правильного диска с новым mount ID должен восстановить работу.
	setEntries("8:1", "/dev/sda1", 200)
	result = readiness(restarted, http.StatusOK)
	if result["status"] != "ready" {
		t.Fatalf("correct disk return did not recover: %v", result)
	}
	restarted.Stop()
	restarted.Drain()
}

func TestNestedMountOverMediaDirectoryBlocksReadiness(t *testing.T) {
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(root, "media")
	if err := os.Mkdir(media, 0755); err != nil {
		t.Fatal(err)
	}
	db, err := OpenDatabase(filepath.Join(root, "nested.sqlite"), "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE app_settings SET media_path = ? WHERE id = 1`, media); err != nil {
		t.Fatal(err)
	}
	provider := func() ([]storage.MountEntry, error) {
		return []storage.MountEntry{
			{ID: 10, Target: root, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"},
			{ID: 11, Target: media, Device: "8:17", Root: "/", FSType: "ext4", Source: "/dev/sdb1"},
		}, nil
	}
	app, err := New(Config{SessionTTL: 3600, Assets: root, MediaMount: root, MountInfo: provider}, db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { app.Stop(); app.Drain() }()
	recorder := httptest.NewRecorder()
	app.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/health/ready", nil))
	if recorder.Code != http.StatusServiceUnavailable || !strings.Contains(recorder.Body.String(), "MEDIA_STORAGE_MISMATCH") {
		t.Fatalf("nested mount accepted: %d %s", recorder.Code, recorder.Body.String())
	}
}
