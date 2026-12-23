package downloadedfiles

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"reelshelf/server/internal/downloads"
)

func expectDownloadedError(t *testing.T, err error, code string, status int) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %s error, got nil", code)
	}
	var apiErr *Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected API error %s, got %T: %v", code, err, err)
	}
	if apiErr.Code != code || apiErr.Status != status {
		t.Fatalf("expected %s/%d, got %s/%d: %s", code, status, apiErr.Code, apiErr.Status, apiErr.Message)
	}
}

func fileIDByPath(t *testing.T, db *sql.DB, relative string) int64 {
	t.Helper()
	var id int64
	if err := db.QueryRow(`SELECT id FROM downloaded_files
		WHERE relative_path = ? AND trashed_at IS NULL`, relative).Scan(&id); err != nil {
		t.Fatalf("downloaded file %s: %v", relative, err)
	}
	return id
}

func confirmationFor(preview OperationPreview) OperationConfirmation {
	return OperationConfirmation{
		ExpectedVersion: preview.ExpectedVersion,
		FileIdentity:    preview.FileIdentity,
		RootIdentity:    preview.RootIdentity,
	}
}

func prepareConfirmedFile(t *testing.T, env *testEnv, relative, content, comment string) (int64, FileView) {
	t.Helper()
	env.writeFile(t, relative, content)
	hash := testHash(777)
	result, err := env.db.Exec(`INSERT INTO torrent_tasks
		(info_hash, name, download_dir, comment, added_at, updated_at)
		VALUES (?, 'Film', ?, ?, 1, 1)`, hash, env.root, comment)
	if err != nil {
		t.Fatal(err)
	}
	taskID, _ := result.LastInsertId()
	if env.source != nil {
		env.source.set(healthySnapshot(testTorrent(hash, "Film", env.root, 0,
			testFile(0, relative, int64(len(content)), int64(len(content))))), nil)
	}
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("initial scan failed: %v", err)
	}
	if env.source != nil {
		env.source.set(healthySnapshot(), nil)
	}
	if _, err := env.db.Exec(`UPDATE torrent_tasks SET removed_at = 2,
		operation_state = 'removed' WHERE id = ?`, taskID); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("release scan failed: %v", err)
	}
	id := fileIDByPath(t, env.db, relative)
	view, err := env.svc.File(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if view.Usage != "free" || view.Completeness != "confirmed_complete" ||
		view.Comment == nil || *view.Comment != comment {
		t.Fatalf("confirmed file state: %+v", view)
	}
	return id, view
}

