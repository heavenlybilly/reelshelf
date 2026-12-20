package fileguard

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestPendingOperationsCoverHistoryImportsAndScans(t *testing.T) {
	db := openFileguardTestDB(t)
	ctx := context.Background()
	pending, err := HasPendingOperations(ctx, db)
	if err != nil || pending {
		t.Fatalf("fresh database has pending operations: %v, %v", pending, err)
	}
	if _, err := db.Exec(`INSERT INTO operation_history (type, title, status, created_at)
		VALUES ('rename', 'Переименование', 'running', 1)`); err != nil {
		t.Fatal(err)
	}
	if pending, err := HasPendingOperations(ctx, db); err != nil || !pending {
		t.Fatalf("running operation not detected: %v, %v", pending, err)
	}
	if _, err := db.Exec(`UPDATE operation_history SET status = 'completed', completed_at = 2`); err != nil {
		t.Fatal(err)
	}
	if pending, err := HasPendingOperations(ctx, db); err != nil || pending {
		t.Fatalf("completed operation still pending: %v, %v", pending, err)
	}
	if _, err := db.Exec(`INSERT INTO operation_history (type, title, status, created_at, phase)
		VALUES ('trash', 'Корзина', 'partial', 1, 'prepared')`); err != nil {
		t.Fatal(err)
	}
	operations, err := ListPendingOperations(ctx, db)
	if err != nil || len(operations) != 1 || operations[0].Source != "operation_history" ||
		operations[0].SourceRoot != RootMedia || operations[0].TargetRoot != RootMedia {
		t.Fatalf("partial operation: %+v, %v", operations, err)
	}
	if _, err := db.Exec(`UPDATE operation_history SET phase = 'rolled_back'`); err != nil {
		t.Fatal(err)
	}
	if pending, err := HasPendingOperations(ctx, db); err != nil || pending {
		t.Fatalf("resolved partial operation still pending: %v, %v", pending, err)
	}

	if _, err := db.Exec(`INSERT INTO file_imports
		(source_relative_path, target_relative_path, state, created_at, updated_at)
		VALUES ('downloads/film.mkv', 'Film (2016)/Film (2016).mkv', 'queued', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if pending, err := HasPendingOperations(ctx, db); err != nil || !pending {
		t.Fatalf("queued import not detected: %v, %v", pending, err)
	}
	operations, err = ListPendingOperations(ctx, db)
	if err != nil || len(operations) != 1 || operations[0].Source != "file_imports" ||
		operations[0].SourceRoot != RootDownloads || operations[0].TargetRoot != RootMedia {
		t.Fatalf("import operation roots: %+v, %v", operations, err)
	}
	if _, err := db.Exec(`UPDATE file_imports SET state = 'completed'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO download_scans
		(status, trigger, started_at, discovered_files, added_files, changed_files, missing_files, error_count)
		VALUES ('running', 'manual', 1, 0, 0, 0, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	if pending, err := HasPendingOperations(ctx, db); err != nil || !pending {
		t.Fatalf("running download scan not detected: %v, %v", pending, err)
	}
	if _, err := db.Exec(`UPDATE download_scans SET status = 'completed'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO library_scans
		(status, trigger, started_at, added_files, changed_files, removed_files, discovered_files, error_count)
		VALUES ('running', 'manual', 1, 0, 0, 0, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	if pending, err := HasPendingOperations(ctx, db); err != nil || !pending {
		t.Fatalf("running library scan not detected: %v, %v", pending, err)
	}
}

func TestPendingImportPathsAreScopedByRoot(t *testing.T) {
	db := openFileguardTestDB(t)
	roots, _ := testRoots(t)
	ctx := context.Background()
	sourceRelative := "source.mkv"
	targetRelative := "Target (2016)/Target (2016).mkv"
	sourcePath := filepath.Join(roots.Downloads, filepath.FromSlash(sourceRelative))
	targetPath := filepath.Join(roots.Media, filepath.FromSlash(targetRelative))
	writeTestFile(t, sourcePath, "downloads source")
	writeTestFile(t, targetPath, "media target")
	// Одинаковые относительные пути существуют в обоих настроенных корнях.
	writeTestFile(t, filepath.Join(roots.Media, filepath.FromSlash(sourceRelative)), "independent media file")
	writeTestFile(t, filepath.Join(roots.Downloads, filepath.FromSlash(targetRelative)), "independent downloads file")
	info, err := os.Lstat(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	sourceIdentity, err := FileIdentity(info)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO file_imports
		(source_relative_path, source_file_identity, target_relative_path, state, phase, created_at, updated_at)
		VALUES (?, ?, ?, 'queued', 'prepared', 1, 1)`,
		sourceRelative, sourceIdentity, targetRelative); err != nil {
		t.Fatal(err)
	}
	source := &fakeSafetySource{}
	for _, test := range []struct {
		name   string
		target Target
		want   string
	}{
		{
			name:   "import source",
			target: Target{Root: RootDownloads, RelativePath: sourceRelative},
			want:   UsageOperationInProgress,
		},
		{
			name:   "import target",
			target: Target{Root: RootMedia, RelativePath: targetRelative},
			want:   UsageOperationInProgress,
		},
		{
			name:   "same relative path in media root",
			target: Target{Root: RootMedia, RelativePath: sourceRelative},
			want:   UsageFree,
		},
		{
			name:   "target relative path in downloads root",
			target: Target{Root: RootDownloads, RelativePath: targetRelative},
			want:   UsageFree,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			usage, err := InspectFileUsage(ctx, db, source, roots, test.target)
			if err != nil || usage.State != test.want {
				t.Fatalf("usage: got %+v, want %s, err=%v", usage, test.want, err)
			}
		})
	}

	hardlink := filepath.Join(roots.Media, "hardlink-source.mkv")
	if err := os.Link(sourcePath, hardlink); err != nil {
		t.Fatal(err)
	}
	usage, err := InspectFileUsage(ctx, db, source, roots, Target{
		Root: RootMedia, RelativePath: "hardlink-source.mkv",
	})
	if err != nil || usage.State != UsageOperationInProgress {
		t.Fatalf("identity/hardlink of pending import source was released: %+v, %v", usage, err)
	}
}

func TestPendingLibraryOperationPathIsScopedToMediaRoot(t *testing.T) {
	db := openFileguardTestDB(t)
	roots, _ := testRoots(t)
	ctx := context.Background()
	relative := "same-name.mkv"
	writeTestFile(t, filepath.Join(roots.Media, filepath.FromSlash(relative)), "media video")
	writeTestFile(t, filepath.Join(roots.Downloads, filepath.FromSlash(relative)), "downloads video")
	if _, err := db.Exec(`INSERT INTO operation_history
		(type, title, status, created_at, source_path, target_path)
		VALUES ('rename', 'Переименование', 'running', 1, ?, 'renamed.mkv')`, relative); err != nil {
		t.Fatal(err)
	}
	source := &fakeSafetySource{}
	mediaUsage, err := InspectFileUsage(ctx, db, source, roots, Target{
		Root: RootMedia, RelativePath: relative,
	})
	if err != nil || mediaUsage.State != UsageOperationInProgress {
		t.Fatalf("pending library operation did not block media file: %+v, %v", mediaUsage, err)
	}
	downloadsUsage, err := InspectFileUsage(ctx, db, source, roots, Target{
		Root: RootDownloads, RelativePath: relative,
	})
	if err != nil || downloadsUsage.State != UsageFree {
		t.Fatalf("pending library operation blocked downloads file: %+v, %v", downloadsUsage, err)
	}
}
