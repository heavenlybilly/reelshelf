package downloadedfiles

import (
	"context"
	"database/sql"
	"time"
)

const (
	historyDownloadedRename  = "downloaded_rename"
	historyDownloadedTrash   = "downloaded_trash"
	historyDownloadedRestore = "downloaded_restore"
	historyDownloadedDelete  = "downloaded_delete"
)

func historyTypeForOperation(operation string) string {
	switch operation {
	case operationRename:
		return historyDownloadedRename
	case operationTrash:
		return historyDownloadedTrash
	case operationRestore:
		return historyDownloadedRestore
	case operationDelete:
		return historyDownloadedDelete
	default:
		return ""
	}
}

func historyTitleForOperation(operation string) string {
	switch operation {
	case operationRename:
		return "Переименование скачанного файла"
	case operationTrash:
		return "Перемещение скачанного файла в корзину"
	case operationRestore:
		return "Восстановление скачанного файла"
	case operationDelete:
		return "Удаление скачанного файла из корзины"
	default:
		return "Операция со скачанным файлом"
	}
}

type operationIntent struct {
	Operation        string
	DownloadedFileID int64
	ExpectedVersion  int
	RootIdentity     string
	FileIdentity     string
	SourcePath       string
	TargetPath       string
}

/*
 * beginDownloadedOperation сохраняет намерение операции до любого изменения
 * файловой системы. Отдельные типы operation_history не пересекаются с
 * библиотечными операциями и удалением torrent-задач этапа 4, поэтому каждый
 * восстановитель обрабатывает только собственные записи.
 */
func beginDownloadedOperation(ctx context.Context, db *sql.DB, intent operationIntent) (int64, error) {
	historyType := historyTypeForOperation(intent.Operation)
	if historyType == "" {
		return 0, apiError("VALIDATION_ERROR", "Неизвестная операция со скачанным файлом.", 400)
	}
	target := intent.TargetPath
	if target == "" {
		target = intent.SourcePath
	}
	row, err := db.ExecContext(ctx, `INSERT INTO operation_history
		(type, title, target, status, created_at, phase, downloaded_file_id,
		root_kind, expected_version, root_identity, file_identity, source_path, target_path)
		VALUES (?, ?, ?, 'running', ?, 'prepared', ?, 'downloads', ?, ?, ?, ?, ?)`,
		historyType, historyTitleForOperation(intent.Operation), target,
		time.Now().UTC().UnixMilli(), intent.DownloadedFileID, intent.ExpectedVersion,
		nullableString(intent.RootIdentity), nullableString(intent.FileIdentity),
		nullableString(intent.SourcePath), nullableString(intent.TargetPath))
	if err != nil {
		return 0, err
	}
	return row.LastInsertId()
}

func setDownloadedOperationState(db *sql.DB, id int64, status, phase string, completed bool, message any) error {
	var completedAt any
	if completed {
		completedAt = time.Now().UTC().UnixMilli()
	}
	_, err := db.Exec(`UPDATE operation_history SET status = ?, phase = ?, completed_at = ?,
		error_message = ? WHERE id = ?`, status, phase, completedAt, message, id)
	return err
}

func (s *Service) markDownloadedOperationPending(id int64, phase, message string) {
	_ = setDownloadedOperationState(s.DB, id, "partial", phase, false, message)
}

func (s *Service) markDownloadedOperationError(id int64, phase, message string) {
	_ = setDownloadedOperationState(s.DB, id, "error", phase, true, message)
}

func markDownloadedOperationApplied(tx *sql.Tx, id int64) error {
	_, err := tx.Exec("UPDATE operation_history SET phase = 'db_applied' WHERE id = ?", id)
	return err
}

func completeDownloadedOperation(db *sql.DB, id int64) error {
	return setDownloadedOperationState(db, id, "completed", "db_applied", true, nil)
}