func TestRenameFreeFilePreservesIdentityMetadataAndRescan(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	id, _ := prepareConfirmedFile(t, env, "Film/old.mkv", "movie-bytes", "saved comment")
	before := snapshotPhysical(t, env.root)
	preview, err := env.svc.PreviewRename(context.Background(), id, "new.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if preview.ID != id || preview.Operation != "rename" ||
		preview.SourcePath != "Film/old.mkv" || preview.TargetPath == nil ||
		*preview.TargetPath != "Film/new.mkv" || preview.ExpectedVersion != 1 ||
		preview.FileIdentity == "" || preview.RootIdentity == "" {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	afterPreview := snapshotPhysical(t, env.root)
	if len(afterPreview) != len(before) || afterPreview["Film/old.mkv"] != before["Film/old.mkv"] {
		t.Fatal("preview changed physical files")
	}
	var history int
	if err := env.db.QueryRow("SELECT count(*) FROM operation_history WHERE type LIKE 'downloaded_%'").Scan(&history); err != nil || history != 0 {
		t.Fatalf("preview created history: %d, %v", history, err)
	}

	view, err := env.svc.Rename(context.Background(), id, RenameInput{
		Name: "new.mkv", ExpectedVersion: preview.ExpectedVersion,
		FileIdentity: preview.FileIdentity, RootIdentity: preview.RootIdentity,
	})
	if err != nil {
		t.Fatal(err)
	}
	if view.ID != id || view.RelativePath != "Film/new.mkv" || view.Version != 2 ||
		view.Comment == nil || *view.Comment != "saved comment" ||
		view.Completeness != "confirmed_complete" || view.Usage != "free" {
		t.Fatalf("renamed view: %+v", view)
	}
	if _, err := os.Stat(filepath.Join(env.root, "Film", "old.mkv")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old path still exists: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(env.root, "Film", "new.mkv"))
	if err != nil || string(data) != "movie-bytes" {
		t.Fatalf("new file content: %q, %v", data, err)
	}
	var historyType, status, phase, source, target, identity string
	var downloadedID int64
	if err := env.db.QueryRow(`SELECT type, status, phase, downloaded_file_id,
		source_path, target_path, file_identity FROM operation_history
		WHERE type LIKE 'downloaded_%' ORDER BY id DESC LIMIT 1`).
		Scan(&historyType, &status, &phase, &downloadedID, &source, &target, &identity); err != nil {
		t.Fatal(err)
	}
	if historyType != historyDownloadedRename || status != "completed" || phase != "db_applied" ||
		downloadedID != id || source != "Film/old.mkv" || target != "Film/new.mkv" ||
		identity != preview.FileIdentity {
		t.Fatalf("operation history mismatch: %s %s %s %d %s %s %s",
			historyType, status, phase, downloadedID, source, target, identity)
	}
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("rescan failed: %v", err)
	}
	if count := fileCount(t, env.db); count != 1 {
		t.Fatalf("rescan created duplicates: %d", count)
	}
	if newID := fileIDByPath(t, env.db, "Film/new.mkv"); newID != id {
		t.Fatalf("rescan lost stable ID: %d -> %d", id, newID)
	}
	detail, err := env.svc.File(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Version != 2 || detail.Comment == nil || *detail.Comment != "saved comment" ||
		detail.Completeness != "confirmed_complete" || detail.Usage != "free" {
		t.Fatalf("metadata lost after rescan: %+v", detail)
	}
	var links int
	if err := env.db.QueryRow("SELECT count(*) FROM torrent_file_links").Scan(&links); err != nil || links != 1 {
		t.Fatalf("torrent origin link lost: %d, %v", links, err)
	}
}

func TestRenameRejectsConflictsStaleTamperedAndInvalidNames(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "Dir/a.mkv", "alpha")
	target := env.writeFile(t, "Dir/b.mkv", "bravo")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	id := fileIDByPath(t, env.db, "Dir/a.mkv")
	_, err := env.svc.PreviewRename(context.Background(), id, "a.mkv")
	expectDownloadedError(t, err, "DOWNLOADED_NAME_INVALID", 400)
	_, err = env.svc.PreviewRename(context.Background(), id, "b.mkv")
	expectDownloadedError(t, err, "DOWNLOADED_FILE_CONFLICT", 409)
	for _, invalid := range []string{"", ".", "..", "../escape.mkv", "sub/x.mkv",
		"abs/x.mkv", ".reelshelf-trash", ".reelshelf-custom", "bad\\name"} {
		_, err = env.svc.PreviewRename(context.Background(), id, invalid)
		expectDownloadedError(t, err, "DOWNLOADED_NAME_INVALID", 400)
	}
	preview, err := env.svc.PreviewRename(context.Background(), id, "c.mkv")
	if err != nil {
		t.Fatal(err)
	}
	_, err = env.svc.Rename(context.Background(), id, RenameInput{
		Name: "c.mkv", ExpectedVersion: preview.ExpectedVersion + 1,
		FileIdentity: preview.FileIdentity, RootIdentity: preview.RootIdentity,
	})
	expectDownloadedError(t, err, "DOWNLOADED_VERSION_CONFLICT", 409)
	_, err = env.svc.Rename(context.Background(), id, RenameInput{
		Name: "c.mkv", ExpectedVersion: preview.ExpectedVersion,
		FileIdentity: preview.FileIdentity + "x", RootIdentity: preview.RootIdentity,
	})
	expectDownloadedError(t, err, "DOWNLOADED_VERSION_CONFLICT", 409)
	_, err = env.svc.Rename(context.Background(), id, RenameInput{
		Name: "c.mkv", ExpectedVersion: preview.ExpectedVersion,
		FileIdentity: preview.FileIdentity, RootIdentity: "",
	})
	expectDownloadedError(t, err, "DOWNLOADED_VERSION_CONFLICT", 409)

	// Подмена содержимого после сканирования блокирует операцию.
	if err := os.WriteFile(filepath.Join(env.root, "Dir", "a.mkv"), []byte("changed-content"), 0644); err != nil {
		t.Fatal(err)
	}
	_, err = env.svc.PreviewRename(context.Background(), id, "c.mkv")
	expectDownloadedError(t, err, "DOWNLOADED_FILE_CHANGED", 409)
	if data, err := os.ReadFile(target); err != nil || string(data) != "bravo" {
		t.Fatalf("conflict target changed: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(env.root, "Dir", "a.mkv")); err != nil || string(data) != "changed-content" {
		t.Fatalf("source changed by rejected operation: %q, %v", data, err)
	}
	var history int
	if err := env.db.QueryRow("SELECT count(*) FROM operation_history WHERE type LIKE 'downloaded_%'").Scan(&history); err != nil || history != 0 {
		t.Fatalf("rejected operations left history: %d, %v", history, err)
	}
}

func TestRenameBlocksLinkedUncertainHardlinkedAndIncompleteFiles(t *testing.T) {
	for _, state := range []int{0, 4, 6} {
		name := map[int]string{0: "stopped", 4: "downloading", 6: "seeding"}[state]
		t.Run(name, func(t *testing.T) {
			env := newTestEnv(t, &fakeSource{}, nil)
			env.writeFile(t, "Film/movie.mkv", "video")
			hash := testHash(800 + state)
			env.source.set(healthySnapshot(testTorrent(hash, "Film", env.root, state,
				testFile(0, "Film/movie.mkv", 5, 5))), nil)
			if err := env.svc.WaitForScan("manual"); err != nil {
				t.Fatal(err)
			}
			id := fileIDByPath(t, env.db, "Film/movie.mkv")
			_, err := env.svc.PreviewRename(context.Background(), id, "new.mkv")
			expectDownloadedError(t, err, "DOWNLOADED_FILE_IN_USE", 409)
			if _, err := os.Stat(filepath.Join(env.root, "Film", "new.mkv")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("linked file was renamed: %v", err)
			}
		})
	}

	t.Run("rpc unknown", func(t *testing.T) {
		env := newTestEnv(t, &fakeSource{}, nil)
		env.writeFile(t, "Film/movie.mkv", "video")
		env.source.set(healthySnapshot(), nil)
		if err := env.svc.WaitForScan("manual"); err != nil {
			t.Fatal(err)
		}
		id := fileIDByPath(t, env.db, "Film/movie.mkv")
		env.source.set(downloads.SafetySnapshot{}, errors.New("rpc offline"))
		_, err := env.svc.PreviewRename(context.Background(), id, "new.mkv")
		expectDownloadedError(t, err, "DOWNLOADED_USAGE_UNKNOWN", 409)
	})

	t.Run("no transmission configured", func(t *testing.T) {
		env := newTestEnv(t, nil, nil)
		env.writeFile(t, "Film/movie.mkv", "video")
		if err := env.svc.WaitForScan("manual"); err != nil {
			t.Fatal(err)
		}
		id := fileIDByPath(t, env.db, "Film/movie.mkv")
		_, err := env.svc.PreviewRename(context.Background(), id, "new.mkv")
		expectDownloadedError(t, err, "DOWNLOADED_USAGE_UNKNOWN", 409)
	})

	t.Run("pending operation", func(t *testing.T) {
		env := newTestEnv(t, &fakeSource{}, nil)
		env.writeFile(t, "Film/movie.mkv", "video")
		if err := env.svc.WaitForScan("manual"); err != nil {
			t.Fatal(err)
		}
		id := fileIDByPath(t, env.db, "Film/movie.mkv")
		if _, err := env.db.Exec(`INSERT INTO operation_history
			(type, title, status, phase, source_path, created_at)
			VALUES ('import', 'Импорт', 'running', 'prepared', 'Film/movie.mkv', 1)`); err != nil {
			t.Fatal(err)
		}
		_, err := env.svc.PreviewRename(context.Background(), id, "new.mkv")
		expectDownloadedError(t, err, "DOWNLOADED_OPERATION_IN_PROGRESS", 409)
	})

	t.Run("additional hardlink", func(t *testing.T) {
		env := newTestEnv(t, &fakeSource{}, nil)
		path := env.writeFile(t, "Film/movie.mkv", "video")
		if err := env.svc.WaitForScan("manual"); err != nil {
			t.Fatal(err)
		}
		id := fileIDByPath(t, env.db, "Film/movie.mkv")
		outside := filepath.Join(filepath.Dir(env.root), "outside-hardlink.mkv")
		if err := os.Link(path, outside); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(outside) })
		_, err := env.svc.PreviewRename(context.Background(), id, "new.mkv")
		expectDownloadedError(t, err, "DOWNLOADED_FILE_IN_USE", 409)
	})

	t.Run("incomplete part file", func(t *testing.T) {
		env := newTestEnv(t, &fakeSource{}, nil)
		env.writeFile(t, "Manual/movie.mkv.part", "partial")
		if err := env.svc.WaitForScan("manual"); err != nil {
			t.Fatal(err)
		}
		id := fileIDByPath(t, env.db, "Manual/movie.mkv.part")
		_, err := env.svc.PreviewRename(context.Background(), id, "movie.mkv")
		expectDownloadedError(t, err, "DOWNLOADED_FILE_INCOMPLETE", 409)
	})

	t.Run("symlinked file and swapped directory", func(t *testing.T) {
		env := newTestEnv(t, &fakeSource{}, nil)
		env.writeFile(t, "Film/movie.mkv", "video")
		if err := env.svc.WaitForScan("manual"); err != nil {
			t.Fatal(err)
		}
		id := fileIDByPath(t, env.db, "Film/movie.mkv")
		outsideDir := filepath.Join(filepath.Dir(env.root), "outside-dir")
		if err := os.MkdirAll(outsideDir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outsideDir, "new.mkv"), []byte("outside"), 0644); err != nil {
			t.Fatal(err)
		}
		moved := filepath.Join(filepath.Dir(env.root), "film-moved")
		if err := os.Rename(filepath.Join(env.root, "Film"), moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideDir, filepath.Join(env.root, "Film")); err != nil {
			t.Fatal(err)
		}
		_, err := env.svc.PreviewRename(context.Background(), id, "new.mkv")
		expectDownloadedError(t, err, "DOWNLOADED_FILE_CHANGED", 409)
		if data, err := os.ReadFile(filepath.Join(outsideDir, "new.mkv")); err != nil || string(data) != "outside" {
			t.Fatalf("outside directory modified: %q, %v", data, err)
		}
	})
}

