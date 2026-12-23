package webapp

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reelshelf/server/internal/storage"
)

type settingsTestApp struct {
	t                *testing.T
	app              *Server
	db               *sql.DB
	root             string
	media, downloads string
	cookie           *http.Cookie
	csrf             string
	revision         int
}

func newSettingsTestApp(t *testing.T, configure func(*Config, *sql.DB)) *settingsTestApp {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(root, "media")
	downloads := filepath.Join(root, "downloads")
	for _, dir := range []string{media, downloads} {
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	db, err := OpenDatabase(filepath.Join(root, "settings.sqlite"), "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	config := Config{SessionTTL: 3600, Assets: root}
	if configure != nil {
		configure(&config, db)
	}
	app, err := New(config, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Stop(); app.Drain() })
	setupSecret := testSetupSecret(t, db)
	setup := httptest.NewRecorder()
	app.ServeHTTP(setup, httptest.NewRequest(http.MethodPost, "/api/auth/setup",
		strings.NewReader(`{"username":"admin","password":"testing-password","setupSecret":"`+setupSecret+`"}`)))
	if setup.Code != http.StatusOK {
		t.Fatalf("auth setup: %d %s", setup.Code, setup.Body.String())
	}
	var auth struct {
		CSRF string `json:"csrfToken"`
	}
	if err := json.Unmarshal(setup.Body.Bytes(), &auth); err != nil {
		t.Fatal(err)
	}
	return &settingsTestApp{t: t, app: app, db: db, root: root, media: media, downloads: downloads,
		cookie: setup.Result().Cookies()[0], csrf: auth.CSRF, revision: 1}
}

func (a *settingsTestApp) putPath(media bool, path string, want int) map[string]any {
	a.t.Helper()
	body := map[string]any{"revision": a.revision}
	route := "/api/settings/downloads-path"
	if media {
		body["mediaPath"] = path
		route = "/api/settings/media-path"
	} else {
		body["downloadsPath"] = path
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		a.t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPut, route, strings.NewReader(string(encoded)))
	request.AddCookie(a.cookie)
	request.Header.Set("X-CSRF-Token", a.csrf)
	recorder := httptest.NewRecorder()
	a.app.ServeHTTP(recorder, request)
	if recorder.Code != want {
		a.t.Fatalf("PUT %s %q: got %d want %d: %s", route, path, recorder.Code, want, recorder.Body.String())
	}
	var result map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		a.t.Fatal(err)
	}
	if want == http.StatusOK {
		a.revision++
	}
	return result
}

func (a *settingsTestApp) insertMediaFile(trashed bool) {
	a.t.Helper()
	now := int64(1000)
	if trashed {
		_, err := a.db.Exec(`INSERT INTO media_files
			(relative_path, display_name, original_file_name, extension, structure_status,
			size_bytes, modified_at, original_relative_path, trash_relative_path, trashed_at,
			discovered_at, last_seen_at)
			VALUES ('.reelshelf-trash/1-1/Film (2016).mkv', 'Film', 'Film (2016).mkv', '.mkv',
			'valid', 5, ?, 'Film (2016)/Film (2016).mkv', '.reelshelf-trash/1-1/Film (2016).mkv', ?, ?, ?)`,
			now, now, now, now)
		if err != nil {
			a.t.Fatal(err)
		}
		return
	}
	_, err := a.db.Exec(`INSERT INTO media_files
		(relative_path, display_name, original_file_name, extension, structure_status,
		size_bytes, modified_at, discovered_at, last_seen_at)
		VALUES ('Film (2016)/Film (2016).mkv', 'Film', 'Film (2016).mkv', '.mkv',
		'valid', 5, ?, ?, ?)`, now, now, now)
	if err != nil {
		a.t.Fatal(err)
	}
}

func (a *settingsTestApp) insertJob(hash, status string) {
	a.t.Helper()
	_, err := a.db.Exec(`INSERT INTO legacy_download_jobs
		(hash, original_title, release_year, selected_file_index, selected_file_name,
		status, created_at, updated_at)
		VALUES (?, 'Film', 2016, 0, 'Film (2016).mkv', ?, 1, 1)`, hash, status)
	if err != nil {
		a.t.Fatal(err)
	}
}

func expectSettingsCode(t *testing.T, result map[string]any, code string) {
	t.Helper()
	errorObject, ok := result["error"].(map[string]any)
	if !ok || errorObject["code"] != code {
		t.Fatalf("expected %s, got %v", code, result)
	}
	if message, _ := errorObject["message"].(string); message == "" {
		t.Fatalf("error %s has no explanation", code)
	}
}

