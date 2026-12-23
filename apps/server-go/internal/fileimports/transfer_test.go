package fileimports

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"reelshelf/server/internal/downloadedfiles"
	"reelshelf/server/internal/fileguard"
)

func transferFixture(t *testing.T, crossDevice bool) (Preview, string, string) {
	t.Helper()
	source := t.TempDir()
	media := t.TempDir()
	if crossDevice {
		var err error
		media, err = os.MkdirTemp("/dev/shm", "reelshelf-import-test-")
		if err != nil {
			t.Skipf("no second filesystem: %v", err)
		}
		t.Cleanup(func() { os.RemoveAll(media) })
	}
	path := filepath.Join(source, "source.mkv")
	if err := os.WriteFile(path, []byte("video content"), 0644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := fileguard.FileIdentity(info)
	if err != nil {
		t.Fatal(err)
	}
	return Preview{Source: downloadedfiles.ImportSource{RootPath: source, RelativePath: "source.mkv", SizeBytes: info.Size(), FileIdentity: identity}, TargetPath: "Film (2020)/Film (2020).mkv"}, media, path
}
func TestPhysicalTransfer(t *testing.T) {
	for _, cross := range []bool{false, true} {
		name := "same-device"
		if cross {
			name = "cross-device"
		}
		t.Run(name, func(t *testing.T) {
			p, media, source := transferFixture(t, cross)
			target := filepath.Join(media, p.TargetPath)
			check := func() error { return nil }
			var progress int64
			committed := false
			receipt, err := transferFiles(context.Background(), p, media, check, check, func(n int64) { progress = n }, func(r TransferReceipt) error {
				if data, err := os.ReadFile(source); err != nil || string(data) != "video content" {
					t.Fatalf("source before commit: %s %v", data, err)
				}
				if data, err := os.ReadFile(target); err != nil || string(data) != "video content" {
					t.Fatalf("target before commit: %s %v", data, err)
				}
				committed = true
				return nil
			})
			if err != nil || !committed || receipt.Copied != cross || progress != p.Source.SizeBytes {
				t.Fatalf("transfer: %+v %v %v %d", receipt, err, committed, progress)
			}
			if _, err = os.Stat(source); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("source remains: %v", err)
			}
			entries, err := os.ReadDir(filepath.Dir(target))
			if err != nil || len(entries) != 1 {
				t.Fatalf("temporary files remain: %v %v", entries, err)
			}
		})
	}
}
func TestTransferFailureRetainsSource(t *testing.T) {
	for _, name := range []string{"commit", "collision", "cancel", "changed"} {
		t.Run(name, func(t *testing.T) {
			p, media, source := transferFixture(t, true)
			target := filepath.Join(media, p.TargetPath)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			check := func() error { return nil }
			failure := errors.New("commit failed")
			progress := func(int64) {
				switch name {
				case "cancel":
					cancel()
				case "collision":
					if err := os.WriteFile(target, []byte("foreign"), 0644); err != nil {
						t.Fatal(err)
					}
				case "changed":
					if err := os.WriteFile(source, []byte("changed"), 0644); err != nil {
						t.Fatal(err)
					}
				}
			}
			receipt, err := transferFiles(ctx, p, media, check, check, progress, func(TransferReceipt) error { return failure })
			if err == nil {
				t.Fatal("expected failure")
			}
			if _, err := os.Stat(source); err != nil {
				t.Fatal(err)
			}
			if name == "commit" {
				if receipt.TargetIdentity == "" || !errors.Is(err, failure) {
					t.Fatalf("receipt: %+v %v", receipt, err)
				}
			} else if receipt.TargetIdentity != "" {
				t.Fatalf("unexpected publication: %+v", receipt)
			}
			if name == "collision" {
				data, err := os.ReadFile(target)
				if err != nil || string(data) != "foreign" {
					t.Fatalf("foreign target: %s %v", data, err)
				}
			}
			entries, err := os.ReadDir(filepath.Dir(target))
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if entry.Name() != filepath.Base(target) {
					t.Fatalf("temporary file left: %s", entry.Name())
				}
			}
		})
	}
}

func TestTransferCommitCannotDeleteReplacement(t *testing.T) {
	p, media, source := transferFixture(t, false)
	check := func() error { return nil }
	receipt, err := transferFiles(context.Background(), p, media, check, check, nil, func(TransferReceipt) error {
		if err := os.Remove(source); err != nil {
			return err
		}
		return os.WriteFile(source, []byte("replacement"), 0644)
	})
	if err == nil || receipt.TargetIdentity == "" {
		t.Fatalf("expected reconciliation: %+v %v", receipt, err)
	}
	if data, err := os.ReadFile(source); err != nil || string(data) != "replacement" {
		t.Fatalf("replacement lost: %s %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(media, p.TargetPath)); err != nil || string(data) != "video content" {
		t.Fatalf("published data lost: %s %v", data, err)
	}
}

func TestStage6DTransferDiskFull(t *testing.T) {
	media, err := os.MkdirTemp("/reelshelf-import-full", "case-")
	if err != nil {
		t.Skipf("bounded Docker tmpfs unavailable: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(media) })
	p, _, source := transferFixture(t, false)
	content := make([]byte, 256*1024)
	if err = os.WriteFile(source, content, 0644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	p.Source.SizeBytes = info.Size()
	p.Source.FileIdentity, err = fileguard.FileIdentity(info)
	if err != nil {
		t.Fatal(err)
	}
	check := func() error { return nil }
	receipt, err := transferFiles(context.Background(), p, media, check, check, nil, func(TransferReceipt) error { t.Fatal("commit on full storage"); return nil })
	if !errors.Is(err, syscall.ENOSPC) || receipt.TargetIdentity != "" {
		t.Fatalf("receipt %+v error %v", receipt, err)
	}
	if info, err = os.Stat(source); err != nil || info.Size() != int64(len(content)) {
		t.Fatalf("source lost: %v %v", info, err)
	}
	entries, err := os.ReadDir(filepath.Join(media, filepath.Dir(p.TargetPath)))
	if err != nil || len(entries) != 0 {
		t.Fatalf("partial target remains: %v %v", entries, err)
	}
}
