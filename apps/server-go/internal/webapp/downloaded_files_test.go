package webapp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDownloadedFilesReadOnlyAPIAndScanManagementHTTP(t *testing.T) {
	app := newSettingsTestApp(t, nil)
	app.putPath(false, app.downloads, http.StatusOK)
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
	write("Manual/movie.mkv", "video")
	write("Manual/nested/notes.txt", "notes")
	write("Manual/movie.mkv.part", "partial")

	do := func(method, path, body string, useCookie, useCSRF bool, want int) map[string]any {
		t.Helper()
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		if useCookie {
			request.AddCookie(app.cookie)
		}
		if useCSRF {
			request.Header.Set("X-CSRF-Token", app.csrf)
		}
		recorder := httptest.NewRecorder()
		app.app.ServeHTTP(recorder, request)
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

	// Аутентификация и CSRF сохраняются для новых маршрутов.
	do(http.MethodGet, "/api/downloaded-files", "", false, false, http.StatusUnauthorized)
	do(http.MethodPost, "/api/downloaded-files/scan", "", true, false, http.StatusForbidden)
	do(http.MethodPost, "/api/downloaded-files/scan", "", false, true, http.StatusUnauthorized)

	started := do(http.MethodPost, "/api/downloaded-files/scan", "", true, true, http.StatusAccepted)
	if started["accepted"] != true {
		t.Fatalf("unexpected scan start response: %v", started)
	}
	scanID, ok := started["scanId"].(float64)
	if !ok || scanID < 1 {
		t.Fatalf("missing scanId: %v", started)
	}

	var state map[string]any
	deadline := time.Now().Add(3 * time.Second)
	for {
		state = do(http.MethodGet, "/api/downloaded-files", "", true, false, http.StatusOK)
		scan, _ := state["scan"].(map[string]any)
		if scan != nil && scan["status"] != "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("download scan did not finish: %v", state)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if state["downloadsConfigured"] != true {
		t.Fatalf("downloadsConfigured not reflected: %v", state)
	}
	if state["limit"] != float64(100) || state["offset"] != float64(0) ||
		state["total"] != float64(3) || state["hasMore"] != false {
		t.Fatalf("default pagination mismatch: %v", state)
	}
	scan := state["scan"].(map[string]any)
	if scan["id"] != scanID || scan["status"] != "completed" || scan["trigger"] != "manual" ||
		scan["discoveredFiles"] != float64(3) || scan["errorCount"] != float64(0) {
		t.Fatalf("unexpected scan state: %v", scan)
	}
	errorsList, ok := scan["errors"].([]any)
	if !ok || len(errorsList) != 0 {
		t.Fatalf("scan errors should be an empty array: %v", scan["errors"])
	}
	files, ok := state["files"].([]any)
	if !ok || len(files) != 3 {
		t.Fatalf("expected 3 indexed files: %v", state["files"])
	}
	var firstID int64
	foundPart, foundManual := false, false
	for _, raw := range files {
		file := raw.(map[string]any)
		if file["id"].(float64) < 1 || file["relativePath"] == "" || file["name"] == "" ||
			file["fileType"] == "" || file["sizeBytes"] == nil || file["modifiedAt"] == "" {
			t.Fatalf("incomplete file view: %v", file)
		}
		if _, ok := file["comment"]; !ok {
			t.Fatalf("comment field missing: %v", file)
		}
		if _, ok := file["operationsAvailable"].(bool); !ok {
			t.Fatalf("operationsAvailable field missing: %v", file)
		}
		if _, ok := file["blockingReasons"].([]any); !ok {
			t.Fatalf("blockingReasons field missing: %v", file)
		}
		if _, ok := file["linkedTorrents"].([]any); !ok {
			t.Fatalf("linkedTorrents field missing: %v", file)
		}
		if file["availability"] != "present" {
			t.Fatalf("availability mismatch: %v", file)
		}
		switch file["relativePath"] {
		case "Manual/movie.mkv":
			foundManual = true
			firstID = int64(file["id"].(float64))
			reasons, _ := file["blockingReasons"].([]any)
			hasNotConfigured := false

			for _, rawReason := range reasons {
				if rawReason == "transmission_not_configured" {
					hasNotConfigured = true
				}
			}

			if file["fileType"] != "video" || file["usage"] != "unknown" ||
				file["operationsAvailable"] != false || !hasNotConfigured {
				t.Fatalf("unexpected video view without Transmission: %v", file)
			}
		case "Manual/movie.mkv.part":
			foundPart = true
			if file["fileType"] != "other" || file["completeness"] != "known_partial" ||
				file["operationsAvailable"] != false {
				t.Fatalf("unexpected partial view: %v", file)
			}
		}
	}
	if !foundManual || !foundPart {
		t.Fatalf("expected manual and partial files: %v", files)
	}

	firstPage := do(http.MethodGet, "/api/downloaded-files?limit=1&offset=0", "", true, false, http.StatusOK)
	firstPageFiles := firstPage["files"].([]any)
	if len(firstPageFiles) != 1 || firstPage["limit"] != float64(1) || firstPage["offset"] != float64(0) ||
		firstPage["total"] != float64(3) || firstPage["hasMore"] != true {
		t.Fatalf("first pagination page mismatch: %v", firstPage)
	}
	secondPage := do(http.MethodGet, "/api/downloaded-files?limit=1&offset=1", "", true, false, http.StatusOK)
	secondPageFiles := secondPage["files"].([]any)
	if len(secondPageFiles) != 1 || secondPage["offset"] != float64(1) || secondPage["hasMore"] != true {
		t.Fatalf("second pagination page mismatch: %v", secondPage)
	}
	if firstPageFiles[0].(map[string]any)["relativePath"] == secondPageFiles[0].(map[string]any)["relativePath"] {
		t.Fatalf("pagination returned the same file: %v", firstPageFiles)
	}
	lastPage := do(http.MethodGet, "/api/downloaded-files?limit=1&offset=2", "", true, false, http.StatusOK)
	if lastPage["offset"] != float64(2) || lastPage["hasMore"] != false || lastPage["total"] != float64(3) {
		t.Fatalf("last pagination page mismatch: %v", lastPage)
	}
	for _, query := range []string{"limit=0", "limit=501", "limit=abc", "offset=-1", "offset=abc"} {
		do(http.MethodGet, "/api/downloaded-files?"+query, "", true, false, http.StatusBadRequest)
	}

	detail := do(http.MethodGet, "/api/downloaded-files/"+strconv.FormatInt(firstID, 10), "", true, false, http.StatusOK)
	if int64(detail["id"].(float64)) != firstID || detail["relativePath"] != "Manual/movie.mkv" {
		t.Fatalf("detail mismatch: %v", detail)
	}
	do(http.MethodGet, "/api/downloaded-files/not-a-number", "", true, false, http.StatusBadRequest)
	do(http.MethodGet, "/api/downloaded-files/999999", "", true, false, http.StatusNotFound)

	// Отдельный интервал настраивается и может быть отключён; CSRF и ревизия проверяются.
	do(http.MethodPut, "/api/settings/downloads-scan-interval", `{"intervalSeconds":0,"revision":2}`,
		true, false, http.StatusForbidden)
	do(http.MethodPut, "/api/settings/downloads-scan-interval", `{"intervalSeconds":-1,"revision":2}`,
		true, true, http.StatusBadRequest)
	conflict := do(http.MethodPut, "/api/settings/downloads-scan-interval",
		`{"intervalSeconds":0,"revision":1}`, true, true, http.StatusConflict)
	if conflict["error"].(map[string]any)["code"] != "SETTINGS_CONFLICT" {
		t.Fatalf("expected conflict: %v", conflict)
	}
	updated := do(http.MethodPut, "/api/settings/downloads-scan-interval",
		`{"intervalSeconds":0,"revision":2}`, true, true, http.StatusOK)
	if updated["downloadsScanIntervalSeconds"] != float64(0) || updated["revision"] != float64(3) {
		t.Fatalf("interval settings not updated: %v", updated)
	}
	app.revision = 3
	settings := do(http.MethodGet, "/api/settings", "", true, false, http.StatusOK)
	if settings["downloadsScanIntervalSeconds"] != float64(0) {
		t.Fatalf("interval settings not exposed: %v", settings)
	}

	// При наличии индекса скачанных файлов смена корня загрузок запрещена.
	newRoot := filepath.Join(app.root, "downloads-new")
	if err := os.Mkdir(newRoot, 0755); err != nil {
		t.Fatal(err)
	}
	conflict = app.putPath(false, newRoot, http.StatusConflict)
	if conflict["error"].(map[string]any)["code"] != "DOWNLOADS_PATH_NOT_EMPTY" {
		t.Fatalf("expected downloads path protection: %v", conflict)
	}
}
