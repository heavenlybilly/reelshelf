package fileguard

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"reelshelf/server/internal/storage"
)

func TestPathValidationAndRootContainment(t *testing.T) {
	roots, root := testRoots(t)
	file := filepath.Join(roots.Downloads, "Film (2016)", "Film (2016).mkv")
	writeTestFile(t, file, "video")
	for _, invalid := range []string{"", "/abs", "../x", "a/../b", "a//b", "a/./b", `a\b`, "a\x00b"} {
		if _, err := ValidateRelativePath(invalid); !errors.Is(err, ErrInvalidRelativePath) {
			t.Errorf("relative path %q accepted: %v", invalid, err)
		}
	}
	clean, err := ValidateRelativePath("Film (2016)/Film (2016).mkv")
	if err != nil || clean != "Film (2016)/Film (2016).mkv" {
		t.Fatalf("valid path rejected: %q, %v", clean, err)
	}
	resolved, err := ResolvePath(roots.Downloads, "Film (2016)/Film (2016).mkv")
	if err != nil || resolved != file {
		t.Fatalf("resolve path: %q, %v", resolved, err)
	}
	future, err := ResolvePath(roots.Downloads, "Future (2020)/future.mkv")
	if err != nil || future != filepath.Join(roots.Downloads, "Future (2020)", "future.mkv") {
		t.Fatalf("future path: %q, %v", future, err)
	}
	if belongs, err := PathBelongsToRoot(roots.Downloads, file); err != nil || !belongs {
		t.Fatalf("file should belong to downloads root: %v, %v", belongs, err)
	}
	if belongs, err := PathBelongsToRoot(roots.Downloads, roots.Downloads); err != nil || belongs {
		t.Fatalf("root itself should not count as a file: %v, %v", belongs, err)
	}
	sibling := filepath.Join(root, "downloads-other", "film.mkv")
	if belongs, err := PathBelongsToRoot(roots.Downloads, sibling); err != nil || belongs {
		t.Fatalf("prefix sibling accepted: %v, %v", belongs, err)
	}

	outside := filepath.Join(root, "outside")
	writeTestFile(t, filepath.Join(outside, "secret.mkv"), "secret")
	if err := os.Symlink(outside, filepath.Join(roots.Downloads, "escape")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := ResolvePath(roots.Downloads, "escape/secret.mkv"); !errors.Is(err, ErrPathOutsideRoot) {
		t.Fatalf("symlink directory escape accepted: %v", err)
	}
	if belongs, err := PathBelongsToRoot(roots.Downloads, filepath.Join(roots.Downloads, "escape", "secret.mkv")); err != nil || belongs {
		t.Fatalf("symlink target accepted: %v, %v", belongs, err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.mkv"), filepath.Join(roots.Downloads, "alias.mkv")); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolvePath(roots.Downloads, "alias.mkv"); !errors.Is(err, ErrPathOutsideRoot) {
		t.Fatalf("symlink file accepted: %v", err)
	}

	db := openFileguardTestDB(t)
	if _, err := db.Exec(`UPDATE app_settings SET downloads_path = ?, media_path = ? WHERE id = 1`,
		roots.Downloads, roots.Media); err != nil {
		t.Fatal(err)
	}
	configured, err := LoadRoots(context.Background(), db)
	if err != nil || configured != roots {
		t.Fatalf("configured roots: %+v, %v", configured, err)
	}
	if _, err := ResolveConfiguredPath(context.Background(), db, RootDownloads, "Film (2016)/Film (2016).mkv"); err != nil {
		t.Fatalf("configured path rejected: %v", err)
	}
	if _, err := ResolveConfiguredPath(context.Background(), db, RootDownloads, "../media/escape.mkv"); !errors.Is(err, ErrInvalidRelativePath) {
		t.Fatalf("traversal accepted: %v", err)
	}
	if _, err := db.Exec("UPDATE app_settings SET media_path = NULL WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveConfiguredPath(context.Background(), db, RootMedia, "film.mkv"); !errors.Is(err, ErrRootNotConfigured) {
		t.Fatalf("missing root not detected: %v", err)
	}
}

func TestStorageCheckWrapsGuardIdentityAndNestedMounts(t *testing.T) {
	roots, root := testRoots(t)
	entry := storage.MountEntry{ID: 10, Target: root, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"}
	provider := func() ([]storage.MountEntry, error) {
		return []storage.MountEntry{entry}, nil
	}
	guard := storage.NewWithMountInfo(root, root, provider)
	if err := CheckStorage(guard, RootDownloads, roots.Downloads); err != nil {
		t.Fatalf("available mount rejected: %v", err)
	}
	if err := CheckStorage(guard, RootMedia, roots.Media); err != nil {
		t.Fatalf("available media mount rejected: %v", err)
	}
	if StorageIdentity(guard, RootDownloads) == "" || StorageIdentity(guard, RootMedia) == "" {
		t.Fatal("storage identity was not captured")
	}
	if err := CheckStorage(guard, RootKind("unknown"), roots.Downloads); !errors.Is(err, ErrRootNotConfigured) {
		t.Fatalf("unknown root kind accepted: %v", err)
	}
	if err := CheckStorage(guard, RootMedia, ""); !errors.Is(err, ErrRootNotConfigured) {
		t.Fatalf("empty root accepted: %v", err)
	}

	nestedMedia := filepath.Join(roots.Media, "nested")
	if err := os.Mkdir(nestedMedia, 0755); err != nil {
		t.Fatal(err)
	}
	nestedProvider := func() ([]storage.MountEntry, error) {
		return []storage.MountEntry{
			entry,
			{ID: 11, Target: nestedMedia, Device: "8:17", Root: "/", FSType: "ext4", Source: "/dev/sdb1"},
		}, nil
	}
	nestedGuard := storage.NewWithMountInfo(root, root, nestedProvider)
	err := CheckStorageTree(nestedGuard, RootMedia, nestedMedia)
	if !errors.Is(err, storage.ErrMountIdentityMismatch) || !IsStorageError(err) {
		t.Fatalf("nested mount not detected: %v", err)
	}
	var checkErr *StorageCheckError
	if !errors.As(err, &checkErr) || checkErr.Root != RootMedia {
		t.Fatalf("root kind lost in storage error: %v", err)
	}

	wrongProvider := func() ([]storage.MountEntry, error) {
		return []storage.MountEntry{{
			ID: 12, Target: root, Device: "8:17", Root: "/", FSType: "ext4", Source: "/dev/sdb1",
		}}, nil
	}
	wrongGuard := storage.NewWithIdentity(root, root, guard.MediaIdentity(), guard.DownloadsIdentity(), wrongProvider)
	if err := CheckStorage(wrongGuard, RootMedia, roots.Media); !errors.Is(err, storage.ErrMountIdentityMismatch) {
		t.Fatalf("different disk accepted: %v", err)
	}

	missingProvider := func() ([]storage.MountEntry, error) {
		return []storage.MountEntry{{ID: 1, Target: "/"}}, nil
	}
	missingGuard := storage.NewWithMountInfo(root, root, missingProvider)
	if err := CheckStorage(missingGuard, RootDownloads, roots.Downloads); !errors.Is(err, storage.ErrNotMounted) {
		t.Fatalf("missing mount accepted: %v", err)
	}
}
