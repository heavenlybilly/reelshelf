package webapp

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reelshelf/server/internal/downloads"
)

func TestStage8ARetiredDownloadsPreserveLegacyData(t *testing.T) {
	const complete = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const pending = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	rpc := httptest.NewServer(fakeTransmissionHandler(t))
	defer rpc.Close()
	var stageFile string
	app := newSettingsTestApp(t, func(config *Config, db *sql.DB) {
		config.Transmission = downloads.Options{BaseURL: rpc.URL, TimeoutMs: 1000}
		var dbPath string
		if err := db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&dbPath); err != nil {
			t.Fatal(err)
		}
		root := filepath.Dir(dbPath)
		if _, err := db.Exec(`UPDATE app_settings SET media_path=?, downloads_path=? WHERE id=1`, filepath.Join(root, "media"), filepath.Join(root, "downloads")); err != nil {
			t.Fatal(err)
		}
		stageFile = filepath.Join(root, "media", ".reelshelf-torrents", complete, "film.mkv")
		if err := os.MkdirAll(filepath.Dir(stageFile), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(stageFile, []byte("keep staging data"), 0644); err != nil {
			t.Fatal(err)
		}
		for _, row := range []struct {
			hash, status string
			pending      int
		}{{complete, "completed", 0}, {pending, "importing", 1}} {
			if _, err := db.Exec(`INSERT INTO legacy_download_jobs(hash,original_title,release_year,selected_file_index,selected_file_name,status,add_pending,created_at,updated_at) VALUES(?,'Old Film',2016,0,'film.mkv',?,?,1,1)`, row.hash, row.status, row.pending); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`INSERT INTO legacy_download_job_files(download_hash,file_index,name,size_bytes,wanted) VALUES(?,0,'film.mkv',4,1)`, row.hash); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := db.Exec(`INSERT INTO torrent_tasks(info_hash,name,added_at,updated_at) VALUES(?,'Independent task',1,1)`, complete); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO operation_history(type,title,status,created_at) VALUES('import','Old import','completed',1)`); err != nil {
			t.Fatal(err)
		}
	})
	for _, path := range []string{"/api/downloads", "/api/downloads/preview", "/api/downloads/" + pending + "/retry-import", "/api/downloads/" + complete + "/remove", "/api/downloads/tmdb/search"} {
		app.downloadedRequest(t, http.MethodPost, path, "", false, false, http.StatusUnauthorized)
		app.downloadedRequest(t, http.MethodPost, path, "", true, false, http.StatusForbidden)
		expectSettingsCode(t, app.downloadedRequest(t, http.MethodPost, path, "", true, true, http.StatusGone), "DOWNLOAD_API_RETIRED")
		expectSettingsCode(t, app.downloadedRequest(t, http.MethodGet, path, "", true, false, http.StatusGone), "DOWNLOAD_API_RETIRED")
	}
	result := app.downloadedRequest(t, http.MethodGet, "/api/operations", "", true, false, http.StatusOK)
	diagnostic := result["legacyDownloads"].(map[string]any)
	if diagnostic["totalJobs"] != float64(2) || diagnostic["files"] != float64(2) || diagnostic["imports"] != float64(1) || diagnostic["unresolvedCount"] != float64(1) {
		t.Fatalf("legacy diagnosis: %v", diagnostic)
	}
	jobs := diagnostic["jobs"].([]any)
	if len(jobs) != 1 || jobs[0].(map[string]any)["hash"] != pending || jobs[0].(map[string]any)["status"] != "importing" || jobs[0].(map[string]any)["addPending"] != true {
		t.Fatalf("legacy records: %v", jobs)
	}
	if content, err := os.ReadFile(stageFile); err != nil || !strings.Contains(string(content), "keep staging data") {
		t.Fatalf("legacy stage changed: %q %v", content, err)
	}
	var status string
	if err := app.db.QueryRow(`SELECT status FROM legacy_download_jobs WHERE hash=?`, pending).Scan(&status); err != nil || status != "importing" {
		t.Fatalf("legacy job changed: %q %v", status, err)
	}
	result = app.downloadedRequest(t, http.MethodGet, "/api/torrents", "", true, false, http.StatusOK)
	if len(result["tasks"].([]any)) != 1 || result["tasks"].([]any)[0].(map[string]any)["infoHash"] != complete {
		t.Fatalf("independent task missing or historical tasks in active queue: %v", result)
	}
}
