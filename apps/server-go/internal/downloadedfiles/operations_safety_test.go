package downloadedfiles

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/mediafiles"
	"reelshelf/server/internal/storage"
)

func TestStage5RejectsReservedDestinationAfterPreview(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "Film/source.mkv", "video")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	id := fileIDByPath(t, env.db, "Film/source.mkv")
	preview, err := env.svc.PreviewRename(ctx, id, "reserved.mkv")
	if err != nil {
		t.Fatal(err)
	}
	env.source.set(healthySnapshot(testTorrent(testHash(910), "External", env.root, 0, testFile(0, "Film/reserved.mkv", 5, 0))), nil)
	_, err = env.svc.Rename(ctx, id, RenameInput{Name: "reserved.mkv", ExpectedVersion: preview.ExpectedVersion, FileIdentity: preview.FileIdentity, RootIdentity: preview.RootIdentity})
	expectDownloadedError(t, err, "DOWNLOADED_FILE_IN_USE", 409)
	if data, err := os.ReadFile(filepath.Join(env.root, "Film/source.mkv")); err != nil || string(data) != "video" {
		t.Fatalf("source changed: %q %v", data, err)
	}
	if _, err = os.Stat(filepath.Join(env.root, "Film/reserved.mkv")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reserved destination changed: %v", err)
	}
}

func TestStage5RecoveryWaitsForFreshRPCAndUnreservedDestination(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "Film/source.mkv", "video")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	id := fileIDByPath(t, env.db, "Film/source.mkv")
	row, err := env.svc.loadOperationFile(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	op, err := env.svc.operationContext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	opID, err := beginDownloadedOperation(ctx, env.db, operationIntent{Operation: operationRename, DownloadedFileID: id, ExpectedVersion: row.version, RootIdentity: op.rootIdentity, FileIdentity: row.fileIdentity, SourcePath: "Film/source.mkv", TargetPath: "Film/renamed.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	from, to := filepath.Join(env.root, "Film/source.mkv"), filepath.Join(env.root, "Film/renamed.mkv")
	if err = mediafiles.Move(env.root, from, to); err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []struct {
		snapshot downloads.SafetySnapshot
		err      error
	}{{downloads.SafetySnapshot{}, errors.New("offline")}, {healthySnapshot(testTorrent(testHash(911), "External", env.root, 0, testFile(0, "Film/source.mkv", 5, 0))), nil}} {
		env.source.set(scenario.snapshot, scenario.err)
		if err = env.svc.RecoverInterrupted(); err != nil {
			t.Fatal(err)
		}
		if _, err = os.Stat(from); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("recovery overwrote reserved source: %v", err)
		}
		if data, err := os.ReadFile(to); err != nil || string(data) != "video" {
			t.Fatalf("payload changed: %q %v", data, err)
		}
		var status string
		if err = env.db.QueryRow(`SELECT status FROM operation_history WHERE id=?`, opID).Scan(&status); err != nil || status != "partial" {
			t.Fatalf("expected pending recovery: %q %v", status, err)
		}
	}
	env.source.set(healthySnapshot(), nil)
	if err = env.svc.RecoverInterrupted(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(from); err != nil || string(data) != "video" {
		t.Fatalf("safe recovery did not restore: %q %v", data, err)
	}
}

func TestStage5RecoveryRejectsReplacementRootOnSameMount(t *testing.T) {
	ctx := context.Background()
	var mount string
	env := newTestEnv(t, &fakeSource{}, func(root string, _ *sql.DB) *storage.Guard {
		mount = root
		return storage.NewWithMountInfo(root, root, func() ([]storage.MountEntry, error) {
			return []storage.MountEntry{{ID: 1, Target: mount, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"}}, nil
		})
	})
	env.writeFile(t, "movie.mkv", "video")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	id := fileIDByPath(t, env.db, "movie.mkv")
	p, err := env.svc.PreviewTrash(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = env.svc.TrashFile(ctx, id, confirmationFor(p)); err != nil {
		t.Fatal(err)
	}
	row, err := env.svc.loadOperationFile(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	op, err := env.svc.operationContext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	opID, err := beginDownloadedOperation(ctx, env.db, operationIntent{Operation: operationDelete, DownloadedFileID: id, ExpectedVersion: row.version, RootIdentity: op.rootIdentity, FileIdentity: row.fileIdentity, SourcePath: row.trashRelativePath.String})
	if err != nil {
		t.Fatal(err)
	}
	old := env.root + "-original"
	if err = os.Rename(env.root, old); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(old)
	if err = os.Mkdir(env.root, 0755); err != nil {
		t.Fatal(err)
	}
	if err = env.svc.RecoverInterrupted(); err != nil {
		t.Fatal(err)
	}
	var status string
	if err = env.db.QueryRow(`SELECT status FROM operation_history WHERE id=?`, opID).Scan(&status); err != nil || status != "partial" {
		t.Fatalf("root substitution accepted: %q %v", status, err)
	}
	if _, err = os.Stat(filepath.Join(old, filepath.FromSlash(row.trashRelativePath.String))); err != nil {
		t.Fatal(err)
	}
}

func TestStage5CleanupPreservesReservedEmptyDirectory(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "Shared/old.mkv", "video")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	id := fileIDByPath(t, env.db, "Shared/old.mkv")
	env.source.set(healthySnapshot(testTorrent(testHash(912), "External", env.root, 0, testFile(0, "Shared/future.mkv", 5, 0))), nil)
	p, err := env.svc.PreviewTrash(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = env.svc.TrashFile(ctx, id, confirmationFor(p)); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(env.root, "Shared")); err != nil || !info.IsDir() {
		t.Fatalf("reserved directory removed: %v", err)
	}
}
