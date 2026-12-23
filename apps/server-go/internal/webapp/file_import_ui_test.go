package webapp

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"reelshelf/server/internal/fileimports"
)

func TestStage7CUnicodeMovieSelection(t *testing.T) {
	app, _ := newDownloadsOperationApp(t)
	id := importFixture(t, app, "source.mkv", "video")
	result, err := app.db.Exec(`INSERT INTO movies(original_title,localized_title,release_year,created_at,updated_at) VALUES('ФИЛЬМ','Название',2016,1,1)`)
	if err != nil {
		t.Fatal(err)
	}
	movieID, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"фильм", "НАЗВАНИЕ"} {
		response := app.downloadedRequest(t, http.MethodGet, "/api/file-imports/movies?query="+url.QueryEscape(query), "", true, false, http.StatusOK)
		movies := response["movies"].([]any)
		if len(movies) != 1 || movies[0].(map[string]any)["id"] != float64(movieID) {
			t.Fatalf("query %q: %v", query, response)
		}
	}
	preview, err := app.app.imports.Preview(context.Background(), id, fileimports.MovieSelection{Mode: "manual", OriginalTitle: "фильм", ReleaseYear: 2016})
	if err != nil || preview.MovieAction != "link" || preview.Movie.ID == nil || *preview.Movie.ID != movieID {
		t.Fatalf("preview %+v %v", preview, err)
	}
}

func TestStage7CListIncludesOldActiveImport(t *testing.T) {
	app, _ := newDownloadsOperationApp(t)
	res, err := app.db.Exec(`INSERT INTO file_imports(source_relative_path,target_relative_path,state,created_at,updated_at) VALUES('active.mkv','active-target.mkv','recovery_required',1,2)`)
	if err != nil {
		t.Fatal(err)
	}
	old, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 101; i++ {
		if _, err = app.db.Exec(`INSERT INTO file_imports(source_relative_path,target_relative_path,state,created_at,updated_at,completed_at) VALUES('done.mkv','done-target.mkv','completed',3,4,4)`); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := app.app.imports.ListJobs(context.Background())
	if err != nil || len(jobs) != 101 {
		t.Fatalf("jobs %d %v", len(jobs), err)
	}
	last := jobs[len(jobs)-1]
	if last.ID != old || last.CreatedAt != 1 || last.UpdatedAt != 2 || last.CompletedAt != nil {
		t.Fatalf("old active job missing: %+v", last)
	}
}
