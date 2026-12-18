package mediafiles

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestMutationsStayInsideMediaRoot(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	source := filepath.Join(root, "film.mkv")
	protected := filepath.Join(outside, "film.mkv")
	for path, content := range map[string]string{source: "movie", protected: "keep me"} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(outside, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := Move(root, source, filepath.Join(alias, "film.mkv")); err == nil {
		t.Error("move followed a directory symlink outside the root")
	}
	if err := os.Symlink(alias, filepath.Join(root, trashDirectory)); err != nil {
		t.Fatal(err)
	}
	if err := Delete(root, filepath.Join(root, trashDirectory, "film.mkv")); err == nil {
		t.Error("delete followed the trash symlink outside the root")
	}
	if err := Delete(root, source); err == nil {
		t.Error("delete accepted a file outside the trash")
	}
	for path, want := range map[string]string{source: "movie", protected: "keep me"} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Errorf("%s: got %q, %v; want %q", path, got, err, want)
		}
	}
}

func TestDirectoryCleanupPreservesNonEmptyDirectory(t *testing.T) {
	root := t.TempDir()
	parent := filepath.Join(root, trashDirectory, "entry")
	file := filepath.Join(parent, "film.mkv")
	if err := os.MkdirAll(parent, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("movie"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveEmptyDirectory(root, parent); err != nil {
		t.Fatal(err)
	}
	if err := Delete(root, parent); err == nil {
		t.Fatal("delete accepted a directory")
	}
	if err := Delete(root, file); err != nil {
		t.Fatal(err)
	}
	if err := Delete(root, parent); err == nil {
		t.Fatal("delete accepted an empty directory")
	}
	if err := RemoveEmptyDirectory(root, parent); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(parent); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stat after cleanup: %v", err)
	}
}
