package webapp

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/fileguard"
	"reelshelf/server/internal/fileimports"
)

func waitImport(t *testing.T, app *Server, id int64) fileimports.Job {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		job, err := app.imports.GetJob(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if job.State == "completed" {
			return job
		}
		if job.State == "error" || job.State == "recovery_required" {
			t.Fatalf("import state %s phase %s: %v", job.State, job.Phase, job.Error)
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("import did not complete")
	return fileimports.Job{}
}

func TestStage6CBackgroundImport(t *testing.T) {
	app, _ := newDownloadsOperationApp(t)
	id := importFixture(t, app, "source.mkv", "video")
	choice := `{"mode":"manual","originalTitle":"Film","releaseYear":2016}`
	preview := previewImport(t, app, id, choice, http.StatusOK)
	body := fmt.Sprintf(`{"selection":%s,"token":%q,"confirmCompleteness":true}`, choice, preview["token"])
	route := fmt.Sprintf("/api/downloaded-files/%d/import", id)
	app.downloadedRequest(t, http.MethodPost, route, body, true, false, http.StatusForbidden)
	first := app.downloadedRequest(t, http.MethodPost, route, body, true, true, http.StatusAccepted)
	jobID := int64(first["id"].(float64))
	second := app.downloadedRequest(t, http.MethodPost, route, body, true, true, http.StatusAccepted)
	if first["id"] != second["id"] {
		t.Fatal("duplicate job")
	}
	job := waitImport(t, app.app, jobID)
	if job.Progress != 100 || job.Attempts != 1 {
		t.Fatalf("job: %+v", job)
	}
	if _, err := os.Stat(filepath.Join(app.downloads, "source.mkv")); !os.IsNotExist(err) {
		t.Fatalf("source still present: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(app.media, job.TargetPath)); err != nil || string(data) != "video" {
		t.Fatalf("target %q: %v", data, err)
	}
	for table, want := range map[string]int{"movies": 1, "media_files": 1, "downloaded_files": 0, "file_imports": 1} {
		var count int
		if err := app.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != want {
			t.Fatalf("%s: %d != %d %v", table, count, want, err)
		}
	}
	var attempts int
	if err := app.db.QueryRow(`SELECT count(*) FROM file_import_attempts WHERE import_id=? AND status='completed'`, job.ID).Scan(&attempts); err != nil || attempts != 1 {
		t.Fatalf("attempt history: %d %v", attempts, err)
	}
	var state string
	if err := app.db.QueryRow(`SELECT status FROM operation_history WHERE id=?`, job.HistoryID).Scan(&state); err != nil || state != "completed" {
		t.Fatalf("history %s %v", state, err)
	}
	if err := app.app.library.WaitForScan(); err != nil {
		t.Fatal(err)
	}
	if err := app.app.downloaded.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	var scannedCount int
	if err := app.db.QueryRow(`SELECT count(*) FROM media_files`).Scan(&scannedCount); err != nil || scannedCount != 1 {
		t.Fatalf("scan duplicates: %d %v", scannedCount, err)
	}
	third := app.downloadedRequest(t, http.MethodPost, route, body, true, true, http.StatusAccepted)
	if third["id"] != first["id"] {
		t.Fatal("retry after completion created another job")
	}
	app.downloadedRequest(t, http.MethodGet, fmt.Sprintf("/api/file-imports/%d", jobID), "", true, false, http.StatusOK)
}

func TestStage6CRecoverPublishedImport(t *testing.T) {
	for _, sourceRemoved := range []bool{false, true} {
		t.Run(fmt.Sprint(sourceRemoved), func(t *testing.T) {
			app, rpc := newDownloadsOperationApp(t)
			id := importFixture(t, app, "source.mkv", "video")
			choice := fileimports.MovieSelection{Mode: "manual", OriginalTitle: "Film", ReleaseYear: 2016}
			preview, err := app.app.imports.Preview(context.Background(), id, choice)
			if err != nil {
				t.Fatal(err)
			}
			app.app.Stop()
			app.app.Drain()
			job, err := app.app.imports.Enqueue(context.Background(), id, fileimports.ImportRequest{Selection: choice, Token: preview.Token, ConfirmCompleteness: true})
			if err != nil {
				t.Fatal(err)
			}
			source := filepath.Join(app.downloads, "source.mkv")
			target := filepath.Join(app.media, preview.TargetPath)
			if err = os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				t.Fatal(err)
			}
			if err = os.Link(source, target); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(target)
			if err != nil {
				t.Fatal(err)
			}
			identity, err := fileguard.FileIdentity(info)
			if err != nil {
				t.Fatal(err)
			}
			if sourceRemoved {
				if err = os.Remove(source); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = app.db.Exec(`UPDATE file_imports SET state='running',phase='publishing',target_file_identity=?,attempt_count=1 WHERE id=?`, identity, job.ID); err != nil {
				t.Fatal(err)
			}
			if _, err = app.db.Exec(`INSERT INTO file_import_attempts(import_id,attempt,started_at,status) VALUES(?,1,1,'running')`, job.ID); err != nil {
				t.Fatal(err)
			}
			restarted, err := New(Config{SessionTTL: 3600, Assets: app.root, Transmission: downloads.Options{BaseURL: rpc.URL, TimeoutMs: 1000}}, app.db)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { restarted.Stop(); restarted.Drain() }()
			completed := waitImport(t, restarted, job.ID)
			var interrupted int
			if err = app.db.QueryRow(`SELECT count(*) FROM file_import_attempts WHERE import_id=? AND status='interrupted'`, job.ID).Scan(&interrupted); err != nil || interrupted != 1 {
				t.Fatalf("interrupted attempts %d %v", interrupted, err)
			}
			if completed.Attempts != 2 {
				t.Fatalf("attempts: %+v", completed)
			}
			if _, err = os.Stat(source); !os.IsNotExist(err) {
				t.Fatalf("source still present: %v", err)
			}
			var count int
			if err = app.db.QueryRow(`SELECT count(*) FROM media_files`).Scan(&count); err != nil || count != 1 {
				t.Fatalf("media count %d %v", count, err)
			}
		})
	}
}

func TestStage6CRecoverTemporaryAndForeignTarget(t *testing.T) {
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
	target := filepath.Join(app.media, preview.TargetPath)
	if err = os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		t.Fatal(err)
	}
	tmpRelative := filepath.ToSlash(filepath.Join(filepath.Dir(preview.TargetPath), ".reelshelf-import-test.part"))
	tmp := filepath.Join(app.media, tmpRelative)
	if err = os.WriteFile(tmp, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(tmp)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := fileguard.FileIdentity(info)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = app.db.Exec(`UPDATE file_imports SET state='running',phase='copying',temporary_path=?,temporary_identity=? WHERE id=?`, tmpRelative, identity, job.ID); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(target, []byte("foreign"), 0644); err != nil {
		t.Fatal(err)
	}
	if err = app.app.imports.RunOne(ctx); err != nil {
		t.Fatal(err)
	}
	pending, err := app.app.imports.GetJob(ctx, job.ID)
	if err != nil || pending.State != "recovery_required" {
		t.Fatalf("unexpected job %+v %v", pending, err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "foreign" {
		t.Fatalf("foreign target modified: %s %v", data, err)
	}
	if _, err = os.Stat(filepath.Join(app.downloads, "source.mkv")); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(target); err != nil {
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
		t.Fatalf("attempts: %+v", completed)
	}
	if _, err = os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatalf("temporary copy remains: %v", err)
	}
}
