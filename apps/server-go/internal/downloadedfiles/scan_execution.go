package downloadedfiles

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"reelshelf/server/internal/fileguard"
	"reelshelf/server/internal/storage"
)

func downloadsStorageCode(err error) string {
	if errors.Is(err, storage.ErrPathOutsideMount) {
		return "DOWNLOADS_PATH_OUTSIDE_MOUNT"
	}
	if errors.Is(err, storage.ErrMountIdentityMismatch) {
		return "DOWNLOADS_STORAGE_MISMATCH"
	}
	return "DOWNLOADS_STORAGE_UNAVAILABLE"
}

func downloadsStorageMessage(err error) string {
	switch {
	case errors.Is(err, storage.ErrPathOutsideMount):
		return "Каталог загрузок находится вне обязательной точки монтирования. Существующие записи сохранены."
	case errors.Is(err, storage.ErrMountIdentityMismatch):
		return "Подключено другое хранилище вместо ожидаемого тома загрузок. Существующие записи сохранены."
	default:
		return "Каталог загрузок недоступен. Существующие записи сохранены."
	}
}

/*
 * perform выполняет фоновое сканирование под захваченным координатором:
 * применяет результат единой транзакцией только после полного безопасного
 * обхода, преобразует ошибки хранилища, отмену и сбои в безопасные коды
 * истории и всегда освобождает координатор и ожидающих WaitForScan.
 */
func (s *Service) perform(scan *activeScan, operation int64, root string, release func()) {
	if release != nil {
		defer release()
	}
	code := "DOWNLOADS_SCAN_FAILED"
	message := "Не удалось выполнить сканирование каталога загрузок. Существующие записи сохранены."
	stopping := false
	storageFailure := false
	result, scanErr := s.scanFiles(s.ctx, root)
	if scanErr != nil {
		stopping = errors.Is(scanErr, context.Canceled) || errors.Is(scanErr, context.DeadlineExceeded)
		var storageErr *storageUnavailableError
		if errors.As(scanErr, &storageErr) || fileguard.IsStorageError(scanErr) {
			storageFailure = true
			code = downloadsStorageCode(scanErr)
			message = downloadsStorageMessage(scanErr)
		}
		if errors.Is(scanErr, errScanUnsupported) {
			code = "DOWNLOADS_SCAN_UNSUPPORTED"
			message = "Сканирование каталога загрузок не поддерживается на этой платформе. Существующие записи сохранены."
		}
		if stopping {
			code = "SCAN_CANCELLED"
			message = "Сканирование остановлено вместе с сервером."
		}
	} else if s.afterWalk != nil {
		if hookErr := s.afterWalk(s.ctx); hookErr != nil {
			scanErr = hookErr
			stopping = errors.Is(scanErr, context.Canceled) || errors.Is(scanErr, context.DeadlineExceeded)
			if stopping {
				code = "SCAN_CANCELLED"
				message = "Сканирование остановлено вместе с сервером."
			}
		}
	}
	if scanErr == nil {
		if ctxErr := s.ctx.Err(); ctxErr != nil {
			scanErr = ctxErr
			stopping = true
			code = "SCAN_CANCELLED"
			message = "Сканирование остановлено вместе с сервером."
		}
	}
	if scanErr == nil {
		applyErr := Apply(s.DB, applyInput{
			ScanID: scan.id, RootIdentity: result.RootIdentity, Files: result.Files,
			Failures: result.Failures, SnapshotReconciled: result.SnapshotReconciled,
		})
		if applyErr != nil {
			scanErr = applyErr
			code = "DOWNLOAD_RECONCILIATION_FAILED"
			message = "Не удалось применить результаты сканирования. Существующие записи сохранены."
		}
	}

	if scanErr != nil {
		s.failScan(scan.id, operation, code, scanErr, message, storageFailure && !stopping, stopping)
		scan.err = scanErr
	} else if len(result.Failures) != 0 {
		text := fmt.Sprintf("Сканирование завершено, но не удалось обработать объектов: %d.", len(result.Failures))
		s.finishOperation(operation, "partial", text)
		scan.err = fmt.Errorf("scan completed with %d file errors", len(result.Failures))
	} else {
		s.finishOperation(operation, "completed", nil)
	}

	s.mu.Lock()
	s.scan = nil
	close(scan.done)
	s.mu.Unlock()
}

func (s *Service) failScan(scanID, operation int64, code string, _ error, message string,
	markStorage, stopping bool) {
	tx, err := s.DB.Begin()
	if err != nil {
		fmt.Fprintln(os.Stderr, "downloads scan failure:", err)
		s.finishOperation(operation, "error", "Операция не выполнена.")
		return
	}
	defer tx.Rollback()
	now := time.Now().UTC().UnixMilli()
	if markStorage && !stopping {
		_, err = tx.Exec(`UPDATE downloaded_files SET availability_state = 'storage_unavailable',
			updated_at = ? WHERE trashed_at IS NULL AND availability_state <> 'storage_unavailable'`, now)
	}
	if err == nil {
		_, err = tx.Exec(`UPDATE download_scans SET status = 'failed', completed_at = ?,
			error_count = 1, error_message = ? WHERE id = ? AND status = 'running'`, now, message, scanID)
	}
	if err == nil && !stopping {
		_, err = tx.Exec(`INSERT INTO download_scan_errors (scan_id, relative_path, code, message)
			VALUES (?, '.', ?, ?)`, scanID, code, message)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "downloads scan failure:", err)
	}
	s.finishOperation(operation, "error", "Операция не выполнена.")
}

func (s *Service) finishOperation(id int64, status string, message any) {
	_, err := s.DB.Exec(`UPDATE operation_history SET status = ?, completed_at = ?,
		error_message = ? WHERE id = ?`, status, time.Now().UTC().UnixMilli(), message, id)
	if err != nil {
		fmt.Fprintln(os.Stderr, "downloads scan operation:", err)
	}
}
