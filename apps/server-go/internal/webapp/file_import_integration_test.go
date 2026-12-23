package webapp

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"reelshelf/server/internal/downloadedfiles"
	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/fileimports"
	"reelshelf/server/internal/library"
	"reelshelf/server/internal/torrents"
)

func TestStage6DImportReleasedTorrent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	root := t.TempDir()
	downloadsRoot, mediaRoot := filepath.Join(root, "downloads"), filepath.Join(root, "media")
	for _, path := range []string{downloadsRoot, mediaRoot} {
		if err := os.Mkdir(path, 0755); err != nil {
			t.Fatal(err)
		}
	}
	db, err := OpenDatabase(filepath.Join(root, "db.sqlite"), "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`UPDATE app_settings SET downloads_path=?,media_path=? WHERE id=1`, downloadsRoot, mediaRoot); err != nil {
		t.Fatal(err)
	}
	lib, err := library.New(ctx, db, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("d4:infod6:lengthi4e4:name8:film.mkvee")
	torrent, err := downloads.ParseTorrent(data)
	if err != nil {
		t.Fatal(err)
	}
	rpc := &taskRPC{hash: torrent.Hash}
	index, err := downloadedfiles.New(ctx, db, rpc, nil, lib.Gate())
	if err != nil {
		t.Fatal(err)
	}
	defer index.Drain()
	tasks := &torrents.Service{DB: db, RPC: rpc, Gate: lib.Gate(), Scan: func() error { return index.WaitForScan("manual") }}
	imports := &fileimports.Service{DB: db, Source: index, RPC: rpc, Gate: lib.Gate()}
	task, err := tasks.Add(ctx, torrents.AddInput{Hash: torrent.Hash, Comment: "Night download", Selected: []int{0}, Torrent: data})
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(task.Directory, "film.mkv")
	if err = os.WriteFile(source, []byte("film"), 0644); err != nil {
		t.Fatal(err)
	}
	rpc.remote.Files[0].Downloaded = 4
	rpc.remote.Files[0].Progress = 1
	rpc.remote.Status = 0
	if err = index.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err = db.QueryRow(`SELECT id FROM downloaded_files WHERE relative_path LIKE '%film.mkv'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	existingPath := filepath.Join(mediaRoot, "Film (2016)", "Film (2016).mp4")
	if err = os.MkdirAll(filepath.Dir(existingPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(existingPath, []byte("old movie"), 0644); err != nil {
		t.Fatal(err)
	}
	if err = lib.WaitForScan(); err != nil {
		t.Fatal(err)
	}
	var movieID int64
	if err = db.QueryRow(`SELECT id FROM movies WHERE original_title='Film'`).Scan(&movieID); err != nil {
		t.Fatal(err)
	}
	choice := fileimports.MovieSelection{Mode: "existing", MovieID: &movieID}
	if _, err = imports.Preview(ctx, id, choice); err == nil {
		t.Fatal("active torrent file was available for import")
	}
	p, err := tasks.Preview(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = tasks.Remove(ctx, task.ID, task.Revision, "keep_files", p.Token); err != nil {
		t.Fatal(err)
	}
	if rpc.remote != nil || !rpc.removed {
		t.Fatal("task was not released")
	}
	if err = index.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(`SELECT id FROM downloaded_files WHERE relative_path LIKE '%film.mkv'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	preview, err := imports.Preview(ctx, id, choice)
	if err != nil {
		t.Fatal(err)
	}
	if preview.RequiresCompletenessConfirmation || preview.Source.Comment == nil || *preview.Source.Comment != "Night download" {
		t.Fatalf("release provenance: %+v", preview.Source)
	}
	job, err := imports.Enqueue(ctx, id, fileimports.ImportRequest{Selection: choice, Token: preview.Token})
	if err != nil {
		t.Fatal(err)
	}
	if err = imports.RunOne(ctx); err != nil {
		t.Fatal(err)
	}
	job, err = imports.GetJob(ctx, job.ID)
	if err != nil || job.State != "completed" {
		t.Fatalf("import %+v %v", job, err)
	}
	if rpc.remote != nil {
		t.Fatal("import changed torrent state")
	}
	if _, err = os.Stat(source); !os.IsNotExist(err) {
		t.Fatalf("source remains: %v", err)
	}
	if content, err := os.ReadFile(filepath.Join(mediaRoot, job.TargetPath)); err != nil || string(content) != "film" {
		t.Fatalf("target %q %v", content, err)
	}
	if err = lib.WaitForScan(); err != nil {
		t.Fatal(err)
	}
	if err = index.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	var movies, links int
	if err = db.QueryRow(`SELECT count(*) FROM movies`).Scan(&movies); err != nil || movies != 1 {
		t.Fatalf("movies=%d %v", movies, err)
	}
	var mediaCount int
	if err = db.QueryRow(`SELECT count(*) FROM media_files WHERE movie_id=?`, movieID).Scan(&mediaCount); err != nil || mediaCount != 2 {
		t.Fatalf("existing movie linkage: %d %v", mediaCount, err)
	}
	if err = db.QueryRow(`SELECT count(*) FROM torrent_file_links WHERE task_id=?`, task.ID).Scan(&links); err != nil || links != 1 {
		t.Fatalf("history links=%d %v", links, err)
	}
}

func TestStage6DReservationsProtectLibraryAndLegacy(t *testing.T) {
	app, _ := newDownloadsOperationApp(t)
	target := "Film (2016)/Film (2016).mkv"
	path := filepath.Join(app.media, target)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("video"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := app.app.library.WaitForScan(); err != nil {
		t.Fatal(err)
	}
	var fileID, movieID int64
	if err := app.db.QueryRow(`SELECT id,movie_id FROM media_files WHERE relative_path=?`, target).Scan(&fileID, &movieID); err != nil {
		t.Fatal(err)
	}
	sourceID := importFixture(t, app, "source.mkv", "downloaded")
	if _, err := app.db.Exec(`INSERT INTO file_imports(source_file_id,source_relative_path,target_relative_path,target_movie_id,state,phase,created_at,updated_at) VALUES(?,'source.mkv',?,?,'recovery_required','published',1,1)`, sourceID, target, movieID); err != nil {
		t.Fatal(err)
	}
	route := fmt.Sprintf("/api/library/files/%d", fileID)
	downloadRoute := fmt.Sprintf("/api/downloaded-files/%d/rename-preview", sourceID)
	expectSettingsCode(t, app.downloadedRequest(t, http.MethodPost, downloadRoute, `{"name":"new.mkv"}`, true, true, http.StatusConflict), "DOWNLOADED_RECOVERY_REQUIRED")
	expectSettingsCode(t, app.downloadedRequest(t, http.MethodPut, route+"/rename", `{"originalTitle":"Changed","releaseYear":2016}`, true, true, http.StatusConflict), "MEDIA_IMPORT_INCOMPLETE")
	expectSettingsCode(t, app.downloadedRequest(t, http.MethodDelete, route, "", true, true, http.StatusConflict), "MEDIA_IMPORT_INCOMPLETE")
	expectSettingsCode(t, app.downloadedRequest(t, http.MethodPut, route+"/movie", `{"originalTitle":"Changed","releaseYear":2016}`, true, true, http.StatusConflict), "MEDIA_IMPORT_INCOMPLETE")
	data := []byte("d4:infod6:lengthi4e4:name8:film.mkvee")
	torrent, err := downloads.ParseTorrent(data)
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.app.transmission.Add(context.Background(), downloads.AddDownload{Hash: torrent.Hash, Title: "Film", Year: 2016, Index: 0, Torrent: data})
	if public, ok := err.(*downloads.Error); !ok || public.Code != "DOWNLOAD_IMPORT_RESERVED" {
		t.Fatalf("legacy reservation: %v", err)
	}
	if _, err = os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if _, err = app.db.Exec(`UPDATE file_imports SET state='completed' WHERE target_relative_path=?`, target); err != nil {
		t.Fatal(err)
	}
	app.downloadedRequest(t, http.MethodPost, downloadRoute, `{"name":"new.mkv"}`, true, true, http.StatusOK)
	app.downloadedRequest(t, http.MethodDelete, route, "", true, true, http.StatusOK)
}

func TestStage6DDatabaseFailureAfterPublication(t *testing.T) {
	app, _ := newDownloadsOperationApp(t)
	id := importFixture(t, app, "source.mkv", "video")
	choice := fileimports.MovieSelection{Mode: "manual", OriginalTitle: "Film", ReleaseYear: 2016}
	ctx := context.Background()
	preview, err := app.app.imports.Preview(ctx, id, choice)
	if err != nil {
		t.Fatal(err)
	}
	app.app.Stop()
	app.app.Drain()
	job, err := app.app.imports.Enqueue(ctx, id, fileimports.ImportRequest{Selection: choice, Token: preview.Token, ConfirmCompleteness: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = app.db.Exec(`CREATE TRIGGER fail_import_index BEFORE INSERT ON media_files BEGIN SELECT RAISE(ABORT,'fixture database failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err = app.app.imports.RunOne(ctx); err != nil {
		t.Fatal(err)
	}
	failed, err := app.app.imports.GetJob(ctx, job.ID)
	if err != nil || failed.State != "recovery_required" || failed.Phase != "published" {
		t.Fatalf("job %+v %v", failed, err)
	}
	target := filepath.Join(app.media, preview.TargetPath)
	if content, err := os.ReadFile(target); err != nil || string(content) != "video" {
		t.Fatalf("published data: %q %v", content, err)
	}
	var movies int
	if err = app.db.QueryRow(`SELECT count(*) FROM movies`).Scan(&movies); err != nil || movies != 0 {
		t.Fatalf("orphan movie: %d %v", movies, err)
	}
	if _, err = app.db.Exec(`DROP TRIGGER fail_import_index`); err != nil {
		t.Fatal(err)
	}
	if _, err = app.app.imports.Retry(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if err = app.app.imports.RunOne(ctx); err != nil {
		t.Fatal(err)
	}
	completed := waitImport(t, app.app, job.ID)
	if completed.Attempts != 2 {
		t.Fatalf("job %+v", completed)
	}
	if err = app.db.QueryRow(`SELECT count(*) FROM movies`).Scan(&movies); err != nil || movies != 1 {
		t.Fatalf("movie count: %d %v", movies, err)
	}
}

func TestStage6DTMDBMetadataPersistsThroughImport(t *testing.T) {
	app, _ := newDownloadsOperationApp(t)
	id := importFixture(t, app, "source.mkv", "video")
	tmdbID := int64(42)
	imdbID := "tt1234567"
	localized := "Localized film"
	poster := "/poster.jpg"
	var reads int
	app.app.imports.TMDB = func(_ context.Context, id int64) (fileimports.Movie, error) {
		reads++
		return fileimports.Movie{OriginalTitle: "Film", ReleaseYear: 2016, TMDBID: &tmdbID, IMDbID: &imdbID, LocalizedTitle: &localized, PosterPath: &poster}, nil
	}
	choice := fileimports.MovieSelection{Mode: "tmdb", TMDBID: &tmdbID}
	ctx := context.Background()
	preview, err := app.app.imports.Preview(ctx, id, choice)
	if err != nil {
		t.Fatal(err)
	}
	job, err := app.app.imports.Enqueue(ctx, id, fileimports.ImportRequest{Selection: choice, Token: preview.Token, ConfirmCompleteness: true})
	if err != nil {
		t.Fatal(err)
	}
	waitImport(t, app.app, job.ID)
	var persistedID int64
	var persistedIMDb, persistedTitle, persistedPoster, status string
	if err = app.db.QueryRow(`SELECT tmdb_id,imdb_id,localized_title,poster_path,metadata_match_status FROM movies`).Scan(&persistedID, &persistedIMDb, &persistedTitle, &persistedPoster, &status); err != nil {
		t.Fatal(err)
	}
	if persistedID != tmdbID || persistedIMDb != imdbID || persistedTitle != localized || persistedPoster != poster || status != "matched" || reads != 2 {
		t.Fatalf("metadata %d %s %s %s %s, reads %d", persistedID, persistedIMDb, persistedTitle, persistedPoster, status, reads)
	}
}
