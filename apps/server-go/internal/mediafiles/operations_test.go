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

func TestMoveRefusesExistingTargetWithoutOverwrite(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source.mkv")
	target := filepath.Join(root, "target.mkv")
	if err := os.WriteFile(source, []byte("source"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("target"), 0600); err != nil {
		t.Fatal(err)
	}
	err := Move(root, source, target)
	if !errors.Is(err, ErrTargetExists) {
		t.Fatalf("expected target conflict, got %v", err)
	}
	for path, want := range map[string]string{source: "source", target: "target"} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("%s changed: %q, %v", path, got, err)
		}
	}
}

func TestConcurrentMoveToSameTargetNeverOverwrites(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target.mkv")
	const workers = 8
	sources := make([]string, workers)
	contents := make([]string, workers)
	for i := range workers {
		sources[i] = filepath.Join(root, "source-"+string(rune('a'+i))+".mkv")
		contents[i] = "movie-" + string(rune('a'+i))
		if err := os.WriteFile(sources[i], []byte(contents[i]), 0600); err != nil {
			t.Fatal(err)
		}
	}
	start := make(chan struct{})
	results := make(chan error, workers)
	for i := range workers {
		go func(source string) {
			<-start
			results <- Move(root, source, target)
		}(sources[i])
	}
	close(start)
	winner := -1
	for range workers {
		err := <-results
		if err == nil {
			if winner != -1 {
				t.Fatal("more than one move succeeded")
			}
			for i, source := range sources {
				if _, statErr := os.Stat(source); errors.Is(statErr, fs.ErrNotExist) {
					winner = i
				}
			}
			continue
		}
		if !errors.Is(err, ErrTargetExists) && !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("unexpected conflict error: %v", err)
		}
	}
	if winner == -1 {
		t.Fatal("no move succeeded")
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != contents[winner] {
		t.Fatalf("target changed: %q, %v; want %q", got, err, contents[winner])
	}
	for i, source := range sources {
		if i == winner {
			if _, err := os.Stat(source); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("winner source still exists: %v", err)
			}
			continue
		}
		data, err := os.ReadFile(source)
		if err != nil || string(data) != contents[i] {
			t.Fatalf("loser source %d changed: %q, %v", i, data, err)
		}
	}
}
