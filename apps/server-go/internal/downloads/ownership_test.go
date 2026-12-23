package downloads

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeTestTorrent(t *testing.T, name string, length int) ([]byte, string) {
	t.Helper()
	info := fmt.Sprintf("d6:lengthi%de4:name%d:%se", length, len(name), name)
	data := []byte("d4:info" + info + "e")
	sum := sha1.Sum([]byte(info))
	return data, hex.EncodeToString(sum[:])
}

func TestReserveTaskDirectoryRejectsForeignFiles(t *testing.T) {
	root := t.TempDir()
	name := "release"
	dir := filepath.Join(root, name)
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	userFile := filepath.Join(dir, "user.txt")
	if err := os.WriteFile(userFile, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	var public *Error
	if err := ReserveTaskDirectory(root, name, strings.Repeat("a", 40)); !errors.As(err, &public) || public.Code != "DOWNLOAD_DIRECTORY_CONFLICT" {
		t.Fatalf("expected directory conflict: %v", err)
	}
	if data, err := os.ReadFile(userFile); err != nil || string(data) != "keep" {
		t.Fatalf("user file changed: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(dir, ownerMarker)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("foreign directory marker: %v", err)
	}
}

func TestReserveTaskDirectoryPreventsConflictingOwnersAndIsIdempotent(t *testing.T) {
	root := t.TempDir()
	first, second := strings.Repeat("a", 40), strings.Repeat("b", 40)
	if err := ReserveTaskDirectory(root, "release", first); err != nil {
		t.Fatal(err)
	}
	if err := ReserveTaskDirectory(root, "release", first); err != nil {
		t.Fatal(err)
	}
	var public *Error
	if err := ReserveTaskDirectory(root, "release", second); !errors.As(err, &public) || public.Code != "DOWNLOAD_DIRECTORY_CONFLICT" {
		t.Fatalf("expected owner conflict: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "release", ownerMarker))
	if err != nil || strings.TrimSpace(string(data)) != first {
		t.Fatalf("owner marker changed: %q, %v", data, err)
	}
}

func TestReserveTaskDirectoryRejectsSymlink(t *testing.T) {
	root, foreign := t.TempDir(), t.TempDir()
	if err := os.Symlink(foreign, filepath.Join(root, "release")); err != nil {
		t.Fatal(err)
	}
	var public *Error
	if err := ReserveTaskDirectory(root, "release", strings.Repeat("a", 40)); !errors.As(err, &public) || public.Code != "DOWNLOAD_DIRECTORY_UNSAFE" {
		t.Fatalf("expected unsafe directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(foreign, ownerMarker)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker created elsewhere: %v", err)
	}
}
