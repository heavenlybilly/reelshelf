package library

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestLibraryFileErrorsAreTranslatedClearly(t *testing.T) {
	cases := []struct {
		err    error
		code   string
		status int
	}{
		{&os.PathError{Op: "rename", Path: "film.mkv", Err: syscall.ENOSPC}, "MEDIA_NO_SPACE", 507},
		{&os.PathError{Op: "link", Path: "film.mkv", Err: syscall.EDQUOT}, "MEDIA_NO_SPACE", 507},
		{&os.PathError{Op: "rename", Path: "film.mkv", Err: syscall.EACCES}, "MEDIA_ACCESS_DENIED", 403},
		{&os.PathError{Op: "link", Path: "film.mkv", Err: syscall.EPERM}, "MEDIA_ACCESS_DENIED", 403},
	}
	for _, tc := range cases {
		var public *apiError
		err := mapFileError(tc.err)
		if !errors.As(err, &public) || public.Code != tc.code || public.Status != tc.status || public.Message == "" {
			t.Errorf("%v -> %v", tc.err, err)
		}
	}
}

func TestRenameAccessDeniedPreservesFileAndRecord(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permission checks")
	}
	fixture := newOperationFixture(t, false)
	if err := os.Chmod(fixture.media, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(fixture.media, 0755) })
	_, err := fixture.lib.Execute("rename", fixture.id, MovieInput{Title: "Renamed", Year: 2016})
	expectLibraryError(t, err, "MEDIA_ACCESS_DENIED")
	if data, readErr := os.ReadFile(fixture.source); readErr != nil || string(data) != "video" {
		t.Fatalf("source changed after failed rename: %q, %v", data, readErr)
	}
	var relative string
	if err := fixture.db.QueryRow("SELECT relative_path FROM media_files WHERE id = ?", fixture.id).Scan(&relative); err != nil || relative != fixture.relative {
		t.Fatalf("record changed after failed rename: %q, %v", relative, err)
	}
	if err := os.Chmod(fixture.media, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.lib.Execute("rename", fixture.id, MovieInput{Title: "Renamed", Year: 2016}); err != nil {
		t.Fatalf("rename did not recover after permission fix: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fixture.media, "Renamed (2016)", "Renamed (2016).mkv")); err != nil {
		t.Fatalf("renamed file missing: %v", err)
	}
}