func TestSettingsPathsRejectOverlapAndSymlinkAliases(t *testing.T) {
	app := newSettingsTestApp(t, nil)
	app.putPath(true, app.media, http.StatusOK)
	app.putPath(false, app.downloads, http.StatusOK)

	result := app.putPath(false, app.media, http.StatusConflict)
	expectSettingsCode(t, result, "STORAGE_PATHS_OVERLAP")

	nestedMedia := filepath.Join(app.media, "nested")
	if err := os.Mkdir(nestedMedia, 0755); err != nil {
		t.Fatal(err)
	}
	result = app.putPath(false, nestedMedia, http.StatusConflict)
	expectSettingsCode(t, result, "STORAGE_PATHS_OVERLAP")

	nestedDownloads := filepath.Join(app.downloads, "nested")
	if err := os.Mkdir(nestedDownloads, 0755); err != nil {
		t.Fatal(err)
	}
	result = app.putPath(true, nestedDownloads, http.StatusConflict)
	expectSettingsCode(t, result, "STORAGE_PATHS_OVERLAP")

	aliasMedia := filepath.Join(app.root, "alias-media")
	if err := os.Symlink(app.media, aliasMedia); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	result = app.putPath(false, aliasMedia, http.StatusConflict)
	expectSettingsCode(t, result, "STORAGE_PATHS_OVERLAP")

	aliasDownloads := filepath.Join(app.root, "alias-downloads")
	if err := os.Symlink(app.downloads, aliasDownloads); err != nil {
		t.Fatal(err)
	}
	aliasNested := filepath.Join(aliasDownloads, "nested")
	if err := os.Mkdir(nestedDownloads, 0755); err != nil && !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	result = app.putPath(true, aliasNested, http.StatusConflict)
	expectSettingsCode(t, result, "STORAGE_PATHS_OVERLAP")
}

func TestSettingsPathChangeBlockedByRunningOperations(t *testing.T) {
	app := newSettingsTestApp(t, nil)
	app.putPath(true, app.media, http.StatusOK)
	app.putPath(false, app.downloads, http.StatusOK)
	target := filepath.Join(app.root, "media-new")
	if err := os.Mkdir(target, 0755); err != nil {
		t.Fatal(err)
	}

	_, err := app.db.Exec(`INSERT INTO operation_history (type, title, status, created_at)
		VALUES ('import', 'Импорт', 'running', 1)`)
	if err != nil {
		t.Fatal(err)
	}
	expectSettingsCode(t, app.putPath(true, target, http.StatusConflict), "OPERATION_IN_PROGRESS")
	if _, err := app.db.Exec("DELETE FROM operation_history"); err != nil {
		t.Fatal(err)
	}

	_, err = app.db.Exec(`INSERT INTO library_scans
		(status, trigger, started_at, added_files, changed_files, removed_files, discovered_files, error_count)
		VALUES ('running', 'manual', 1, 0, 0, 0, 0, 0)`)
	if err != nil {
		t.Fatal(err)
	}
	expectSettingsCode(t, app.putPath(true, target, http.StatusConflict), "OPERATION_IN_PROGRESS")
	if _, err := app.db.Exec("DELETE FROM library_scans"); err != nil {
		t.Fatal(err)
	}

	_, err = app.db.Exec(`INSERT INTO operation_history
		(type, title, status, created_at, media_file_id, source_path, target_path, phase)
		VALUES ('rename', 'Переименование', 'partial', 1, 1, 'a/b.mkv', 'c/b.mkv', 'prepared')`)
	if err != nil {
		t.Fatal(err)
	}
	expectSettingsCode(t, app.putPath(true, target, http.StatusConflict), "OPERATION_IN_PROGRESS")
	if _, err := app.db.Exec("DELETE FROM operation_history"); err != nil {
		t.Fatal(err)
	}
	app.putPath(true, target, http.StatusOK)
}

func TestSettingsPathChangeBlockedByLibraryTrashAndActiveDownloads(t *testing.T) {
	app := newSettingsTestApp(t, nil)
	app.putPath(true, app.media, http.StatusOK)
	app.putPath(false, app.downloads, http.StatusOK)
	newMedia := filepath.Join(app.root, "media-new")
	newDownloads := filepath.Join(app.root, "downloads-new")
	for _, dir := range []string{newMedia, newDownloads} {
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}

	app.insertMediaFile(false)
	expectSettingsCode(t, app.putPath(true, newMedia, http.StatusConflict), "MEDIA_PATH_NOT_EMPTY")
	if _, err := app.db.Exec("DELETE FROM media_files"); err != nil {
		t.Fatal(err)
	}
	app.insertMediaFile(true)
	expectSettingsCode(t, app.putPath(true, newMedia, http.StatusConflict), "MEDIA_PATH_NOT_EMPTY")
	if _, err := app.db.Exec("DELETE FROM media_files"); err != nil {
		t.Fatal(err)
	}

	app.insertJob(strings.Repeat("a", 40), "seeding_library")
	expectSettingsCode(t, app.putPath(true, newMedia, http.StatusConflict), "MEDIA_PATH_IN_USE")
	expectSettingsCode(t, app.putPath(false, newDownloads, http.StatusConflict), "DOWNLOADS_PATH_IN_USE")
	if _, err := app.db.Exec(`UPDATE legacy_download_jobs SET status='completed',add_pending=1`); err != nil {
		t.Fatal(err)
	}
	expectSettingsCode(t, app.putPath(true, newMedia, http.StatusConflict), "MEDIA_PATH_IN_USE")
	expectSettingsCode(t, app.putPath(false, newDownloads, http.StatusConflict), "DOWNLOADS_PATH_IN_USE")
	if _, err := app.db.Exec("DELETE FROM legacy_download_jobs"); err != nil {
		t.Fatal(err)
	}

	app.putPath(true, newMedia, http.StatusOK)
	app.putPath(false, newDownloads, http.StatusOK)
}

