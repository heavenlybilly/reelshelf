package downloads

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestDownloadFileErrorsAreTranslatedClearly(t *testing.T) {
	cases := []struct {
		err    error
		code   string
		status int
	}{
		{&os.PathError{Op: "link", Path: "film.mkv", Err: syscall.ENOSPC}, "DOWNLOADS_NO_SPACE", 507},
		{&os.PathError{Op: "mkdir", Path: "film", Err: syscall.EDQUOT}, "DOWNLOADS_NO_SPACE", 507},
		{&os.PathError{Op: "open", Path: "film", Err: syscall.EACCES}, "DOWNLOADS_ACCESS_DENIED", 403},
		{&os.PathError{Op: "link", Path: "film.mkv", Err: syscall.EPERM}, "DOWNLOADS_ACCESS_DENIED", 403},
	}
	for _, tc := range cases {
		var public *Error
		err := mapFileError(tc.err)
		if !errors.As(err, &public) || public.Code != tc.code || public.Status != tc.status || public.Message == "" {
			t.Errorf("%v -> %v", tc.err, err)
		}
	}
	known := &Error{"KNOWN", "known", 409}
	if mapped := mapFileError(known); mapped != known {
		t.Fatalf("existing public error was replaced: %v", mapped)
	}
}

func TestDownloadsViewUsesActualFilesystemFreeSpace(t *testing.T) {
	db := openDownloadsTestDB(t)
	downloadsDir, mediaDir := t.TempDir(), t.TempDir()
	downloadsDir, err := filepath.EvalSymlinks(downloadsDir)
	if err != nil {
		t.Fatal(err)
	}
	mediaDir, err = filepath.EvalSymlinks(mediaDir)
	if err != nil {
		t.Fatal(err)
	}
	configureDownloadsPaths(t, db, downloadsDir, mediaDir)
	service := &Service{DB: db, Client: newFakeClient(&fakeTransmission{})}
	state := service.View(context.Background())
	expected, err := filesystemFreeSpace(downloadsDir)
	if err != nil {
		t.Fatal(err)
	}
	actual, ok := state.Connection["freeSpaceBytes"].(int64)
	if !ok || actual != expected {
		t.Fatalf("freeSpaceBytes = %v, want actual filesystem value %d", state.Connection["freeSpaceBytes"], expected)
	}
}

func TestAddAccessDeniedRecordedWithoutTouchingTransmission(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permission checks")
	}
	db := openDownloadsTestDB(t)
	downloadsDir, mediaDir := t.TempDir(), t.TempDir()
	downloadsDir, err := filepath.EvalSymlinks(downloadsDir)
	if err != nil {
		t.Fatal(err)
	}
	mediaDir, err = filepath.EvalSymlinks(mediaDir)
	if err != nil {
		t.Fatal(err)
	}
	configureDownloadsPaths(t, db, downloadsDir, mediaDir)
	if err := os.Chmod(downloadsDir, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(downloadsDir, 0755) })
	torrent, hash := makeTestTorrent(t, "movie.mkv", 5)
	fake := &fakeTransmission{}
	service := &Service{DB: db, Client: newFakeClient(fake)}
	_, err = service.Add(context.Background(), AddDownload{
		Hash: hash, Title: "Film", Year: 2016, Index: 0, Torrent: torrent,
	})
	var public *Error
	if !errors.As(err, &public) || public.Code != "DOWNLOADS_ACCESS_DENIED" {
		t.Fatalf("expected access denied, got %v", err)
	}
	if methods := fake.methodList(); len(methods) != 0 {
		t.Fatalf("Transmission was called despite directory failure: %v", methods)
	}
	var jobs int
	if err := db.QueryRow("SELECT count(*) FROM download_jobs").Scan(&jobs); err != nil || jobs != 0 {
		t.Fatalf("failed add left a job: %d, %v", jobs, err)
	}
	if err := os.Chmod(downloadsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Add(context.Background(), AddDownload{
		Hash: hash, Title: "Film", Year: 2016, Index: 0, Torrent: torrent,
	}); err != nil {
		t.Fatalf("add did not recover after fixing permissions: %v", err)
	}
}
