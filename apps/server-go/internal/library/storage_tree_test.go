package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"reelshelf/server/internal/storage"
)

func TestFileOperationsBlockedByNestedForeignMount(t *testing.T) {
	db := openLibraryTestDB(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(root, "media")
	sourceRelative := "Film (2016)/Film (2016).mkv"
	source := filepath.Join(media, filepath.FromSlash(sourceRelative))
	if err := os.MkdirAll(filepath.Dir(source), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("video"), 0644); err != nil {
		t.Fatal(err)
	}
	trashRelative := ".reelshelf-trash/20-1/Old (2000).mkv"
	trashFile := filepath.Join(media, filepath.FromSlash(trashRelative))
	if err := os.MkdirAll(filepath.Dir(trashFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(trashFile, []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE app_settings SET media_path = ? WHERE id = 1`, media); err != nil {
		t.Fatal(err)
	}
	movie, err := db.Exec(`INSERT INTO movies (original_title, release_year, created_at, updated_at)
		VALUES ('Film', 2016, 1, 1)`)
	if err != nil {
		t.Fatal(err)
	}
	movieID, _ := movie.LastInsertId()
	active, err := db.Exec(`INSERT INTO media_files
		(relative_path, display_name, original_file_name, extension, structure_status, movie_id,
		size_bytes, modified_at, discovered_at, last_seen_at)
		VALUES (?, 'Film', 'Film (2016).mkv', '.mkv', 'valid', ?, 5, 1, 1, 1)`, sourceRelative, movieID)
	if err != nil {
		t.Fatal(err)
	}
	activeID, _ := active.LastInsertId()
	trashed, err := db.Exec(`INSERT INTO media_files
		(relative_path, display_name, original_file_name, extension, structure_status, movie_id,
		size_bytes, modified_at, original_relative_path, trash_relative_path, trashed_at,
		discovered_at, last_seen_at)
		VALUES (?, 'Old', 'Old (2000).mkv', '.mkv', 'valid', NULL, 3, 1,
		'Old (2000)/Old (2000).mkv', ?, 2, 1, 1)`, trashRelative, trashRelative)
	if err != nil {
		t.Fatal(err)
	}
	trashID, _ := trashed.LastInsertId()

	nestedTarget := filepath.Join(media, "Film (2016)")
	trashMountTarget := filepath.Join(media, ".reelshelf-trash", "20-1")
	entries := []storage.MountEntry{
		{ID: 10, Target: root, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"},
		{ID: 11, Target: nestedTarget, Device: "8:17", Root: "/", FSType: "ext4", Source: "/dev/sdb1"},
		{ID: 12, Target: trashMountTarget, Device: "8:33", Root: "/", FSType: "ext4", Source: "/dev/sdc1"},
	}
	parent := entries[0]
	guard := storage.NewWithIdentity(root, "", parent.Identity(), "", func() ([]storage.MountEntry, error) {
		return entries, nil
	})
	lib, err := New(context.Background(), db, false, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	lib.SetStorage(guard)
	expectMismatch := func(action string, id int64, input MovieInput) {
		t.Helper()
		_, err := lib.Execute(action, id, input)
		var public *apiError
		if !errors.As(err, &public) || public.Code != "MEDIA_STORAGE_MISMATCH" {
			t.Fatalf("%s was not blocked by nested mount: %v", action, err)
		}
	}
	expectMismatch("rename", activeID, MovieInput{Title: "Renamed", Year: 2016})
	if data, err := os.ReadFile(source); err != nil || string(data) != "video" {
		t.Fatalf("rename changed nested file: %q, %v", data, err)
	}
	expectMismatch("trash", activeID, MovieInput{})
	if data, err := os.ReadFile(source); err != nil || string(data) != "video" {
		t.Fatalf("trash changed nested file: %q, %v", data, err)
	}
	expectMismatch("delete", trashID, MovieInput{})
	if data, err := os.ReadFile(trashFile); err != nil || string(data) != "old" {
		t.Fatalf("delete removed file from nested trash mount: %q, %v", data, err)
	}
	expectMismatch("restore", trashID, MovieInput{})
	if _, err := os.Stat(trashFile); err != nil {
		t.Fatalf("restore changed nested trash file: %v", err)
	}
}