func TestSettingsPathChangePreservesConfirmedMountIdentity(t *testing.T) {
	app := newSettingsTestApp(t, func(config *Config, _ *sql.DB) {
		assets := config.Assets
		config.MediaMount = assets
		config.DownloadsMount = assets
		config.MountInfo = func() ([]storage.MountEntry, error) {
			return []storage.MountEntry{{
				ID: 10, Target: assets, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1",
			}}, nil
		}
	})
	var mediaIdentity, downloadsIdentity sql.NullString
	readIdentities := func() (string, string) {
		t.Helper()
		if err := app.db.QueryRow(`SELECT media_mount_identity, downloads_mount_identity
			FROM app_settings WHERE id = 1`).Scan(&mediaIdentity, &downloadsIdentity); err != nil {
			t.Fatal(err)
		}
		if !mediaIdentity.Valid || !downloadsIdentity.Valid {
			t.Fatalf("mount identities were not persisted: %v %v", mediaIdentity, downloadsIdentity)
		}
		return mediaIdentity.String, downloadsIdentity.String
	}
	mediaBefore, downloadsBefore := readIdentities()
	app.putPath(true, app.media, http.StatusOK)
	app.putPath(false, app.downloads, http.StatusOK)
	other := filepath.Join(app.root, "media-other")
	if err := os.Mkdir(other, 0755); err != nil {
		t.Fatal(err)
	}
	app.putPath(true, other, http.StatusOK)
	mediaAfter, downloadsAfter := readIdentities()
	if mediaAfter != mediaBefore || downloadsAfter != downloadsBefore {
		t.Fatalf("path change reset mount identity: before=(%s,%s) after=(%s,%s)",
			mediaBefore, downloadsBefore, mediaAfter, downloadsAfter)
	}
}

