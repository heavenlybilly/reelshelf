package mediascan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestScannerContract(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fixtures := map[string]StructureStatus{
		"Arrival (2016)/Arrival (2016).mkv":   Valid,
		"Дюна (2021)/Дюна (2021).MP4":         Valid,
		"Film (1887)/Film (1887).mkv":         Invalid,
		"Future (9999)/Future (9999).avi":     Invalid,
		"Other (2001)/wrong.mov":              Invalid,
		"plain.mp4":                           Unmatched,
		".hidden.mkv":                         Unmatched,
		"disk/Film (2000)/Film (2000).ts":     Unmatched,
		"disk/.reelshelf-torrents/nested.mkv": Unmatched,
	}
	write := func(name string) {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0644); err != nil {
			t.Fatal(err)
		}
		modified := time.Unix(1720000000, 123000000)
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	for name := range fixtures {
		write(name)
	}
	for _, name := range []string{"readme.txt", ".mkv", ".reelshelf-trash/deleted.mkv",
		"disk/.reelshelf-trash/deleted.mkv", ".reelshelf-torrents/staged.mkv"} {
		write(name)
	}
	for link, target := range map[string]string{"alias.mkv": "plain.mp4", "broken.mkv": "missing.mkv", "alias-dir": "disk"} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	result, err := Scan(context.Background(), root)
	if err != nil || len(result.Failures) != 0 || len(result.Discovered) != len(fixtures) {
		t.Fatalf("scan: %+v, %v", result, err)
	}
	for path, status := range fixtures {
		file, ok := result.Discovered[path]
		if !ok || file.StructureStatus != status || file.RelativePath != path ||
			file.OriginalFileName != filepath.Base(path) || file.SizeBytes != int64(len(path)) ||
			file.ModifiedAt != 1720000000123 {
			t.Errorf("unexpected file %q: %+v", path, file)
		}
		if status == Unmatched && (file.CanonicalTitle != nil || file.CanonicalYear != nil) {
			t.Errorf("unmatched file has canonical identity: %q", path)
		}
	}
	arrival := result.Discovered["Arrival (2016)/Arrival (2016).mkv"]
	if arrival.CanonicalTitle == nil || *arrival.CanonicalTitle != "Arrival" ||
		arrival.CanonicalYear == nil || *arrival.CanonicalYear != 2016 ||
		arrival.DisplayName != "Arrival (2016)" || arrival.Extension != ".mkv" {
		t.Fatalf("canonical identity: %+v", arrival)
	}
	if dune := result.Discovered["Дюна (2021)/Дюна (2021).MP4"]; dune.Extension != ".mp4" {
		t.Fatalf("case-insensitive extension: %+v", dune)
	}
	for path, code := range map[string]string{filepath.Join(root, "missing"): "ENOENT", filepath.Join(root, "plain.mp4"): "ENOTDIR"} {
		result, err := Scan(context.Background(), path)
		if err != nil || len(result.Discovered) != 0 || len(result.Failures) != 1 ||
			result.Failures[0].Code != code || result.Failures[0].RelativePath != "." {
			t.Errorf("invalid root: %+v %v", result, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Scan(ctx, root); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled scan: %v", err)
	}
}
