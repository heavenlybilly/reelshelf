package webapp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reelshelf/server/internal/fileimports"
)

func importFixture(t *testing.T, app *settingsTestApp, relative, content string) int64 {
	t.Helper()
	absolute := filepath.Join(app.downloads, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(absolute), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(absolute, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	if err := app.app.downloaded.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := app.db.QueryRow(`SELECT id FROM downloaded_files WHERE relative_path=? AND trashed_at IS NULL`, relative).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}
func previewImport(t *testing.T, app *settingsTestApp, id int64, selection string, want int) map[string]any {
	t.Helper()
	return app.downloadedRequest(t, http.MethodPost, fmt.Sprintf("/api/downloaded-files/%d/import-preview", id), selection, true, true, want)
}
func assertNoImports(t *testing.T, app *settingsTestApp, movies int) {
	t.Helper()
	for table, want := range map[string]int{"movies": movies, "file_imports": 0, "media_files": 0} {
		var count int
		if err := app.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != want {
			t.Fatalf("preview changed %s: %d != %d, %v", table, count, want, err)
		}
	}
}

func TestStage6AManualAndExistingImportPreview(t *testing.T) {
	app, _ := newDownloadsOperationApp(t)
	id := importFixture(t, app, "Folder/source.MKV", "video-data")
	if _, err := app.db.Exec(`UPDATE downloaded_files SET download_comment='night download' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	route := fmt.Sprintf("/api/downloaded-files/%d/import-preview", id)
	selection := `{"mode":"manual","originalTitle":"  Film  ","releaseYear":2016}`
	app.downloadedRequest(t, http.MethodPost, route, selection, false, false, http.StatusUnauthorized)
	app.downloadedRequest(t, http.MethodPost, route, selection, true, false, http.StatusForbidden)
	first := previewImport(t, app, id, selection, http.StatusOK)
	second := previewImport(t, app, id, selection, http.StatusOK)
	if first["token"] == "" || first["token"] != second["token"] || first["targetPath"] != "Film (2016)/Film (2016).mkv" || first["movieAction"] != "create" || first["requiresCompletenessConfirmation"] != true {
		t.Fatalf("unexpected preview: %+v", first)
	}
	source := first["source"].(map[string]any)
	if source["id"] != float64(id) || source["comment"] != "night download" || source["completeness"] != "unverified" || source["fileIdentity"] == "" || source["rootIdentity"] == "" || source["sizeBytes"] != float64(10) {
		t.Fatalf("source preview: %+v", source)
	}
	if _, found := source["RootPath"]; found {
		t.Fatal("absolute path leaked")
	}
	assertNoImports(t, app, 0)
	if entries, err := os.ReadDir(app.media); err != nil || len(entries) != 0 {
		t.Fatalf("preview changed media root: %v %v", entries, err)
	}
	if data, err := os.ReadFile(filepath.Join(app.downloads, "Folder/source.MKV")); err != nil || string(data) != "video-data" {
		t.Fatalf("preview changed source: %q %v", data, err)
	}
	result, err := app.db.Exec(`INSERT INTO movies(original_title,release_year,tmdb_id,created_at,updated_at) VALUES('Film',2016,42,1,1)`)
	if err != nil {
		t.Fatal(err)
	}
	movieID, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	existing := previewImport(t, app, id, fmt.Sprintf(`{"mode":"existing","movieId":%d}`, movieID), http.StatusOK)
	if existing["movieAction"] != "link" || existing["movie"].(map[string]any)["id"] != float64(movieID) {
		t.Fatalf("existing movie: %+v", existing)
	}
	matched := previewImport(t, app, id, `{"mode":"manual","originalTitle":"film","releaseYear":2016}`, http.StatusOK)
	if matched["movieAction"] != "link" || matched["targetPath"] != existing["targetPath"] {
		t.Fatalf("movie matching: %+v", matched)
	}
	search := app.downloadedRequest(t, http.MethodGet, "/api/file-imports/movies?query=film&year=2016", "", true, false, http.StatusOK)
	if len(search["movies"].([]any)) != 1 {
		t.Fatalf("search: %v", search)
	}
	assertNoImports(t, app, 1)
}

func TestStage6AImportRejectsUnsafeSourceAndTarget(t *testing.T) {
	app, _ := newDownloadsOperationApp(t)
	id := importFixture(t, app, "movie.mkv", "video")
	selection := `{"mode":"manual","originalTitle":"Film","releaseYear":2016}`
	target := filepath.Join(app.media, "Film (2016)/Film (2016).mkv")
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("existing"), 0644); err != nil {
		t.Fatal(err)
	}
	expectSettingsCode(t, previewImport(t, app, id, selection, http.StatusConflict), "IMPORT_TARGET_CONFLICT")
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if _, err := app.db.Exec(`INSERT INTO torrent_file_links(info_hash,root_kind,relative_path,confidence,observed_at) VALUES(?,'media','Film (2016)/Film (2016).mkv','ambiguous',1)`, strings.Repeat("a", 40)); err != nil {
		t.Fatal(err)
	}
	expectSettingsCode(t, previewImport(t, app, id, selection, http.StatusConflict), "IMPORT_TARGET_RESERVED")
	if _, err := app.db.Exec(`DELETE FROM torrent_file_links`); err != nil {
		t.Fatal(err)
	}
	if _, err := app.db.Exec(`INSERT INTO torrent_tasks(info_hash,name,download_dir,added_at,updated_at) VALUES(?,'active',?,1,1)`, strings.Repeat("b", 40), app.downloads); err != nil {
		t.Fatal(err)
	}
	expectSettingsCode(t, previewImport(t, app, id, selection, http.StatusConflict), "DOWNLOADED_FILE_IN_USE")
	if _, err := app.db.Exec(`DELETE FROM torrent_tasks`); err != nil {
		t.Fatal(err)
	}
	if _, err := app.db.Exec(`UPDATE downloaded_files SET completeness_state='known_partial' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	expectSettingsCode(t, previewImport(t, app, id, selection, http.StatusConflict), "DOWNLOADED_FILE_INCOMPLETE")
	if _, err := app.db.Exec(`UPDATE downloaded_files SET completeness_state='unverified' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Dir(target)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(app.downloads, filepath.Dir(target)); err != nil {
		t.Fatal(err)
	}
	expectSettingsCode(t, previewImport(t, app, id, selection, http.StatusConflict), "IMPORT_TARGET_UNSAFE")
	if err := os.Remove(filepath.Dir(target)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app.downloads, "movie.mkv"), []byte("replaced"), 0644); err != nil {
		t.Fatal(err)
	}
	expectSettingsCode(t, previewImport(t, app, id, selection, http.StatusConflict), "DOWNLOADED_FILE_CHANGED")
	assertNoImports(t, app, 0)
}

func TestStage6ATMDBSelectionAndMovieConflict(t *testing.T) {
	app, _ := newDownloadsOperationApp(t)
	id := importFixture(t, app, "movie.mkv", "video")
	selection := `{"mode":"tmdb","tmdbId":42}`
	expectSettingsCode(t, previewImport(t, app, id, selection, http.StatusServiceUnavailable), "TMDB_NOT_CONFIGURED")
	app.app.tmdb = &metadata{db: app.db, token: "fixture", language: "ru-RU", http: &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		var payload string
		switch r.URL.Path {
		case "/3/search/movie":
			payload = `{"results":[{"id":42,"original_title":"Film","title":"Фильм","original_language":"en","release_date":"2016-01-01"}]}`
		case "/3/movie/42":
			payload = `{"id":42,"original_title":"Film","title":"Фильм","original_language":"en","release_date":"2016-01-01","imdb_id":"tt1234567","poster_path":"/poster.jpg"}`
		default:
			t.Fatalf("unexpected TMDB path: %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})}}
	app.app.imports.TMDB = app.app.tmdb.importMovie
	search := app.downloadedRequest(t, http.MethodGet, "/api/file-imports/tmdb/search?query=Film&year=2016", "", true, false, http.StatusOK)
	if len(search["candidates"].([]any)) != 1 {
		t.Fatalf("TMDB search: %v", search)
	}
	preview := previewImport(t, app, id, selection, http.StatusOK)
	movie := preview["movie"].(map[string]any)
	if movie["tmdbId"] != float64(42) || movie["imdbId"] != "tt1234567" || movie["localizedTitle"] != "Фильм" || preview["targetPath"] != "Film (2016)/Film (2016).mkv" {
		t.Fatalf("TMDB preview: %v", preview)
	}
	assertNoImports(t, app, 0)
	if _, err := app.db.Exec(`INSERT INTO movies(original_title,release_year,tmdb_id,created_at,updated_at) VALUES('Film',2016,99,1,1)`); err != nil {
		t.Fatal(err)
	}
	expectSettingsCode(t, previewImport(t, app, id, selection, http.StatusConflict), "MOVIE_CONFLICT")
	assertNoImports(t, app, 1)
}

func TestStage6APreviewTokenChangesWithSourceVersion(t *testing.T) {
	app, _ := newDownloadsOperationApp(t)
	id := importFixture(t, app, "movie.mkv", "video")
	selection := fileimports.MovieSelection{Mode: "manual", OriginalTitle: "Film", ReleaseYear: 2016}
	first, err := app.app.imports.Preview(context.Background(), id, selection)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = app.db.Exec(`UPDATE downloaded_files SET version=version+1,completeness_state='confirmed_complete' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	second, err := app.app.imports.Preview(context.Background(), id, selection)
	if err != nil {
		t.Fatal(err)
	}
	if first.Token == second.Token || second.RequiresCompletenessConfirmation || second.Source.Version != first.Source.Version+1 {
		t.Fatalf("stale token: %+v %+v", first, second)
	}
	raw, err := json.Marshal(second)
	if err != nil || strings.Contains(string(raw), app.downloads) || strings.Contains(string(raw), app.media) {
		t.Fatalf("absolute paths leaked: %s %v", raw, err)
	}
	assertNoImports(t, app, 0)
}

func TestStage6BTransferRequiresFreshConfirmedPreview(t *testing.T) {
	app, _ := newDownloadsOperationApp(t)
	id := importFixture(t, app, "source.mkv", "video")
	choice := fileimports.MovieSelection{Mode: "manual", OriginalTitle: "Film", ReleaseYear: 2016}
	ctx := context.Background()
	preview, err := app.app.imports.Preview(ctx, id, choice)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = app.app.imports.Enqueue(ctx, id, fileimports.ImportRequest{Selection: choice, Token: preview.Token}); err == nil {
		t.Fatal("unconfirmed completeness accepted")
	}
	if _, err = app.app.imports.Enqueue(ctx, id, fileimports.ImportRequest{Selection: choice, Token: "stale", ConfirmCompleteness: true}); err == nil {
		t.Fatal("stale token accepted")
	}
	assertNoImports(t, app, 0)
	if _, err = os.Stat(filepath.Join(app.downloads, "source.mkv")); err != nil {
		t.Fatal(err)
	}
}