func TestSettingsPathChangeIndependentDomainsAndDownloadedTrashProtection(t *testing.T) {
	app := newSettingsTestApp(t, nil)
	app.putPath(true, app.media, http.StatusOK)
	app.putPath(false, app.downloads, http.StatusOK)
	makeDir := func(name string) string {
		t.Helper()
		dir := filepath.Join(app.root, name)
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	// Обычные файлы медиатеки не блокируют независимую смену корня загрузок.
	app.insertMediaFile(false)
	app.putPath(false, makeDir("downloads-independent"), http.StatusOK)
	expectSettingsCode(t, app.putPath(true, makeDir("media-blocked"), http.StatusConflict),
		"MEDIA_PATH_NOT_EMPTY")
	if _, err := app.db.Exec("DELETE FROM media_files"); err != nil {
		t.Fatal(err)
	}

	// Записи скачанных файлов (включая корзину) не блокируют медиатеку,
	// но сохраняют запрет смены собственного корня загрузок.
	if _, err := app.db.Exec(`INSERT INTO downloaded_files
		(relative_path, file_type, size_bytes, modified_at, first_seen_at, last_seen_at,
		availability_state, updated_at)
		VALUES ('Film/a.mkv', 'video', 5, 1, 1, 1, 'present', 1)`); err != nil {
		t.Fatal(err)
	}
	app.putPath(true, makeDir("media-independent"), http.StatusOK)
	downloadsBlocked := makeDir("downloads-blocked")
	expectSettingsCode(t, app.putPath(false, downloadsBlocked, http.StatusConflict),
		"DOWNLOADS_PATH_NOT_EMPTY")
	if _, err := app.db.Exec("DELETE FROM downloaded_files"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.db.Exec(`INSERT INTO downloaded_files
		(relative_path, original_relative_path, trash_relative_path, trashed_at,
		availability_state, modified_at, first_seen_at, last_seen_at, updated_at)
		VALUES ('.reelshelf-trash/1-v1/a.mkv', 'Film/a.mkv', '.reelshelf-trash/1-v1/a.mkv',
		2, 'trashed', 1, 1, 1, 2)`); err != nil {
		t.Fatal(err)
	}
	expectSettingsCode(t, app.putPath(false, downloadsBlocked, http.StatusConflict),
		"DOWNLOADS_PATH_NOT_EMPTY")
	if _, err := app.db.Exec("DELETE FROM downloaded_files"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.db.Exec(`INSERT INTO torrent_file_links
		(info_hash, relative_path, root_kind, observed_at)
		VALUES (?, 'Film/a.mkv', 'downloads', 1)`, strings.Repeat("a", 40)); err != nil {
		t.Fatal(err)
	}
	expectSettingsCode(t, app.putPath(false, downloadsBlocked, http.StatusConflict),
		"DOWNLOADS_PATH_NOT_EMPTY")
	if _, err := app.db.Exec("DELETE FROM torrent_file_links"); err != nil {
		t.Fatal(err)
	}

	// Активная torrent-задача блокирует загрузки, но не независимую медиатеку.
	if _, err := app.db.Exec(`INSERT INTO torrent_tasks
		(info_hash, name, download_dir, added_at, updated_at)
		VALUES (?, 'Film', ?, 1, 1)`, strings.Repeat("b", 40), app.root); err != nil {
		t.Fatal(err)
	}
	expectSettingsCode(t, app.putPath(false, downloadsBlocked, http.StatusConflict),
		"DOWNLOADS_PATH_IN_USE")
	app.putPath(true, makeDir("media-independent-2"), http.StatusOK)
	if _, err := app.db.Exec("DELETE FROM torrent_tasks"); err != nil {
		t.Fatal(err)
	}

	// Незавершённое намерение скачанного файла блокирует смену корня.
	if _, err := app.db.Exec(`INSERT INTO operation_history
		(type, title, status, created_at, phase, downloaded_file_id, root_kind, source_path)
		VALUES ('downloaded_rename', 'Переименование', 'partial', 1, 'ambiguous',
		1, 'downloads', 'Film/a.mkv')`); err != nil {
		t.Fatal(err)
	}
	expectSettingsCode(t, app.putPath(false, downloadsBlocked, http.StatusConflict),
		"OPERATION_IN_PROGRESS")
	if _, err := app.db.Exec("DELETE FROM operation_history"); err != nil {
		t.Fatal(err)
	}
	app.putPath(false, makeDir("downloads-final"), http.StatusOK)
}

func TestSettingsPathChangeRejectsUnwritableAndSymlinkedOverlap(t *testing.T) {
	app := newSettingsTestApp(t, nil)
	app.putPath(true, app.media, http.StatusOK)
	app.putPath(false, app.downloads, http.StatusOK)
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permission checks")
	}
	locked := filepath.Join(app.root, "locked")
	if err := os.Mkdir(locked, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0755) })
	result := app.putPath(true, locked, http.StatusBadRequest)
	expectSettingsCode(t, result, "MEDIA_ACCESS_DENIED")
}

func TestStage5SettingsKeepsHistoricalLinksAndBlocksLiveMediaLinks(t *testing.T) {
	app := newSettingsTestApp(t, nil)
	app.putPath(true, app.media, http.StatusOK)
	app.putPath(false, app.downloads, http.StatusOK)
	result, err := app.db.Exec(`INSERT INTO torrent_tasks(info_hash,name,download_dir,added_at,updated_at,removed_at,operation_state) VALUES(?,'Old',?,1,1,2,'removed')`, strings.Repeat("d", 40), app.downloads)
	if err != nil {
		t.Fatal(err)
	}
	taskID, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = app.db.Exec(`INSERT INTO torrent_file_links(task_id,info_hash,relative_path,root_kind,observed_at,confidence) VALUES(?,?,'old.mkv','downloads',1,'confirmed')`, taskID, strings.Repeat("d", 40)); err != nil {
		t.Fatal(err)
	}
	next := filepath.Join(app.root, "new-downloads")
	if err = os.Mkdir(next, 0755); err != nil {
		t.Fatal(err)
	}
	app.putPath(false, next, http.StatusOK)
	var count int
	if err = app.db.QueryRow(`SELECT count(*) FROM torrent_file_links WHERE task_id=?`, taskID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("history lost: %d %v", count, err)
	}
	if _, err = app.db.Exec(`INSERT INTO torrent_file_links(info_hash,relative_path,root_kind,observed_at,confidence) VALUES(?,'active.mkv','media',1,'ambiguous')`, strings.Repeat("e", 40)); err != nil {
		t.Fatal(err)
	}
	nextMedia := filepath.Join(app.root, "new-media")
	if err = os.Mkdir(nextMedia, 0755); err != nil {
		t.Fatal(err)
	}
	expectSettingsCode(t, app.putPath(true, nextMedia, http.StatusConflict), "MEDIA_PATH_NOT_EMPTY")
}
