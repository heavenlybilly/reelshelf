package webapp

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"reelshelf/server/internal/downloads"
)

func fakeTransmissionHandler(t *testing.T) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Transmission-Session-Id") != "test-session" {
			w.Header().Set("X-Transmission-Session-Id", "test-session")
			w.WriteHeader(http.StatusConflict)
			return
		}
		var request struct {
			Method    string         `json:"method"`
			Arguments map[string]any `json:"arguments"`
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read fake transmission body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := json.Unmarshal(data, &request); err != nil {
			t.Errorf("decode fake transmission request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		arguments := map[string]any{}
		switch request.Method {
		case "session-get":
			arguments = map[string]any{
				"version":                "3.00 (test)",
				"rpc-version":            16,
				"rpc-version-semver":     "5.2.0",
				"incomplete-dir-enabled": false,
			}
		case "torrent-get":
			arguments = map[string]any{"torrents": []any{}}
		case "free-space":
			arguments = map[string]any{"path": request.Arguments["path"], "size-bytes": 1 << 30}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "arguments": arguments})
	})
}

func newDownloadsOperationApp(t *testing.T) (*settingsTestApp, *httptest.Server) {
	t.Helper()
	rpc := httptest.NewServer(fakeTransmissionHandler(t))
	t.Cleanup(rpc.Close)
	app := newSettingsTestApp(t, func(config *Config, _ *sql.DB) {
		config.Transmission = downloads.Options{BaseURL: rpc.URL, TimeoutMs: 1000}
	})
	app.putPath(true, app.media, http.StatusOK)
	app.putPath(false, app.downloads, http.StatusOK)
	return app, rpc
}

func (a *settingsTestApp) downloadedRequest(t *testing.T, method, path, body string,
	useCookie, useCSRF bool, want int) map[string]any {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if useCookie {
		request.AddCookie(a.cookie)
	}
	if useCSRF {
		request.Header.Set("X-CSRF-Token", a.csrf)
	}
	recorder := httptest.NewRecorder()
	a.app.ServeHTTP(recorder, request)
	if recorder.Code != want {
		t.Fatalf("%s %s: got %d want %d: %s", method, path, recorder.Code, want, recorder.Body.String())
	}
	result := map[string]any{}
	if strings.TrimSpace(recorder.Body.String()) != "" {
		if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
			t.Fatalf("%s %s: invalid JSON: %v", method, path, err)
		}
	}
	return result
}

func downloadedErrorCode(t *testing.T, result map[string]any) string {
	t.Helper()
	errorObject, ok := result["error"].(map[string]any)
	if !ok {
		t.Fatalf("missing error object: %v", result)
	}
	code, _ := errorObject["code"].(string)
	return code
}

