package webapp

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStage7BDownloadedFilesGlobalSearchAndSort(t *testing.T) {
	app, _ := newDownloadsOperationApp(t)
	for name, content := range map[string]string{"Альфа.mkv": "123", "Бета.mkv": "123456789", "notes.txt": "note", "half.mkv.part": "12"} {
		if err := os.WriteFile(filepath.Join(app.downloads, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.app.downloaded.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.db.Exec(`UPDATE downloaded_files SET download_comment='НОЧНОЙ ФИЛЬМ' WHERE relative_path='Бета.mkv'`); err != nil {
		t.Fatal(err)
	}
	request := func(query string) map[string]any {
		return app.downloadedRequest(t, http.MethodGet, "/api/downloaded-files?"+query, "", true, false, http.StatusOK)
	}
	first := request("limit=1&fileType=video&sort=size_desc")
	if first["total"] != float64(2) || first["hasMore"] != true || first["files"].([]any)[0].(map[string]any)["relativePath"] != "Бета.mkv" {
		t.Fatalf("first page: %v", first)
	}
	second := request("limit=1&offset=1&fileType=video&sort=size_desc")
	if second["total"] != float64(2) || second["hasMore"] != false || second["files"].([]any)[0].(map[string]any)["relativePath"] != "Альфа.mkv" {
		t.Fatalf("second page: %v", second)
	}
	matching := request("limit=1&query=" + url.QueryEscape("ночной фильм"))
	if matching["total"] != float64(1) || matching["files"].([]any)[0].(map[string]any)["relativePath"] != "Бета.mkv" {
		t.Fatalf("Unicode comment: %v", matching)
	}
	matching = request("query=" + url.QueryEscape("АЛЬФА"))
	if matching["total"] != float64(1) || matching["files"].([]any)[0].(map[string]any)["relativePath"] != "Альфа.mkv" {
		t.Fatalf("Unicode path: %v", matching)
	}
	partial := request("completeness=known_partial")
	if partial["total"] != float64(1) || partial["files"].([]any)[0].(map[string]any)["relativePath"] != "half.mkv.part" {
		t.Fatalf("partial: %v", partial)
	}
	for _, query := range []string{"fileType=wrong", "completeness=wrong", "sort=wrong", "query=" + url.QueryEscape(strings.Repeat("a", 201))} {
		app.downloadedRequest(t, http.MethodGet, "/api/downloaded-files?"+query, "", true, false, http.StatusBadRequest)
	}
}
