package downloadedfiles

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"reelshelf/server/internal/fileguard"
	"reelshelf/server/internal/mediafiles"
	"reelshelf/server/internal/storage"
)

func TestRecoveryRollsBackInterruptedMovesAndCompletesDelete(t *testing.T) {
	t.Run("rename", func(t *testing.T) {
		env := newTestEnv(t, &fakeSource{}, nil)
		env.writeFile(t, "Film/movie.mkv", "video")
		if err := env.svc.WaitForScan("manual"); err != nil {
			t.Fatal(err)
		}
		id := fileIDByPath(t, env.db, "Film/movie.mkv")
		row, err := env.svc.loadOperationFile(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		opCtx, err := env.svc.operationContext(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		opID, err := beginDownloadedOperation(context.Background(), env.db, operationIntent{
			Operation: operationRename, DownloadedFileID: id, ExpectedVersion: row.version,
			RootIdentity: opCtx.rootIdentity, FileIdentity: row.fileIdentity,
			SourcePath: "Film/movie.mkv", TargetPath: "Film/renamed.mkv",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := mediafiles.Move(env.root,
			filepath.Join(env.root, "Film", "movie.mkv"),
			filepath.Join(env.root, "Film", "renamed.mkv")); err != nil {
			t.Fatal(err)
		}
		if err := env.svc.RecoverInterrupted(); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(filepath.Join(env.root, "Film", "movie.mkv")); err != nil || string(data) != "video" {
			t.Fatalf("source not restored: %q, %v", data, err)
		}
		if _, err := os.Stat(filepath.Join(env.root, "Film", "renamed.mkv")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("target remained: %v", err)
		}
		var status, phase string
		if err := env.db.QueryRow("SELECT status, phase FROM operation_history WHERE id = ?", opID).
			Scan(&status, &phase); err != nil || status != "error" || phase != "rolled_back" {
			t.Fatalf("operation after rollback: %q %q %v", status, phase, err)
		}
	})

	t.Run("trash", func(t *testing.T) {
		env := newTestEnv(t, &fakeSource{}, nil)
		env.writeFile(t, "Film/movie.mkv", "video")
		if err := env.svc.WaitForScan("manual"); err != nil {
			t.Fatal(err)
		}
		id := fileIDByPath(t, env.db, "Film/movie.mkv")
		row, err := env.svc.loadOperationFile(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		opCtx, err := env.svc.operationContext(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		target := ".reelshelf-trash/1-v1/movie.mkv"
		opID, err := beginDownloadedOperation(context.Background(), env.db, operationIntent{
			Operation: operationTrash, DownloadedFileID: id, ExpectedVersion: row.version,
			RootIdentity: opCtx.rootIdentity, FileIdentity: row.fileIdentity,
			SourcePath: "Film/movie.mkv", TargetPath: target,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := mediafiles.Move(env.root,
			filepath.Join(env.root, "Film", "movie.mkv"),
			filepath.Join(env.root, filepath.FromSlash(target))); err != nil {
			t.Fatal(err)
		}
		if err := env.svc.RecoverInterrupted(); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(filepath.Join(env.root, "Film", "movie.mkv")); err != nil || string(data) != "video" {
			t.Fatalf("trash rollback source: %q, %v", data, err)
		}
		if _, err := os.Stat(filepath.Join(env.root, filepath.FromSlash(target))); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("trash target remained: %v", err)
		}
		var trashedAt sql.NullInt64
		if err := env.db.QueryRow("SELECT trashed_at FROM downloaded_files WHERE id = ?", id).Scan(&trashedAt); err != nil || trashedAt.Valid {
			t.Fatalf("record trashed after rollback: %v, %v", trashedAt, err)
		}
		var status, phase string
		if err := env.db.QueryRow("SELECT status, phase FROM operation_history WHERE id = ?", opID).
			Scan(&status, &phase); err != nil || status != "error" || phase != "rolled_back" {
			t.Fatalf("operation after rollback: %q %q %v", status, phase, err)
		}
	})

	t.Run("restore", func(t *testing.T) {
		env := newTestEnv(t, &fakeSource{}, nil)
		env.writeFile(t, "Film/movie.mkv", "video")
		if err := env.svc.WaitForScan("manual"); err != nil {
			t.Fatal(err)
		}
		id := fileIDByPath(t, env.db, "Film/movie.mkv")
		preview, err := env.svc.PreviewTrash(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.svc.TrashFile(context.Background(), id, confirmationFor(preview)); err != nil {
			t.Fatal(err)
		}
		row, err := env.svc.loadOperationFile(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		opCtx, err := env.svc.operationContext(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		source := row.trashRelativePath.String
		opID, err := beginDownloadedOperation(context.Background(), env.db, operationIntent{
			Operation: operationRestore, DownloadedFileID: id, ExpectedVersion: row.version,
			RootIdentity: opCtx.rootIdentity, FileIdentity: row.fileIdentity,
			SourcePath: source, TargetPath: row.originalRelativePath.String,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := mediafiles.Move(env.root,
			filepath.Join(env.root, filepath.FromSlash(source)),
			filepath.Join(env.root, "Film", "movie.mkv")); err != nil {
			t.Fatal(err)
		}
		if err := env.svc.RecoverInterrupted(); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(filepath.Join(env.root, filepath.FromSlash(source))); err != nil || string(data) != "video" {
			t.Fatalf("file not returned to trash: %q, %v", data, err)
		}
		if _, err := os.Stat(filepath.Join(env.root, "Film", "movie.mkv")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("restored target remained: %v", err)
		}
		var trashedAt sql.NullInt64
		if err := env.db.QueryRow("SELECT trashed_at FROM downloaded_files WHERE id = ?", id).Scan(&trashedAt); err != nil || !trashedAt.Valid {
			t.Fatalf("record active after restore rollback: %v, %v", trashedAt, err)
		}
		var status, phase string
		if err := env.db.QueryRow("SELECT status, phase FROM operation_history WHERE id = ?", opID).
			Scan(&status, &phase); err != nil || status != "error" || phase != "rolled_back" {
			t.Fatalf("operation after rollback: %q %q %v", status, phase, err)
		}
	})

	t.Run("delete completed when missing after saved intent", func(t *testing.T) {
		env := newTestEnv(t, &fakeSource{}, nil)
		env.writeFile(t, "Film/movie.mkv", "video")
		if err := env.svc.WaitForScan("manual"); err != nil {
			t.Fatal(err)
		}
		id := fileIDByPath(t, env.db, "Film/movie.mkv")
		preview, err := env.svc.PreviewTrash(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.svc.TrashFile(context.Background(), id, confirmationFor(preview)); err != nil {
			t.Fatal(err)
		}
		row, err := env.svc.loadOperationFile(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		opCtx, err := env.svc.operationContext(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		opID, err := beginDownloadedOperation(context.Background(), env.db, operationIntent{
			Operation: operationDelete, DownloadedFileID: id, ExpectedVersion: row.version,
			RootIdentity: opCtx.rootIdentity, FileIdentity: row.fileIdentity,
			SourcePath: row.trashRelativePath.String,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(env.root, filepath.FromSlash(row.trashRelativePath.String))); err != nil {
			t.Fatal(err)
		}
		if err := env.svc.RecoverInterrupted(); err != nil {
			t.Fatal(err)
		}
		var remaining int
		if err := env.db.QueryRow("SELECT count(*) FROM downloaded_files WHERE id = ?", id).Scan(&remaining); err != nil || remaining != 0 {
			t.Fatalf("delete record not completed: %d, %v", remaining, err)
		}
		var status, phase string
		if err := env.db.QueryRow("SELECT status, phase FROM operation_history WHERE id = ?", opID).
			Scan(&status, &phase); err != nil || status != "completed" || phase != "db_applied" {
			t.Fatalf("delete recovery state: %q %q %v", status, phase, err)
		}
	})
}

func TestRecoveryDeferredWhenStorageUnavailableOrSubstituted(t *testing.T) {
	t.Run("missing root", func(t *testing.T) {
		env := newTestEnv(t, &fakeSource{}, nil)
		env.writeFile(t, "Film/movie.mkv", "video")
		if err := env.svc.WaitForScan("manual"); err != nil {
			t.Fatal(err)
		}
		id := fileIDByPath(t, env.db, "Film/movie.mkv")
		preview, err := env.svc.PreviewTrash(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.svc.TrashFile(context.Background(), id, confirmationFor(preview)); err != nil {
			t.Fatal(err)
		}
		row, err := env.svc.loadOperationFile(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		opCtx, err := env.svc.operationContext(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		opID, err := beginDownloadedOperation(context.Background(), env.db, operationIntent{
			Operation: operationDelete, DownloadedFileID: id, ExpectedVersion: row.version,
			RootIdentity: opCtx.rootIdentity, FileIdentity: row.fileIdentity,
			SourcePath: row.trashRelativePath.String,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(env.root, filepath.FromSlash(row.trashRelativePath.String))); err != nil {
			t.Fatal(err)
		}
		offline := env.root + "-offline"
		if err := os.Rename(env.root, offline); err != nil {
			t.Fatal(err)
		}
		if err := env.svc.RecoverInterrupted(); err != nil {
			t.Fatal(err)
		}
		var status, phase string
		if err := env.db.QueryRow("SELECT status, phase FROM operation_history WHERE id = ?", opID).
			Scan(&status, &phase); err != nil || status != "partial" || phase != "prepared" {
			t.Fatalf("offline recovery state: %q %q %v", status, phase, err)
		}
		var remaining int
		if err := env.db.QueryRow("SELECT count(*) FROM downloaded_files WHERE id = ?", id).Scan(&remaining); err != nil || remaining != 1 {
			t.Fatalf("offline recovery changed record: %d, %v", remaining, err)
		}
		if _, err := os.Stat(env.root); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("recovery created missing root: %v", err)
		}
		if err := os.Rename(offline, env.root); err != nil {
			t.Fatal(err)
		}
		if err := env.svc.RecoverInterrupted(); err != nil {
			t.Fatal(err)
		}
		if err := env.db.QueryRow("SELECT status, phase FROM operation_history WHERE id = ?", opID).
			Scan(&status, &phase); err != nil || status != "completed" || phase != "db_applied" {
			t.Fatalf("online recovery state: %q %q %v", status, phase, err)
		}
		if err := env.db.QueryRow("SELECT count(*) FROM downloaded_files WHERE id = ?", id).Scan(&remaining); err != nil || remaining != 0 {
			t.Fatalf("online recovery did not delete record: %d, %v", remaining, err)
		}
	})

	t.Run("substituted volume", func(t *testing.T) {
		var mu sync.Mutex
		mountRoot := ""
		mismatch := false
		provider := func() ([]storage.MountEntry, error) {
			mu.Lock()
			defer mu.Unlock()
			entry := storage.MountEntry{ID: 10, Target: mountRoot, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"}
			if mismatch {
				entry.Device, entry.Source = "8:2", "/dev/sdb1"
			}
			return []storage.MountEntry{entry}, nil
		}
		env := newTestEnv(t, &fakeSource{}, func(root string, _ *sql.DB) *storage.Guard {
			mountRoot = root
			return storage.NewWithMountInfo(root, root, provider)
		})
		env.writeFile(t, "Film/movie.mkv", "video")
		if err := env.svc.WaitForScan("manual"); err != nil {
			t.Fatal(err)
		}
		id := fileIDByPath(t, env.db, "Film/movie.mkv")
		preview, err := env.svc.PreviewTrash(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.svc.TrashFile(context.Background(), id, confirmationFor(preview)); err != nil {
			t.Fatal(err)
		}
		row, err := env.svc.loadOperationFile(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		opCtx, err := env.svc.operationContext(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		opID, err := beginDownloadedOperation(context.Background(), env.db, operationIntent{
			Operation: operationDelete, DownloadedFileID: id, ExpectedVersion: row.version,
			RootIdentity: opCtx.rootIdentity, FileIdentity: row.fileIdentity,
			SourcePath: row.trashRelativePath.String,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(env.root, filepath.FromSlash(row.trashRelativePath.String))); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		mismatch = true
		mu.Unlock()
		if err := env.svc.RecoverInterrupted(); err != nil {
			t.Fatal(err)
		}
		var status, phase string
		if err := env.db.QueryRow("SELECT status, phase FROM operation_history WHERE id = ?", opID).
			Scan(&status, &phase); err != nil || status != "partial" || phase != "prepared" {
			t.Fatalf("substituted volume recovery state: %q %q %v", status, phase, err)
		}
		var remaining int
		if err := env.db.QueryRow("SELECT count(*) FROM downloaded_files WHERE id = ?", id).Scan(&remaining); err != nil || remaining != 1 {
			t.Fatalf("substituted volume recovery changed record: %d, %v", remaining, err)
		}
		mu.Lock()
		mismatch = false
		mu.Unlock()
		if err := env.svc.RecoverInterrupted(); err != nil {
			t.Fatal(err)
		}
		if err := env.db.QueryRow("SELECT status, phase FROM operation_history WHERE id = ?", opID).
			Scan(&status, &phase); err != nil || status != "completed" || phase != "db_applied" {
			t.Fatalf("recovered after volume return: %q %q %v", status, phase, err)
		}
	})
}

func TestRecoveryAmbiguityBlocksAffectedFileButNotIndependentOperation(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "A/movie.mkv", "alpha")
	env.writeFile(t, "B/movie.mkv", "bravo")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	idA := fileIDByPath(t, env.db, "A/movie.mkv")
	idB := fileIDByPath(t, env.db, "B/movie.mkv")
	rowA, err := env.svc.loadOperationFile(context.Background(), idA)
	if err != nil {
		t.Fatal(err)
	}
	opCtx, err := env.svc.operationContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	trashRel := ".reelshelf-trash/1-v1/movie.mkv"
	opA, err := beginDownloadedOperation(context.Background(), env.db, operationIntent{
		Operation: operationTrash, DownloadedFileID: idA, ExpectedVersion: rowA.version,
		RootIdentity: opCtx.rootIdentity, FileIdentity: rowA.fileIdentity,
		SourcePath: "A/movie.mkv", TargetPath: trashRel,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Повреждённая запись, не связанная с B, обрабатывается независимо.
	if _, err := env.db.Exec(`INSERT INTO operation_history
		(type, title, status, created_at, phase, downloaded_file_id, root_kind, expected_version,
		root_identity, file_identity, source_path, target_path)
		VALUES (?, 'Повреждённая операция', 'running', 1, 'prepared', 999999, 'downloads', 1,
		?, 'missing-identity', 'missing/file.mkv', 'missing/target.mkv')`,
		historyDownloadedTrash, opCtx.rootIdentity); err != nil {
		t.Fatal(err)
	}
	// Создаём посторонний файл по целевому пути корзины: исходник A остаётся
	// неизменным, а состояние операции становится неоднозначным.
	targetAbs := filepath.Join(env.root, filepath.FromSlash(trashRel))
	if err := os.MkdirAll(filepath.Dir(targetAbs), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetAbs, []byte("foreign-target"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.RecoverInterrupted(); err != nil {
		t.Fatal(err)
	}
	var statusA, phaseA string
	if err := env.db.QueryRow("SELECT status, phase FROM operation_history WHERE id = ?", opA).
		Scan(&statusA, &phaseA); err != nil || statusA != "partial" || phaseA != "ambiguous" {
		t.Fatalf("ambiguous A state: %q %q %v", statusA, phaseA, err)
	}
	var corruptedStatus, corruptedPhase string
	if err := env.db.QueryRow(`SELECT status, phase FROM operation_history
		WHERE downloaded_file_id = 999999`).Scan(&corruptedStatus, &corruptedPhase); err != nil ||
		corruptedStatus != "partial" || corruptedPhase != "ambiguous" {
		t.Fatalf("corrupted operation state: %q %q %v", corruptedStatus, corruptedPhase, err)
	}
	if data, err := os.ReadFile(filepath.Join(env.root, "A", "movie.mkv")); err != nil || string(data) != "alpha" {
		t.Fatalf("ambiguous source changed: %q, %v", data, err)
	}
	if data, err := os.ReadFile(targetAbs); err != nil || string(data) != "foreign-target" {
		t.Fatalf("ambiguous foreign target changed: %q, %v", data, err)
	}
	// A заблокирован на уровне использования, B остаётся доступным.
	_, err = env.svc.PreviewTrash(context.Background(), idA)
	expectDownloadedError(t, err, "DOWNLOADED_RECOVERY_REQUIRED", 409)
	previewB, err := env.svc.PreviewTrash(context.Background(), idB)
	if err != nil {
		t.Fatalf("independent file B blocked: %v", err)
	}
	if _, err := env.svc.TrashFile(context.Background(), idB, confirmationFor(previewB)); err != nil {
		t.Fatalf("independent file B operation failed: %v", err)
	}
	if err := env.svc.WaitForScan("manual"); err == nil {
		t.Fatal("scan proceeded while ambiguous recovery remains")
	}
	// Устраняем посторонний файл в цели: повторный recovery фиксирует прерывание без перемещения.
	if err := os.Remove(targetAbs); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.RecoverInterrupted(); err != nil {
		t.Fatal(err)
	}
	if err := env.db.QueryRow("SELECT status, phase FROM operation_history WHERE id = ?", opA).
		Scan(&statusA, &phaseA); err != nil || statusA != "error" || phaseA != "interrupted" {
		t.Fatalf("resolved A state: %q %q %v", statusA, phaseA, err)
	}
	if data, err := os.ReadFile(filepath.Join(env.root, "A", "movie.mkv")); err != nil || string(data) != "alpha" {
		t.Fatalf("A not preserved after resolution: %q, %v", data, err)
	}
}

func TestDownloadOperationsAndLibraryRecoveryIsolation(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "Film/movie.mkv", "video")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	// Библиотечная операция не должна обрабатываться восстановителем загрузок.
	if _, err := env.db.Exec(`INSERT INTO operation_history
		(type, title, status, created_at, phase, media_file_id, source_path, target_path)
		VALUES ('rename', 'Переименование фильма', 'running', 1, 'prepared', 1, 'a/b.mkv', 'c/b.mkv')`); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.RecoverInterrupted(); err != nil {
		t.Fatal(err)
	}
	var status, phase string
	if err := env.db.QueryRow(`SELECT status, phase FROM operation_history WHERE type = 'rename'`).
		Scan(&status, &phase); err != nil || status != "running" || phase != "prepared" {
		t.Fatalf("downloads recovery touched library operation: %q %q %v", status, phase, err)
	}
	// Сканирование загрузок должно учитывать незавершённую операцию своего домена,
	// но библиотечная запись не должна блокировать операции скачанных файлов.
	id := fileIDByPath(t, env.db, "Film/movie.mkv")
	preview, err := env.svc.PreviewRename(context.Background(), id, "renamed.mkv")
	if err != nil {
		t.Fatalf("library pending operation blocked downloads rename: %v", err)
	}
	if _, err := env.svc.Rename(context.Background(), id, RenameInput{
		Name: "renamed.mkv", ExpectedVersion: preview.ExpectedVersion,
		FileIdentity: preview.FileIdentity, RootIdentity: preview.RootIdentity,
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.WaitForScan("manual"); err == nil {
		t.Fatal("scan proceeded while library operation pending")
	}
	// Удаление библиотечной записи разрешает сканирование загрузок.
	if _, err := env.db.Exec("DELETE FROM operation_history WHERE type = 'rename'"); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan failed after library operation cleared: %v", err)
	}
}

func TestPendingDownloadedHistoryMatchesFileguardTarget(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()
	defer func() {
		_, _ = db.Exec("DELETE FROM operation_history")
	}()
	if _, err := db.Exec(`INSERT INTO operation_history
		(type, title, status, created_at, phase, downloaded_file_id, source_path, target_path)
		VALUES ('downloaded_rename', 'Переименование', 'partial', 1, 'ambiguous', 42,
		'Film/old.mkv', 'Film/new.mkv')`); err != nil {
		t.Fatal(err)
	}
	operations, err := fileguard.ListPendingOperations(context.Background(), db)
	if err != nil || len(operations) != 1 {
		t.Fatalf("pending operations: %+v, %v", operations, err)
	}
	item := operations[0]
	if item.DownloadedFileID != 42 || item.SourceRoot != fileguard.RootDownloads ||
		item.TargetRoot != fileguard.RootDownloads {
		t.Fatalf("pending downloaded operation fields: %+v", item)
	}
}

func TestRecoveryAfterPhysicalChangeBeforeDatabaseAndJournalFailure(t *testing.T) {
	t.Run("physical move before database failure is rolled back", func(t *testing.T) {
		env := newTestEnv(t, &fakeSource{}, nil)
		env.writeFile(t, "Film/movie.mkv", "video")
		if err := env.svc.WaitForScan("manual"); err != nil {
			t.Fatal(err)
		}
		id := fileIDByPath(t, env.db, "Film/movie.mkv")
		preview, err := env.svc.PreviewRename(context.Background(), id, "renamed.mkv")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.db.Exec(`CREATE TRIGGER fail_downloaded_update
			BEFORE UPDATE OF relative_path ON downloaded_files
			WHEN NEW.relative_path = 'Film/renamed.mkv'
			BEGIN SELECT RAISE(ABORT, 'simulated database failure'); END`); err != nil {
			t.Fatal(err)
		}
		_, err = env.svc.Rename(context.Background(), id, RenameInput{
			Name: "renamed.mkv", ExpectedVersion: preview.ExpectedVersion,
			FileIdentity: preview.FileIdentity, RootIdentity: preview.RootIdentity,
		})
		expectDownloadedError(t, err, "DOWNLOADED_OPERATION_PARTIAL", 500)
		if data, err := os.ReadFile(filepath.Join(env.root, "Film", "renamed.mkv")); err != nil || string(data) != "video" {
			t.Fatalf("physical target after database failure: %q, %v", data, err)
		}
		if _, err := os.Stat(filepath.Join(env.root, "Film", "movie.mkv")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("source still present after physical move: %v", err)
		}
		var status, phase string
		if err := env.db.QueryRow(`SELECT status, phase FROM operation_history
			WHERE type = ? ORDER BY id DESC LIMIT 1`, historyDownloadedRename).
			Scan(&status, &phase); err != nil || status != "partial" || phase != "prepared" {
			t.Fatalf("pending operation state: %q %q %v", status, phase, err)
		}
		var storedPath string
		if err := env.db.QueryRow("SELECT relative_path FROM downloaded_files WHERE id = ?", id).
			Scan(&storedPath); err != nil || storedPath != "Film/movie.mkv" {
			t.Fatalf("database changed despite failure: %q, %v", storedPath, err)
		}
		if _, err := env.db.Exec("DROP TRIGGER fail_downloaded_update"); err != nil {
			t.Fatal(err)
		}
		if err := env.svc.RecoverInterrupted(); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(filepath.Join(env.root, "Film", "movie.mkv")); err != nil || string(data) != "video" {
			t.Fatalf("source not rolled back: %q, %v", data, err)
		}
		if _, err := os.Stat(filepath.Join(env.root, "Film", "renamed.mkv")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("target remained after rollback: %v", err)
		}
		if err := env.db.QueryRow(`SELECT status, phase FROM operation_history
			WHERE type = ? ORDER BY id DESC LIMIT 1`, historyDownloadedRename).
			Scan(&status, &phase); err != nil || status != "error" || phase != "rolled_back" {
			t.Fatalf("operation state after rollback: %q %q %v", status, phase, err)
		}
	})

	t.Run("database applied before journal completion is finalized", func(t *testing.T) {
		env := newTestEnv(t, &fakeSource{}, nil)
		env.writeFile(t, "Film/movie.mkv", "video")
		if err := env.svc.WaitForScan("manual"); err != nil {
			t.Fatal(err)
		}
		id := fileIDByPath(t, env.db, "Film/movie.mkv")
		preview, err := env.svc.PreviewTrash(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.db.Exec(`CREATE TRIGGER fail_history_completed
			BEFORE UPDATE OF status ON operation_history
			WHEN NEW.status = 'completed' AND NEW.type = 'downloaded_trash'
			BEGIN SELECT RAISE(ABORT, 'simulated journal failure'); END`); err != nil {
			t.Fatal(err)
		}
		_, err = env.svc.TrashFile(context.Background(), id, confirmationFor(preview))
		if err == nil {
			t.Fatal("expected journal completion error")
		}
		var storedPath, availability string
		var trashedAt sql.NullInt64
		if err := env.db.QueryRow(`SELECT relative_path, availability_state, trashed_at
			FROM downloaded_files WHERE id = ?`, id).Scan(&storedPath, &availability, &trashedAt); err != nil {
			t.Fatal(err)
		}
		if storedPath != ".reelshelf-trash/1-v1/movie.mkv" || availability != "trashed" || !trashedAt.Valid {
			t.Fatalf("database not applied before journal failure: %q %q %v", storedPath, availability, trashedAt)
		}
		if data, err := os.ReadFile(filepath.Join(env.root, ".reelshelf-trash", "1-v1", "movie.mkv")); err != nil || string(data) != "video" {
			t.Fatalf("trash file after journal failure: %q, %v", data, err)
		}
		var status, phase string
		if err := env.db.QueryRow(`SELECT status, phase FROM operation_history
			WHERE type = ? ORDER BY id DESC LIMIT 1`, historyDownloadedTrash).
			Scan(&status, &phase); err != nil || status != "running" || phase != "db_applied" {
			t.Fatalf("journal state before recovery: %q %q %v", status, phase, err)
		}
		if _, err := env.db.Exec("DROP TRIGGER fail_history_completed"); err != nil {
			t.Fatal(err)
		}
		if err := env.svc.RecoverInterrupted(); err != nil {
			t.Fatal(err)
		}
		if err := env.db.QueryRow(`SELECT status, phase FROM operation_history
			WHERE type = ? ORDER BY id DESC LIMIT 1`, historyDownloadedTrash).
			Scan(&status, &phase); err != nil || status != "completed" || phase != "db_applied" {
			t.Fatalf("journal state after recovery: %q %q %v", status, phase, err)
		}
		if data, err := os.ReadFile(filepath.Join(env.root, ".reelshelf-trash", "1-v1", "movie.mkv")); err != nil || string(data) != "video" {
			t.Fatalf("trash file changed during journal recovery: %q, %v", data, err)
		}
	})
}

func TestNewRecoversInterruptedOperationAfterRestart(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "Film/movie.mkv", "video")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	id := fileIDByPath(t, env.db, "Film/movie.mkv")
	row, err := env.svc.loadOperationFile(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	opCtx, err := env.svc.operationContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := beginDownloadedOperation(context.Background(), env.db, operationIntent{
		Operation: operationRename, DownloadedFileID: id, ExpectedVersion: row.version,
		RootIdentity: opCtx.rootIdentity, FileIdentity: row.fileIdentity,
		SourcePath: "Film/movie.mkv", TargetPath: "Film/renamed.mkv",
	}); err != nil {
		t.Fatal(err)
	}
	if err := mediafiles.Move(env.root,
		filepath.Join(env.root, "Film", "movie.mkv"),
		filepath.Join(env.root, "Film", "renamed.mkv")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	source := env.source
	var torrentSource fileguard.TorrentSource
	if source != nil {
		torrentSource = source
	}
	restarted, err := New(ctx, env.db, torrentSource, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Drain()
	if data, err := os.ReadFile(filepath.Join(env.root, "Film", "movie.mkv")); err != nil || string(data) != "video" {
		t.Fatalf("restart recovery did not roll back: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(env.root, "Film", "renamed.mkv")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restart recovery left target: %v", err)
	}
}
