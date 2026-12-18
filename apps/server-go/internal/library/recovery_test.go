package library

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"reelshelf/server/internal/mediafiles"
)

func insertPendingOperation(t *testing.T, fixture *operationFixture, kind, source, target, phase string) int64 {
	t.Helper()
	identity := ""
	if info, err := os.Lstat(filepath.Join(fixture.media, filepath.FromSlash(source))); err == nil {
		computed, identityErr := identifyFile(info)
		if identityErr != nil {
			t.Fatal(identityErr)
		}
		identity = computed
	}
	row, err := fixture.db.Exec(`INSERT INTO operation_history
		(type, title, target, status, created_at, media_file_id, source_path, target_path, phase, file_identity)
		VALUES (?, 'Прерванная операция', ?, 'running', 1, ?, ?, ?, ?, ?)`,
		kind, fixture.id, fixture.id, source, target, phase, identity)
	if err != nil {
		t.Fatal(err)
	}
	id, err := row.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func operationState(t *testing.T, fixture *operationFixture, id int64) (status, phase, message string) {
	t.Helper()
	var messageValue *string
	if err := fixture.db.QueryRow(`SELECT status, coalesce(phase, ''), error_message
		FROM operation_history WHERE id = ?`, id).Scan(&status, &phase, &messageValue); err != nil {
		t.Fatal(err)
	}
	if messageValue != nil {
		message = *messageValue
	}
	return status, phase, message
}

func TestRecoveryRollsBackInterruptedFilesystemOperation(t *testing.T) {
	t.Run("rename", func(t *testing.T) {
		fixture := newOperationFixture(t, false)
		targetRel := "Renamed (2016)/Renamed (2016).mkv"
		target := filepath.Join(fixture.media, filepath.FromSlash(targetRel))
		operation := insertPendingOperation(t, fixture, "rename", fixture.relative, targetRel, "prepared")
		if err := mediafiles.Move(fixture.media, fixture.source, target); err != nil {
			t.Fatal(err)
		}
		if err := fixture.lib.RecoverInterrupted(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(fixture.source); err != nil {
			t.Fatalf("source was not restored: %v", err)
		}
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Fatalf("target still exists: %v", err)
		}
		var relative string
		if err := fixture.db.QueryRow("SELECT relative_path FROM media_files WHERE id = ?", fixture.id).Scan(&relative); err != nil || relative != fixture.relative {
			t.Fatalf("database path changed: %q, %v", relative, err)
		}
		status, phase, _ := operationState(t, fixture, operation)
		if status != "error" || phase != "rolled_back" {
			t.Fatalf("recovery operation state: %q %q", status, phase)
		}
	})

	t.Run("trash", func(t *testing.T) {
		fixture := newOperationFixture(t, false)
		operation := insertPendingOperation(t, fixture, "trash", fixture.relative, fixture.trashRel, "prepared")
		if err := os.MkdirAll(filepath.Dir(fixture.trash), 0755); err != nil {
			t.Fatal(err)
		}
		if err := mediafiles.Move(fixture.media, fixture.source, fixture.trash); err != nil {
			t.Fatal(err)
		}
		if err := fixture.lib.RecoverInterrupted(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(fixture.source); err != nil {
			t.Fatalf("source was not restored: %v", err)
		}
		if _, err := os.Stat(fixture.trash); !os.IsNotExist(err) {
			t.Fatalf("trash file still exists: %v", err)
		}
		var trashedAt sql.NullInt64
		if err := fixture.db.QueryRow("SELECT trashed_at FROM media_files WHERE id = ?", fixture.id).Scan(&trashedAt); err != nil || trashedAt.Valid {
			t.Fatalf("record unexpectedly trashed: %v, %v", trashedAt, err)
		}
		status, phase, _ := operationState(t, fixture, operation)
		if status != "error" || phase != "rolled_back" {
			t.Fatalf("recovery operation state: %q %q", status, phase)
		}
	})

	t.Run("restore", func(t *testing.T) {
		fixture := newOperationFixture(t, true)
		operation := insertPendingOperation(t, fixture, "restore", fixture.trashRel, fixture.relative, "prepared")
		if err := os.MkdirAll(filepath.Dir(fixture.source), 0755); err != nil {
			t.Fatal(err)
		}
		if err := mediafiles.Move(fixture.media, fixture.trash, fixture.source); err != nil {
			t.Fatal(err)
		}
		if err := fixture.lib.RecoverInterrupted(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(fixture.trash); err != nil {
			t.Fatalf("trash file was not restored: %v", err)
		}
		if _, err := os.Stat(fixture.source); !os.IsNotExist(err) {
			t.Fatalf("restored file still exists: %v", err)
		}
		var trashedAt sql.NullInt64
		if err := fixture.db.QueryRow("SELECT trashed_at FROM media_files WHERE id = ?", fixture.id).Scan(&trashedAt); err != nil || !trashedAt.Valid {
			t.Fatalf("record unexpectedly active: %v, %v", trashedAt, err)
		}
		status, phase, _ := operationState(t, fixture, operation)
		if status != "error" || phase != "rolled_back" {
			t.Fatalf("recovery operation state: %q %q", status, phase)
		}
	})
}

func TestRecoveryDeferredWhenMediaStorageUnavailable(t *testing.T) {
	fixture := newOperationFixture(t, false)
	targetRel := "Renamed (2016)/Renamed (2016).mkv"
	target := filepath.Join(fixture.media, filepath.FromSlash(targetRel))
	operation := insertPendingOperation(t, fixture, "rename", fixture.relative, targetRel, "prepared")
	if err := mediafiles.Move(fixture.media, fixture.source, target); err != nil {
		t.Fatal(err)
	}
	offline := fixture.media + "-offline"
	if err := os.Rename(fixture.media, offline); err != nil {
		t.Fatal(err)
	}
	if err := fixture.lib.RecoverInterrupted(); err != nil {
		t.Fatal(err)
	}
	status, phase, message := operationState(t, fixture, operation)
	if status != "partial" || phase != "prepared" || message == "" {
		t.Fatalf("deferred state: %q %q %q", status, phase, message)
	}
	if _, err := os.Stat(filepath.Join(offline, filepath.FromSlash(targetRel))); err != nil {
		t.Fatalf("recovery touched storage while it was unavailable: %v", err)
	}
	if err := os.Rename(offline, fixture.media); err != nil {
		t.Fatal(err)
	}
	if err := fixture.lib.RecoverInterrupted(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fixture.source); err != nil {
		t.Fatalf("deferred operation was not rolled back after storage recovery: %v", err)
	}
	status, phase, _ = operationState(t, fixture, operation)
	if status != "error" || phase != "rolled_back" {
		t.Fatalf("recovered state: %q %q", status, phase)
	}
}

func TestDeferredRecoveryCompletesBeforeScanAfterStorageReturns(t *testing.T) {
	fixture := newOperationFixture(t, false)
	targetRel := "Renamed (2016)/Renamed (2016).mkv"
	target := filepath.Join(fixture.media, filepath.FromSlash(targetRel))
	operation := insertPendingOperation(t, fixture, "rename", fixture.relative, targetRel, "prepared")
	if err := mediafiles.Move(fixture.media, fixture.source, target); err != nil {
		t.Fatal(err)
	}
	offline := fixture.media + "-offline"
	if err := os.Rename(fixture.media, offline); err != nil {
		t.Fatal(err)
	}
	if err := fixture.lib.RecoverInterrupted(); err != nil {
		t.Fatal(err)
	}
	status, phase, _ := operationState(t, fixture, operation)
	if status != "partial" || phase != "prepared" {
		t.Fatalf("deferred state: %q %q", status, phase)
	}
	if err := os.Rename(offline, fixture.media); err != nil {
		t.Fatal(err)
	}
	// Хранилище вернулось без перезапуска сервера: обычное сканирование
	// должно сначала выполнить отложенный откат, а не удалить исходную запись.
	if err := fixture.lib.WaitForScan(); err != nil {
		t.Fatalf("scan after storage return failed: %v", err)
	}
	if _, err := os.Stat(fixture.source); err != nil {
		t.Fatalf("deferred rename was not rolled back before scan: %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("stale target still exists: %v", err)
	}
	var relative string
	if err := fixture.db.QueryRow("SELECT relative_path FROM media_files WHERE id = ?", fixture.id).Scan(&relative); err != nil || relative != fixture.relative {
		t.Fatalf("media record after recovery and scan: %q, %v", relative, err)
	}
	status, phase, _ = operationState(t, fixture, operation)
	if status != "error" || phase != "rolled_back" {
		t.Fatalf("recovered state: %q %q", status, phase)
	}
}

func TestRecoveryRejectsSameSizeReplacementFile(t *testing.T) {
	fixture := newOperationFixture(t, false)
	targetRel := "Renamed (2016)/Renamed (2016).mkv"
	target := filepath.Join(fixture.media, filepath.FromSlash(targetRel))
	operation := insertPendingOperation(t, fixture, "rename", fixture.relative, targetRel, "prepared")
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("other"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(fixture.source); err != nil {
		t.Fatal(err)
	}
	if err := fixture.lib.RecoverInterrupted(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fixture.source); !os.IsNotExist(err) {
		t.Fatalf("recovery moved foreign same-size file to source: %v", err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "other" {
		t.Fatalf("foreign target file changed: %q, %v", data, err)
	}
	status, phase, message := operationState(t, fixture, operation)
	if status != "partial" || phase != "ambiguous" || message == "" {
		t.Fatalf("ambiguous state: %q %q %q", status, phase, message)
	}
}

func TestRecoveryRechecksAmbiguousOperationAfterManualConflictResolution(t *testing.T) {
	fixture := newOperationFixture(t, false)
	targetRel := "Renamed (2016)/Renamed (2016).mkv"
	target := filepath.Join(fixture.media, filepath.FromSlash(targetRel))
	operation := insertPendingOperation(t, fixture, "rename", fixture.relative, targetRel, "prepared")
	if err := mediafiles.Move(fixture.media, fixture.source, target); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fixture.source, []byte("other"), 0644); err != nil {
		t.Fatalf("create conflicting source: %v", err)
	}
	if err := fixture.lib.RecoverInterrupted(); err != nil {
		t.Fatal(err)
	}
	status, phase, _ := operationState(t, fixture, operation)
	if status != "partial" || phase != "ambiguous" {
		t.Fatalf("initial ambiguous state: %q %q", status, phase)
	}
	if err := fixture.lib.WaitForScan(); err == nil {
		t.Fatal("scan was allowed while ambiguity remained")
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "video" {
		t.Fatalf("ambiguous target changed before resolution: %q, %v", data, err)
	}
	// Пользователь устраняет конфликт вручную: убирает посторонний файл с
	// исходного пути. Повторная проверка должна увидеть исходный файл по
	// целевому пути с сохранённой идентичностью и безопасно завершить откат.
	if err := os.Remove(fixture.source); err != nil {
		t.Fatal(err)
	}
	if err := fixture.lib.RecoverInterrupted(); err != nil {
		t.Fatal(err)
	}
	status, phase, _ = operationState(t, fixture, operation)
	if status != "error" || phase != "rolled_back" {
		t.Fatalf("state after conflict resolution: %q %q", status, phase)
	}
	if data, err := os.ReadFile(fixture.source); err != nil || string(data) != "video" {
		t.Fatalf("original file was not restored after resolution: %q, %v", data, err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("target still exists after resolution: %v", err)
	}
	if err := fixture.lib.WaitForScan(); err != nil {
		t.Fatalf("scan after conflict resolution failed: %v", err)
	}
	var relative string
	if err := fixture.db.QueryRow("SELECT relative_path FROM media_files WHERE id = ?", fixture.id).Scan(&relative); err != nil || relative != fixture.relative {
		t.Fatalf("media record after scan: %q, %v", relative, err)
	}
}

func TestRecoveryLeavesAmbiguousPathsUntouched(t *testing.T) {
	fixture := newOperationFixture(t, false)
	targetRel := "Renamed (2016)/Renamed (2016).mkv"
	target := filepath.Join(fixture.media, filepath.FromSlash(targetRel))
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("other"), 0644); err != nil {
		t.Fatal(err)
	}
	operation := insertPendingOperation(t, fixture, "rename", fixture.relative, targetRel, "prepared")
	if err := fixture.lib.RecoverInterrupted(); err != nil {
		t.Fatal(err)
	}
	status, phase, message := operationState(t, fixture, operation)
	if status != "partial" || phase != "ambiguous" || message == "" {
		t.Fatalf("ambiguous state: %q %q %q", status, phase, message)
	}
	if data, err := os.ReadFile(fixture.source); err != nil || string(data) != "video" {
		t.Fatalf("source changed: %q, %v", data, err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "other" {
		t.Fatalf("existing target overwritten: %q, %v", data, err)
	}
}