func TestTrashRestoreDeletePreservesContentIdentityAndMetadata(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	id, _ := prepareConfirmedFile(t, env, "Dir/Sub/movie.mkv", "movie-bytes", "saved comment")
	preview, err := env.svc.PreviewTrash(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if preview.TargetPath == nil || *preview.TargetPath != ".reelshelf-trash/1-v1/movie.mkv" {
		t.Fatalf("trash preview target: %+v", preview)
	}
	view, err := env.svc.TrashFile(context.Background(), id, confirmationFor(preview))
	if err != nil {
		t.Fatal(err)
	}
	if view.ID != id || view.RelativePath != ".reelshelf-trash/1-v1/movie.mkv" ||
		view.Availability != "trashed" || view.Version != 2 ||
		view.Comment == nil || *view.Comment != "saved comment" ||
		view.Completeness != "confirmed_complete" {
		t.Fatalf("trashed view: %+v", view)
	}
	if _, err := os.Stat(filepath.Join(env.root, "Dir")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty source directories were not cleaned: %v", err)
	}
	trashPath := filepath.Join(env.root, ".reelshelf-trash", "1-v1", "movie.mkv")
	if data, err := os.ReadFile(trashPath); err != nil || string(data) != "movie-bytes" {
		t.Fatalf("trashed content: %q, %v", data, err)
	}
	var original, trash string
	var trashedAt sql.NullInt64
	if err := env.db.QueryRow(`SELECT original_relative_path, trash_relative_path, trashed_at
		FROM downloaded_files WHERE id = ?`, id).Scan(&original, &trash, &trashedAt); err != nil {
		t.Fatal(err)
	}
	if original != "Dir/Sub/movie.mkv" || trash != ".reelshelf-trash/1-v1/movie.mkv" || !trashedAt.Valid {
		t.Fatalf("trash columns: %q %q %v", original, trash, trashedAt)
	}
	state, err := env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.Total != 0 || len(state.Files) != 0 {
		t.Fatalf("trashed file visible in main list: %+v", state)
	}
	trashState, err := env.svc.Trash(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(trashState.Files) != 1 || trashState.Files[0].ID != id ||
		trashState.Files[0].OriginalRelativePath != "Dir/Sub/movie.mkv" ||
		trashState.Files[0].TrashRelativePath != ".reelshelf-trash/1-v1/movie.mkv" ||
		trashState.Files[0].Comment == nil || *trashState.Files[0].Comment != "saved comment" ||
		trashState.Files[0].Availability != "trashed" ||
		trashState.Files[0].Completeness != "confirmed_complete" {
		t.Fatalf("trash list mismatch: %+v", trashState.Files)
	}
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan with trash failed: %v", err)
	}
	if count := fileCount(t, env.db); count != 1 {
		t.Fatalf("trash scan created/lost records: %d", count)
	}
	trashState, err = env.svc.Trash(context.Background())
	if err != nil || len(trashState.Files) != 1 || trashState.Files[0].ID != id {
		t.Fatalf("scan marked trashed record missing: %+v, %v", trashState, err)
	}

	restorePreview, err := env.svc.PreviewRestore(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if restorePreview.SourcePath != ".reelshelf-trash/1-v1/movie.mkv" ||
		restorePreview.TargetPath == nil || *restorePreview.TargetPath != "Dir/Sub/movie.mkv" ||
		restorePreview.ExpectedVersion != 2 {
		t.Fatalf("restore preview: %+v", restorePreview)
	}
	restored, err := env.svc.Restore(context.Background(), id, confirmationFor(restorePreview))
	if err != nil {
		t.Fatal(err)
	}
	if restored.ID != id || restored.RelativePath != "Dir/Sub/movie.mkv" ||
		restored.Version != 3 || restored.Comment == nil || *restored.Comment != "saved comment" ||
		restored.Completeness != "confirmed_complete" || restored.Availability != "present" {
		t.Fatalf("restored view: %+v", restored)
	}
	if data, err := os.ReadFile(filepath.Join(env.root, "Dir", "Sub", "movie.mkv")); err != nil || string(data) != "movie-bytes" {
		t.Fatalf("restored content: %q, %v", data, err)
	}
	if _, err := os.Stat(trashPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("trash copy remained after restore: %v", err)
	}
	if _, err := os.Stat(filepath.Join(env.root, ".reelshelf-trash", "1-v1")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty trash subdirectory not cleaned: %v", err)
	}
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("rescan after restore failed: %v", err)
	}
	if count := fileCount(t, env.db); count != 1 {
		t.Fatalf("rescan after restore created duplicates: %d", count)
	}
	if restoredID := fileIDByPath(t, env.db, "Dir/Sub/movie.mkv"); restoredID != id {
		t.Fatalf("restore/rescan lost ID: %d -> %d", id, restoredID)
	}

	preview, err = env.svc.PreviewTrash(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if *preview.TargetPath != ".reelshelf-trash/1-v3/movie.mkv" {
		t.Fatalf("second trash target: %+v", preview)
	}
	if _, err := env.svc.TrashFile(context.Background(), id, confirmationFor(preview)); err != nil {
		t.Fatal(err)
	}
	secondTrash := ".reelshelf-trash/1-v3/movie.mkv"
	deletePreview, err := env.svc.PreviewDelete(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if deletePreview.SourcePath != secondTrash || deletePreview.TargetPath != nil {
		t.Fatalf("delete preview: %+v", deletePreview)
	}
	deleted, err := env.svc.Delete(context.Background(), id, confirmationFor(deletePreview))
	if err != nil {
		t.Fatal(err)
	}
	if !deleted.Deleted || deleted.ID != id {
		t.Fatalf("delete result: %+v", deleted)
	}
	if _, err := os.Stat(filepath.Join(env.root, secondTrash)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted file still present: %v", err)
	}
	var remaining int
	if err := env.db.QueryRow("SELECT count(*) FROM downloaded_files").Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("deleted record remains: %d, %v", remaining, err)
	}
	var historyStatus, historyPhase, historySource string
	var historyFileID int64
	if err := env.db.QueryRow(`SELECT status, phase, downloaded_file_id, source_path
		FROM operation_history WHERE type = ? ORDER BY id DESC LIMIT 1`, historyDownloadedDelete).
		Scan(&historyStatus, &historyPhase, &historyFileID, &historySource); err != nil {
		t.Fatal(err)
	}
	if historyStatus != "completed" || historyPhase != "db_applied" ||
		historyFileID != id || historySource != secondTrash {
		t.Fatalf("delete history snapshot: %s %s %d %s",
			historyStatus, historyPhase, historyFileID, historySource)
	}
	_, err = env.svc.PreviewDelete(context.Background(), id)
	expectDownloadedError(t, err, "DOWNLOADED_FILE_NOT_FOUND", 404)
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("rescan after delete failed: %v", err)
	}
	if count := fileCount(t, env.db); count != 0 {
		t.Fatalf("rescan after delete created records: %d", count)
	}
}

func TestTrashSameBasenamesAndRestoreConflictKeepsTrash(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "A/movie.mkv", "alpha")
	env.writeFile(t, "B/movie.mkv", "bravo")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	idA := fileIDByPath(t, env.db, "A/movie.mkv")
	idB := fileIDByPath(t, env.db, "B/movie.mkv")
	for _, id := range []int64{idA, idB} {
		preview, err := env.svc.PreviewTrash(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.svc.TrashFile(context.Background(), id, confirmationFor(preview)); err != nil {
			t.Fatal(err)
		}
	}
	state, err := env.svc.Trash(context.Background())
	if err != nil || len(state.Files) != 2 {
		t.Fatalf("trash entries: %+v, %v", state, err)
	}
	byID := make(map[int64]TrashEntryView)
	for _, entry := range state.Files {
		byID[entry.ID] = entry
	}
	if byID[idA].TrashRelativePath == byID[idB].TrashRelativePath {
		t.Fatalf("same basename reused trash path: %+v", state.Files)
	}
	if data, err := os.ReadFile(filepath.Join(env.root, byID[idA].TrashRelativePath)); err != nil || string(data) != "alpha" {
		t.Fatalf("A trash content: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(env.root, byID[idB].TrashRelativePath)); err != nil || string(data) != "bravo" {
		t.Fatalf("B trash content: %q, %v", data, err)
	}

	env.writeFile(t, "A/movie.mkv", "occupied")
	_, err = env.svc.PreviewRestore(context.Background(), idA)
	expectDownloadedError(t, err, "DOWNLOADED_FILE_CONFLICT", 409)
	// Прямой вызов с подтверждением также отклоняется без изменения корзины.
	rowA, err := env.svc.loadOperationFile(context.Background(), idA)
	if err != nil {
		t.Fatal(err)
	}
	opCtx, err := env.svc.operationContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_, err = env.svc.Restore(context.Background(), idA, OperationConfirmation{
		ExpectedVersion: rowA.version, FileIdentity: rowA.fileIdentity,
		RootIdentity: opCtx.rootIdentity,
	})
	expectDownloadedError(t, err, "DOWNLOADED_FILE_CONFLICT", 409)
	trashState, err := env.svc.Trash(context.Background())
	if err != nil || len(trashState.Files) != 2 {
		t.Fatalf("conflict removed trash entry: %+v, %v", trashState, err)
	}
	if data, err := os.ReadFile(filepath.Join(env.root, byID[idA].TrashRelativePath)); err != nil || string(data) != "alpha" {
		t.Fatalf("trash content changed on conflict: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(env.root, "A", "movie.mkv")); err != nil || string(data) != "occupied" {
		t.Fatalf("occupied target overwritten: %q, %v", data, err)
	}
	if err := os.Remove(filepath.Join(env.root, "A", "movie.mkv")); err != nil {
		t.Fatal(err)
	}
	restorePreview, err := env.svc.PreviewRestore(context.Background(), idA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.Restore(context.Background(), idA, confirmationFor(restorePreview)); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(env.root, "A", "movie.mkv")); err != nil || string(data) != "alpha" {
		t.Fatalf("restored A content: %q, %v", data, err)
	}
}

func TestDeleteRequiresTrashAllowsSafeIncompleteAndBlocksUnsafeFiles(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "Manual/movie.mkv.part", "partial")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	id := fileIDByPath(t, env.db, "Manual/movie.mkv.part")
	_, err := env.svc.PreviewDelete(context.Background(), id)
	expectDownloadedError(t, err, "DOWNLOADED_FILE_NOT_TRASHED", 409)

	trashPreview, err := env.svc.PreviewTrash(context.Background(), id)
	if err != nil {
		t.Fatalf("safe released incomplete file trash preview: %v", err)
	}
	trashed, err := env.svc.TrashFile(context.Background(), id, confirmationFor(trashPreview))
	if err != nil {
		t.Fatal(err)
	}
	if trashed.Completeness != "known_partial" {
		t.Fatalf("completeness changed during trash: %+v", trashed)
	}
	deletePreview, err := env.svc.PreviewDelete(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.Delete(context.Background(), id, confirmationFor(deletePreview)); err != nil {
		t.Fatalf("safe released incomplete file delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(env.root, ".reelshelf-trash")); err != nil {
		t.Fatalf("trash boundary removed unexpectedly: %v", err)
	}

	// Заменим файл в корзине: удаление не должно признаваться успешным.
	env.writeFile(t, "Manual/replace.mkv", "original")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	id = fileIDByPath(t, env.db, "Manual/replace.mkv")
	preview, err := env.svc.PreviewTrash(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.TrashFile(context.Background(), id, confirmationFor(preview)); err != nil {
		t.Fatal(err)
	}
	row, err := env.svc.loadOperationFile(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	trashRelative := row.trashRelativePath.String
	if err := os.Remove(filepath.Join(env.root, "Manual", "replace.mkv")); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env.root, filepath.FromSlash(trashRelative)), []byte("foreign-file"), 0644); err != nil {
		t.Fatal(err)
	}
	_, err = env.svc.PreviewDelete(context.Background(), id)
	expectDownloadedError(t, err, "DOWNLOADED_FILE_CHANGED", 409)
	var remaining int
	if err := env.db.QueryRow("SELECT count(*) FROM downloaded_files WHERE id = ?", id).Scan(&remaining); err != nil || remaining != 1 {
		t.Fatalf("replaced trash record disappeared: %d, %v", remaining, err)
	}
	if data, err := os.ReadFile(filepath.Join(env.root, filepath.FromSlash(trashRelative))); err != nil || string(data) != "foreign-file" {
		t.Fatalf("replaced trash file modified: %q, %v", data, err)
	}

	// Связанный незавершённый файл остаётся заблокированным.
	env.writeFile(t, "Torrent/partial.mkv.part", "part")
	hash := testHash(901)
	env.source.set(healthySnapshot(testTorrent(hash, "Torrent", env.root, 4,
		testFile(0, "Torrent/partial.mkv.part", 4, 2))), nil)
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	linkedID := fileIDByPath(t, env.db, "Torrent/partial.mkv.part")
	_, err = env.svc.PreviewTrash(context.Background(), linkedID)
	expectDownloadedError(t, err, "DOWNLOADED_FILE_IN_USE", 409)
}

func TestCleanupPreservesForeignFilesAndIncompleteDirectoryBoundary(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "Keep/Sub/movie.mkv", "movie")
	env.writeFile(t, "Keep/Sub/foreign.txt", "keep-me")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	id := fileIDByPath(t, env.db, "Keep/Sub/movie.mkv")
	preview, err := env.svc.PreviewTrash(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.TrashFile(context.Background(), id, confirmationFor(preview)); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(env.root, "Keep", "Sub", "foreign.txt")); err != nil || string(data) != "keep-me" {
		t.Fatalf("foreign file removed: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(env.root, "Keep", "Sub")); err != nil {
		t.Fatalf("non-empty directory removed: %v", err)
	}
	// Посторонний файл в служебной корзине не удаляется очисткой.
	foreignTrash := filepath.Join(env.root, ".reelshelf-trash", "foreign", "keep.mkv")
	if err := os.MkdirAll(filepath.Dir(foreignTrash), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(foreignTrash, []byte("foreign"), 0644); err != nil {
		t.Fatal(err)
	}
	restorePreview, err := env.svc.PreviewRestore(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.Restore(context.Background(), id, confirmationFor(restorePreview)); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(foreignTrash); err != nil || string(data) != "foreign" {
		t.Fatalf("foreign trash file removed: %q, %v", data, err)
	}
}

func TestDownloadedRenameCaseOnlyOnCaseSensitivePlatform(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "Dir/movie.mkv", "video")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	id := fileIDByPath(t, env.db, "Dir/movie.mkv")
	preview, err := env.svc.PreviewRename(context.Background(), id, "Movie.mkv")
	if err != nil {
		// На нечувствительной к регистру файловой системе допустим понятный
		// конфликт без обхода проверки цели.
		expectDownloadedError(t, err, "DOWNLOADED_FILE_CONFLICT", 409)
		return
	}
	if _, err := env.svc.Rename(context.Background(), id, RenameInput{
		Name: "Movie.mkv", ExpectedVersion: preview.ExpectedVersion,
		FileIdentity: preview.FileIdentity, RootIdentity: preview.RootIdentity,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(env.root, "Dir", "Movie.mkv")); err != nil {
		t.Fatalf("case-only target missing: %v", err)
	}
	var stored string
	if err := env.db.QueryRow("SELECT relative_path FROM downloaded_files WHERE id = ?", id).Scan(&stored); err != nil ||
		strings.TrimSpace(stored) != "Dir/Movie.mkv" {
		t.Fatalf("case-only rename index path: %q, %v", stored, err)
	}
}

func TestConcurrentOperationsOnSameFileSerializeThroughGate(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "Film/movie.mkv", "video")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	id := fileIDByPath(t, env.db, "Film/movie.mkv")
	preview, err := env.svc.PreviewRename(context.Background(), id, "first.mkv")
	if err != nil {
		t.Fatal(err)
	}
	var wait sync.WaitGroup
	results := make(chan error, 2)
	for _, name := range []string{"first.mkv", "second.mkv"} {
		wait.Add(1)
		go func(target string) {
			defer wait.Done()
			_, err := env.svc.Rename(context.Background(), id, RenameInput{
				Name: target, ExpectedVersion: preview.ExpectedVersion,
				FileIdentity: preview.FileIdentity, RootIdentity: preview.RootIdentity,
			})
			results <- err
		}(name)
	}
	wait.Wait()
	close(results)
	var successes, conflicts int
	for err := range results {
		if err == nil {
			successes++
			continue
		}
		var apiErr *Error
		if errors.As(err, &apiErr) && (apiErr.Code == "DOWNLOADED_VERSION_CONFLICT" ||
			apiErr.Code == "DOWNLOADED_FILE_CHANGED") {
			conflicts++
			continue
		}
		t.Fatalf("unexpected concurrent operation error: %v", err)
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("concurrent results: successes=%d conflicts=%d", successes, conflicts)
	}
	entries, err := os.ReadDir(filepath.Join(env.root, "Film"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("concurrent rename produced unexpected files: %v", entries)
	}
	var history int
	if err := env.db.QueryRow(`SELECT count(*) FROM operation_history
		WHERE type = ? AND status = 'completed'`, historyDownloadedRename).Scan(&history); err != nil || history != 1 {
		t.Fatalf("concurrent rename history: %d, %v", history, err)
	}
}

func TestUnselectedPartProtectedUntilReleaseThenTrashOrDisappear(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, &fakeSource{}, nil)
	part := env.writeFile(t, "Torrent/ignored.mkv.part", "partial")
	other := env.writeFile(t, "Torrent/other.mkv.part", "partial")
	file := testFile(0, "Torrent/ignored.mkv", 100, 7)
	file.Wanted = false
	env.source.set(healthySnapshot(testTorrent(testHash(912), "Torrent", env.root, 0, file)), nil)
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	id := fileIDByPath(t, env.db, "Torrent/ignored.mkv.part")
	_, err := env.svc.PreviewTrash(ctx, id)
	expectDownloadedError(t, err, "DOWNLOADED_FILE_IN_USE", 409)
	env.source.set(healthySnapshot(), nil)
	if err := os.Remove(other); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	state, err := env.svc.State(ctx)
	if err != nil || state.Total != 1 || len(state.Files) != 1 || state.Files[0].ID != id || state.Files[0].Usage != "free" || state.Files[0].Completeness != "known_partial" {
		t.Fatalf("released state: %+v %v", state, err)
	}
	preview, err := env.svc.PreviewTrash(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = env.svc.TrashFile(ctx, id, confirmationFor(preview)); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(part); !os.IsNotExist(err) {
		t.Fatalf("part remains: %v", err)
	}
	preview, err = env.svc.PreviewDelete(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = env.svc.Delete(ctx, id, confirmationFor(preview)); err != nil {
		t.Fatal(err)
	}
}