func TestDownloadedFilesRenameTrashRestoreDeleteHTTP(t *testing.T) {
	app, _ := newDownloadsOperationApp(t)
	write := func(relative, content string) {
		t.Helper()
		target := filepath.Join(app.downloads, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("Film/a.mkv", "alpha")
	write("Film/b.mkv", "bravo")

	app.downloadedRequest(t, http.MethodPost, "/api/downloaded-files/1/rename-preview",
		`{"name":"x.mkv"}`, false, false, http.StatusUnauthorized)
	app.downloadedRequest(t, http.MethodPost, "/api/downloaded-files/1/rename-preview",
		`{"name":"x.mkv"}`, true, false, http.StatusForbidden)

	started := app.downloadedRequest(t, http.MethodPost, "/api/downloaded-files/scan",
		"", true, true, http.StatusAccepted)
	if started["accepted"] != true {
		t.Fatalf("scan start response: %v", started)
	}
	var state map[string]any
	deadline := time.Now().Add(5 * time.Second)
	for {
		state = app.downloadedRequest(t, http.MethodGet, "/api/downloaded-files",
			"", true, false, http.StatusOK)
		scan, _ := state["scan"].(map[string]any)
		if scan != nil && scan["status"] != "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("download scan did not finish: %v", state)
		}
		time.Sleep(10 * time.Millisecond)
	}
	files, _ := state["files"].([]any)
	var idA, idB int64
	for _, raw := range files {
		file := raw.(map[string]any)
		switch file["relativePath"] {
		case "Film/a.mkv":
			idA = int64(file["id"].(float64))
			if file["usage"] != "free" || file["operationsAvailable"] != true {
				t.Fatalf("free file view: %v", file)
			}
		case "Film/b.mkv":
			idB = int64(file["id"].(float64))
		}
	}
	if idA < 1 || idB < 1 {
		t.Fatalf("files not indexed: %v", files)
	}
	pathID := func(id int64, suffix string) string {
		return "/api/downloaded-files/" + strconv.FormatInt(id, 10) + "/" + suffix
	}

	preview := app.downloadedRequest(t, http.MethodPost, pathID(idA, "rename-preview"),
		`{"name":"renamed.mkv"}`, true, true, http.StatusOK)
	if preview["id"] != float64(idA) || preview["operation"] != "rename" ||
		preview["sourcePath"] != "Film/a.mkv" || preview["targetPath"] != "Film/renamed.mkv" ||
		preview["expectedVersion"] != float64(1) ||
		preview["fileIdentity"] == "" || preview["rootIdentity"] == "" {
		t.Fatalf("rename preview: %v", preview)
	}
	confirmation := func(source map[string]any) map[string]any {
		return map[string]any{
			"expectedVersion": source["expectedVersion"],
			"fileIdentity":    source["fileIdentity"],
			"rootIdentity":    source["rootIdentity"],
		}
	}
	encode := func(value map[string]any) string {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	stale := confirmation(preview)
	stale["name"] = "renamed.mkv"
	stale["expectedVersion"] = float64(99)
	staleResult := app.downloadedRequest(t, http.MethodPost, pathID(idA, "rename"),
		encode(stale), true, true, http.StatusConflict)
	if code := downloadedErrorCode(t, staleResult); code != "DOWNLOADED_VERSION_CONFLICT" {
		t.Fatalf("stale rename code: %v", staleResult)
	}
	conflictPreview := app.downloadedRequest(t, http.MethodPost, pathID(idA, "rename-preview"),
		`{"name":"b.mkv"}`, true, true, http.StatusConflict)
	if code := downloadedErrorCode(t, conflictPreview); code != "DOWNLOADED_FILE_CONFLICT" {
		t.Fatalf("conflict rename preview code: %v", conflictPreview)
	}
	invalidName := app.downloadedRequest(t, http.MethodPost, pathID(idA, "rename-preview"),
		`{"name":"../escape.mkv"}`, true, true, http.StatusBadRequest)
	if code := downloadedErrorCode(t, invalidName); code != "DOWNLOADED_NAME_INVALID" {
		t.Fatalf("invalid name code: %v", invalidName)
	}

	renameBody := confirmation(preview)
	renameBody["name"] = "renamed.mkv"
	renamed := app.downloadedRequest(t, http.MethodPost, pathID(idA, "rename"),
		encode(renameBody), true, true, http.StatusOK)
	if renamed["id"] != float64(idA) || renamed["relativePath"] != "Film/renamed.mkv" ||
		renamed["version"] != float64(2) {
		t.Fatalf("rename response: %v", renamed)
	}
	if _, err := os.Stat(filepath.Join(app.downloads, "Film", "renamed.mkv")); err != nil {
		t.Fatalf("renamed physical file missing: %v", err)
	}

	expectedTrash := fmt.Sprintf(".reelshelf-trash/%d-v2/renamed.mkv", idA)
	trashPreview := app.downloadedRequest(t, http.MethodPost, pathID(idA, "trash-preview"),
		"", true, true, http.StatusOK)
	if trashPreview["operation"] != "trash" || trashPreview["sourcePath"] != "Film/renamed.mkv" ||
		trashPreview["targetPath"] != expectedTrash {
		t.Fatalf("trash preview: %v", trashPreview)
	}
	trashed := app.downloadedRequest(t, http.MethodPost, pathID(idA, "trash"),
		encode(confirmation(trashPreview)), true, true, http.StatusOK)
	if trashed["availability"] != "trashed" || trashed["relativePath"] != expectedTrash {
		t.Fatalf("trash response: %v", trashed)
	}
	mainState := app.downloadedRequest(t, http.MethodGet, "/api/downloaded-files",
		"", true, false, http.StatusOK)
	if mainState["total"] != float64(1) {
		t.Fatalf("trashed file still in main list: %v", mainState)
	}
	trashList := app.downloadedRequest(t, http.MethodGet, "/api/downloaded-files/trash",
		"", true, false, http.StatusOK)
	trashFiles, _ := trashList["files"].([]any)
	if len(trashFiles) != 1 {
		t.Fatalf("trash list: %v", trashList)
	}
	entry := trashFiles[0].(map[string]any)
	if entry["id"] != float64(idA) || entry["originalRelativePath"] != "Film/renamed.mkv" ||
		entry["trashRelativePath"] != expectedTrash ||
		entry["availability"] != "trashed" {
		t.Fatalf("trash entry: %v", entry)
	}

	restorePreview := app.downloadedRequest(t, http.MethodPost, pathID(idA, "restore-preview"),
		"", true, true, http.StatusOK)
	if restorePreview["sourcePath"] != expectedTrash ||
		restorePreview["targetPath"] != "Film/renamed.mkv" {
		t.Fatalf("restore preview: %v", restorePreview)
	}
	restored := app.downloadedRequest(t, http.MethodPost, pathID(idA, "restore"),
		encode(confirmation(restorePreview)), true, true, http.StatusOK)
	if restored["relativePath"] != "Film/renamed.mkv" || restored["availability"] != "present" {
		t.Fatalf("restore response: %v", restored)
	}
	if data, err := os.ReadFile(filepath.Join(app.downloads, "Film", "renamed.mkv")); err != nil || string(data) != "alpha" {
		t.Fatalf("restored content: %q, %v", data, err)
	}

	trashPreview = app.downloadedRequest(t, http.MethodPost, pathID(idA, "trash-preview"),
		"", true, true, http.StatusOK)
	app.downloadedRequest(t, http.MethodPost, pathID(idA, "trash"),
		encode(confirmation(trashPreview)), true, true, http.StatusOK)
	deletePreview := app.downloadedRequest(t, http.MethodPost, pathID(idA, "delete-preview"),
		"", true, true, http.StatusOK)
	if deletePreview["operation"] != "delete" || deletePreview["targetPath"] != nil {
		t.Fatalf("delete preview: %v", deletePreview)
	}
	deleted := app.downloadedRequest(t, http.MethodPost, pathID(idA, "delete"),
		encode(confirmation(deletePreview)), true, true, http.StatusOK)
	if deleted["deleted"] != true || deleted["id"] != float64(idA) {
		t.Fatalf("delete response: %v", deleted)
	}
	missing := app.downloadedRequest(t, http.MethodPost, pathID(idA, "delete-preview"),
		"", true, true, http.StatusNotFound)
	if code := downloadedErrorCode(t, missing); code != "DOWNLOADED_FILE_NOT_FOUND" {
		t.Fatalf("repeat delete code: %v", missing)
	}
	app.downloadedRequest(t, http.MethodPost, "/api/downloaded-files/not-a-number/delete-preview",
		"", true, true, http.StatusBadRequest)

	operations := app.downloadedRequest(t, http.MethodGet, "/api/operations",
		"", true, false, http.StatusOK)
	rows, _ := operations["operations"].([]any)
	seen := map[string]bool{}
	for _, raw := range rows {
		item := raw.(map[string]any)
		operationType, _ := item["type"].(string)
		if strings.HasPrefix(operationType, "downloaded_") {
			seen[operationType] = true
			if item["status"] != "completed" {
				t.Fatalf("operation history status: %v", item)
			}
		}
	}
	for _, kind := range []string{"downloaded_rename", "downloaded_trash", "downloaded_restore", "downloaded_delete"} {
		if !seen[kind] {
			t.Fatalf("missing operation history %s in %v", kind, rows)
		}
	}
}

func TestStage5SettingsRejectsExternalTorrentPaths(t *testing.T) {
	var externalRoot atomic.Value
	externalRoot.Store("")
	rpc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Transmission-Session-Id") != "test-session" {
			w.Header().Set("X-Transmission-Session-Id", "test-session")
			w.WriteHeader(http.StatusConflict)
			return
		}
		var req struct {
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(400)
			return
		}
		args := map[string]any{}
		switch req.Method {
		case "session-get":
			args = map[string]any{"version": "3.00 (test)", "rpc-version": 16, "rpc-version-semver": "5.2.0", "incomplete-dir-enabled": false}
		case "torrent-get":
			rows := []any{}
			if root := externalRoot.Load().(string); root != "" {
				rows = append(rows, map[string]any{"id": 1, "hashString": strings.Repeat("a", 40), "downloadDir": root, "name": "External", "addedDate": 1, "status": 0, "error": 0, "leftUntilDone": 5, "files": []any{map[string]any{"name": "future.mkv", "length": 5, "bytesCompleted": 0}}, "fileStats": []any{map[string]any{"wanted": true, "priority": 0}}})
			}
			args["torrents"] = rows
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "arguments": args})
	}))
	t.Cleanup(rpc.Close)
	app := newSettingsTestApp(t, func(config *Config, _ *sql.DB) {
		config.Transmission = downloads.Options{BaseURL: rpc.URL, TimeoutMs: 1000}
	})
	app.putPath(true, app.media, http.StatusOK)
	app.putPath(false, app.downloads, http.StatusOK)
	externalRoot.Store(app.downloads)
	next := filepath.Join(app.root, "next-downloads")
	if err := os.Mkdir(next, 0755); err != nil {
		t.Fatal(err)
	}
	expectSettingsCode(t, app.putPath(false, next, http.StatusConflict), "STORAGE_PATH_IN_USE")
	nextMedia := filepath.Join(app.root, "next-media")
	if err := os.Mkdir(nextMedia, 0755); err != nil {
		t.Fatal(err)
	}
	app.putPath(true, nextMedia, http.StatusOK)
}
