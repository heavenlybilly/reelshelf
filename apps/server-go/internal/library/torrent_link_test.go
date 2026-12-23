package library

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func insertDownloadJob(t *testing.T, fixture *operationFixture, hash, title string, year int, status string, mediaFileID any) {
	t.Helper()
	if _, err := fixture.db.Exec(`INSERT INTO legacy_download_jobs
		(hash, original_title, release_year, selected_file_index, selected_file_name,
		status, created_at, updated_at, media_file_id)
		VALUES (?, ?, ?, 0, ?, ?, 1, 1, ?)`,
		hash, title, year, "Film (2016).mkv", status, mediaFileID); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.db.Exec(`INSERT INTO legacy_download_job_files
		(download_hash, file_index, name, size_bytes, wanted) VALUES (?, 0, ?, 5, 1)`,
		hash, "Film (2016).mkv"); err != nil {
		t.Fatal(err)
	}
}

func expectLibraryError(t *testing.T, err error, code string) {
	t.Helper()
	var public *apiError
	if !errors.As(err, &public) || public.Code != code {
		t.Fatalf("expected %s, got %v", code, err)
	}
	if public.Message == "" {
		t.Fatalf("error %s has no explanation", code)
	}
}

func TestLibraryMutationsBlockedForActiveAndStoppedLibraryTorrent(t *testing.T) {
	hash := strings.Repeat("a", 40)
	fixture := newOperationFixture(t, false)
	insertDownloadJob(t, fixture, hash, "Film", 2016, "seeding_library", fixture.id)

	_, err := fixture.lib.Execute("rename", fixture.id, MovieInput{Title: "Renamed", Year: 2016})
	expectLibraryError(t, err, "MEDIA_TORRENT_ACTIVE")
	_, err = fixture.lib.Execute("trash", fixture.id, MovieInput{})
	expectLibraryError(t, err, "MEDIA_TORRENT_ACTIVE")
	if _, err := os.Stat(fixture.source); err != nil {
		t.Fatalf("blocked mutation changed file: %v", err)
	}

	// Остановленная, но сохранённая в Transmission задача остаётся
	// seeding_library до штатного завершения раздачи и продолжает блокировать.
	_, err = fixture.lib.Execute("rename", fixture.id, MovieInput{Title: "Renamed", Year: 2016})
	expectLibraryError(t, err, "MEDIA_TORRENT_ACTIVE")

	if _, err := fixture.db.Exec("UPDATE legacy_download_jobs SET status = 'completed' WHERE hash = ?", hash); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.lib.Execute("rename", fixture.id, MovieInput{Title: "Renamed", Year: 2016}); err != nil {
		t.Fatalf("rename after torrent completion failed: %v", err)
	}
}

func TestLibraryMutationsBlockedForFailedImportRetry(t *testing.T) {
	hash := strings.Repeat("b", 40)
	fixture := newOperationFixture(t, false)
	insertDownloadJob(t, fixture, hash, "Film", 2016, "error", nil)
	_, err := fixture.lib.Execute("rename", fixture.id, MovieInput{Title: "Renamed", Year: 2016})
	expectLibraryError(t, err, "MEDIA_IMPORT_INCOMPLETE")
	_, err = fixture.lib.Execute("trash", fixture.id, MovieInput{})
	expectLibraryError(t, err, "MEDIA_IMPORT_INCOMPLETE")
	if data, err := os.ReadFile(fixture.source); err != nil || string(data) != "video" {
		t.Fatalf("file changed by blocked operation: %q, %v", data, err)
	}
}

func TestHardlinkImportBlocksMutationsAndPreservesUserLinks(t *testing.T) {
	hash := strings.Repeat("c", 40)
	fixture := newOperationFixture(t, true)
	insertDownloadJob(t, fixture, hash, "Other", 2000, "seeding_library", nil)
	stageDir := filepath.Join(fixture.media, torrentStagingDirectory, hash, "nested")
	if err := os.MkdirAll(stageDir, 0755); err != nil {
		t.Fatal(err)
	}
	stageFile := filepath.Join(stageDir, "Film (2016).mkv")
	if err := os.Link(fixture.trash, stageFile); err != nil {
		t.Fatal(err)
	}
	userLink := filepath.Join(t.TempDir(), "user-copy.mkv")
	if err := os.Link(fixture.trash, userLink); err != nil {
		t.Fatal(err)
	}

	_, err := fixture.lib.Execute("delete", fixture.id, MovieInput{})
	expectLibraryError(t, err, "MEDIA_TORRENT_ACTIVE")
	if _, err := os.Stat(fixture.trash); err != nil {
		t.Fatalf("delete removed file despite active hardlink torrent: %v", err)
	}

	if _, err := fixture.db.Exec("UPDATE legacy_download_jobs SET status = 'completed' WHERE hash = ?", hash); err != nil {
		t.Fatal(err)
	}
	_, err = fixture.lib.Execute("delete", fixture.id, MovieInput{})
	expectLibraryError(t, err, "MEDIA_TORRENT_LINKED")

	if err := os.Remove(stageFile); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.lib.Execute("delete", fixture.id, MovieInput{}); err != nil {
		t.Fatalf("delete after hardlink cleanup failed: %v", err)
	}
	if _, err := os.Stat(fixture.trash); !os.IsNotExist(err) {
		t.Fatalf("trashed file still exists: %v", err)
	}
	if data, err := os.ReadFile(userLink); err != nil || string(data) != "video" {
		t.Fatalf("user hardlink was modified: %q, %v", data, err)
	}
}

func TestRestoreBlockedWhenTrashedFileBelongsToActiveJob(t *testing.T) {
	hash := strings.Repeat("d", 40)
	fixture := newOperationFixture(t, true)
	insertDownloadJob(t, fixture, hash, "Film", 2016, "seeding_library", fixture.id)
	_, err := fixture.lib.Execute("restore", fixture.id, MovieInput{})
	expectLibraryError(t, err, "MEDIA_TORRENT_ACTIVE")
	if _, err := os.Stat(fixture.trash); err != nil {
		t.Fatalf("blocked restore changed trash file: %v", err)
	}
	var trashedAt sql.NullInt64
	if err := fixture.db.QueryRow("SELECT trashed_at FROM media_files WHERE id = ?", fixture.id).Scan(&trashedAt); err != nil || !trashedAt.Valid {
		t.Fatalf("blocked restore changed record: %v, %v", trashedAt, err)
	}
}
