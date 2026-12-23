package downloadedfiles

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"reelshelf/server/internal/fileguard"
	"reelshelf/server/internal/mediafiles"
	"reelshelf/server/internal/mediascan"
)

func (s *Service) downloadedFileMatches(root, relative, identity string, size int64) bool {
	clean, err := fileguard.ValidateRelativePath(relative)
	if err != nil {
		return false
	}
	absolute, err := fileguard.ResolvePath(root, clean)
	if err != nil {
		return false
	}
	info, err := os.Lstat(absolute)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() ||
		info.Size() != size || identity == "" {
		return false
	}
	actual, err := fileguard.FileIdentity(info)
	return err == nil && actual == identity
}

func (s *Service) handleMoveError(operationID int64, plan operationPlan, moveErr error) error {
	if errors.Is(moveErr, mediafiles.ErrTargetExists) ||
		errors.Is(moveErr, os.ErrExist) || errors.Is(moveErr, syscall.EEXIST) {
		s.markDownloadedOperationError(operationID, "interrupted",
			"Цель уже существует; файл не перезаписан.")
		return apiError("DOWNLOADED_FILE_CONFLICT",
			"Файл или каталог с целевым путём уже существует.", 409)
	}
	sourcePresent := s.downloadedFileMatches(plan.opCtx.canonicalRoot,
		plan.sourceRelative, plan.sourceIdentity, plan.row.sizeBytes)
	targetPresent := s.downloadedFileMatches(plan.opCtx.canonicalRoot,
		plan.targetRelative, plan.sourceIdentity, plan.row.sizeBytes)
	switch {
	case sourcePresent && !targetPresent:
		s.markDownloadedOperationError(operationID, "interrupted",
			"Операция прервана до изменения файла; файл остался на исходном месте.")
		return mapDownloadedFileError(moveErr)
	case !sourcePresent && targetPresent:
		s.markDownloadedOperationPending(operationID, "prepared",
			"Файл перемещён, но операция не завершена. Требуется восстановление.")
		return apiError("DOWNLOADED_OPERATION_PARTIAL",
			"Файл перемещён, но операция не завершена. Повторите операцию или выполните восстановление.", 500)
	default:
		s.markDownloadedOperationPending(operationID, "ambiguous",
			"Состояние файловой операции неоднозначно. Требуется ручная проверка.")
		return apiError("DOWNLOADED_OPERATION_PARTIAL",
			"Состояние файловой операции неоднозначно. Требуется восстановление или ручная проверка.", 500)
	}
}

func (s *Service) handleDeleteError(operationID int64, plan operationPlan, deleteErr error) error {
	present := s.downloadedFileMatches(plan.opCtx.canonicalRoot,
		plan.sourceRelative, plan.sourceIdentity, plan.row.sizeBytes)
	if errors.Is(deleteErr, os.ErrNotExist) || !present {
		s.markDownloadedOperationPending(operationID, "prepared",
			"Операция удаления не подтверждена. Требуется восстановление.")
		return apiError("DOWNLOADED_OPERATION_PARTIAL",
			"Операция удаления не подтверждена. Требуется восстановление или ручная проверка.", 500)
	}
	s.markDownloadedOperationError(operationID, "interrupted",
		"Операция удаления прервана до изменения файла; файл и запись сохранены.")
	return mapDownloadedFileError(deleteErr)
}

func (s *Service) applyOperation(ctx context.Context, operationID int64, plan operationPlan) error {
	current, err := s.operationContext(ctx)
	if err != nil || current.rootIdentity != plan.opCtx.rootIdentity || current.canonicalRoot != plan.opCtx.canonicalRoot {
		s.markDownloadedOperationPending(operationID, "prepared", "Хранилище изменилось после файловой операции.")
		return apiError("DOWNLOADED_OPERATION_PARTIAL", "Хранилище изменилось; требуется восстановление.", 500)
	}
	source, err := fileguard.ResolvePath(current.canonicalRoot, plan.sourceRelative)
	if err != nil {
		s.markDownloadedOperationPending(operationID, "ambiguous", "Исходный путь не подтверждён.")
		return apiError("DOWNLOADED_OPERATION_PARTIAL", "Требуется сверка исходного пути.", 500)
	}
	_, err = os.Lstat(source)
	if !errors.Is(err, os.ErrNotExist) || (plan.targetRelative != "" && !s.downloadedFileMatches(current.canonicalRoot, plan.targetRelative, plan.sourceIdentity, plan.row.sizeBytes)) {
		s.markDownloadedOperationPending(operationID, "ambiguous", "Фактическое состояние после операции неоднозначно.")
		return apiError("DOWNLOADED_OPERATION_PARTIAL", "Требуется сверка файлов после операции.", 500)
	}

	reader := fileguard.NewUsageReader(ctx, s.DB, s.source, current.roots)
	err = s.checkOperationUsage(reader, plan.row, plan.sourceRelative, "", true, operationID)
	if err == nil && plan.targetRelative != "" {
		err = s.checkOperationUsage(reader, plan.row, plan.targetRelative, plan.sourceIdentity, false, operationID)
	}
	if err != nil {
		s.markDownloadedOperationPending(operationID, "prepared", "Состояние использования изменилось после операции: "+err.Error())
		return apiError("DOWNLOADED_OPERATION_PARTIAL", "Не удалось подтвердить освобождение файлов после операции. Требуется восстановление.", 500)
	}

	if err := s.applyOperationDatabase(ctx, operationID, plan); err != nil {
		s.markDownloadedOperationPending(operationID, "prepared",
			"Файл изменён на диске, но индекс не обновлён. Требуется восстановление.")
		return apiError("DOWNLOADED_OPERATION_PARTIAL",
			"Файл изменён на диске, но индекс не обновлён. Намерение сохранено для восстановления.", 500)
	}
	if err := s.cleanupAfterOperation(operationID, plan.opCtx, plan.operation, plan.sourceRelative); err != nil {
		s.markDownloadedOperationPending(operationID, "db_applied",
			"Операция применена, но очистка пустых каталогов не завершена.")
		return apiError("DOWNLOADED_OPERATION_PARTIAL",
			"Операция применена, но очистка пустых каталогов не завершена.", 500)
	}
	if err := completeDownloadedOperation(s.DB, operationID); err != nil {
		return err
	}
	return nil
}

func (s *Service) applyOperationDatabase(ctx context.Context, operationID int64, plan operationPlan) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().UnixMilli()
	var result sql.Result
	switch plan.operation {
	case operationRename:
		fileType := "other"
		if mediascan.IsVideoFile(path.Base(plan.targetRelative)) {
			fileType = "video"
		}
		result, err = tx.Exec(`UPDATE downloaded_files SET relative_path = ?, file_type = ?,
			last_seen_at = ?, availability_state = 'present', root_identity = ?,
			version = version + 1, updated_at = ?
			WHERE id = ? AND trashed_at IS NULL AND version = ?`,
			plan.targetRelative, fileType, now, nullableString(plan.opCtx.indexRootIdentity),
			now, plan.row.id, plan.row.version)
	case operationTrash:
		result, err = tx.Exec(`UPDATE downloaded_files SET original_relative_path = ?,
			relative_path = ?, trash_relative_path = ?, trashed_at = ?,
			availability_state = 'trashed', root_identity = ?,
			version = version + 1, updated_at = ?
			WHERE id = ? AND trashed_at IS NULL AND version = ?`,
			plan.row.relativePath, plan.targetRelative, plan.targetRelative, now,
			nullableString(plan.opCtx.indexRootIdentity), now, plan.row.id, plan.row.version)
	case operationRestore:
		fileType := "other"
		if mediascan.IsVideoFile(path.Base(plan.targetRelative)) {
			fileType = "video"
		}
		result, err = tx.Exec(`UPDATE downloaded_files SET relative_path = ?, file_type = ?,
			original_relative_path = NULL, trash_relative_path = NULL, trashed_at = NULL,
			availability_state = 'present', root_identity = ?, last_seen_at = ?,
			version = version + 1, updated_at = ?
			WHERE id = ? AND trashed_at IS NOT NULL AND version = ?`,
			plan.targetRelative, fileType, nullableString(plan.opCtx.indexRootIdentity),
			now, now, plan.row.id, plan.row.version)
	case operationDelete:
		result, err = tx.Exec(`DELETE FROM downloaded_files
			WHERE id = ? AND trashed_at IS NOT NULL AND version = ?`,
			plan.row.id, plan.row.version)
	default:
		return apiError("VALIDATION_ERROR", "Неизвестная операция со скачанным файлом.", 400)
	}
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("downloaded file row changed during operation")
	}
	if err := markDownloadedOperationApplied(tx, operationID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) cleanupAfterOperation(operationID int64, opCtx downloadsOperationContext, operation, sourceRelative string) error {
	root := opCtx.canonicalRoot
	switch operation {
	case operationRename:
		return nil
	case operationTrash:
		return s.cleanupDownloadParents(root, sourceRelative, "", operationID, opCtx.rootIdentity)
	case operationRestore, operationDelete:
		return s.cleanupDownloadParents(root, sourceRelative, downloadsTrashDirectory, operationID, opCtx.rootIdentity)
	default:
		return nil
	}
}

// CleanupImportedParents is called after the import journal and indexes are committed.
// The caller holds the shared operation gate; cleanup is optional and never recursive.
func (s *Service) CleanupImportedParents(source ImportSource, historyID int64) error {
	return s.cleanupDownloadParents(source.RootPath, source.RelativePath, "", historyID, source.RootIdentity)
}

/*
 * cleanupDownloadParents удаляет только пустые каталоги от родителя файла
 * вверх до заданной границы. Пустой boundary означает корень загрузок,
 * непустой — служебный каталог корзины; сама граница и служебные каталоги
 * .reelshelf-* не удаляются. Непустые и посторонние каталоги сохраняются.
 */
func (s *Service) cleanupDownloadParents(root, relative, boundary string, operationID int64, expectedRootIdentity string) error {
	opCtx, err := s.operationContext(s.ctx)
	if err != nil {
		return err
	}
	if opCtx.rootIdentity != expectedRootIdentity || opCtx.canonicalRoot != root {
		return apiError("DOWNLOADS_STORAGE_MISMATCH", "Корень изменился перед очисткой.", 503)
	}
	reader := fileguard.NewUsageReader(s.ctx, s.DB, s.source, opCtx.roots)
	directory := path.Dir(relative)
	for directory != "" && directory != "." && directory != "/" {
		if boundary == "" {
			if directory == downloadsTrashDirectory || insideTrashDirectory(directory) {
				return nil
			}
		} else {
			if directory == boundary || !strings.HasPrefix(directory, boundary+"/") {
				return nil
			}
		}
		for _, segment := range strings.Split(directory, "/") {
			if strings.HasPrefix(strings.ToLower(segment), serviceDirectoryPrefix) && boundary == "" {
				return nil
			}
		}
		reserved, err := reader.DirectoryReserved(directory, operationID)
		if err != nil {
			return err
		}
		if reserved {
			return nil
		}
		absolute := filepath.Join(root, filepath.FromSlash(directory))
		if err := fileguard.CheckStorage(s.storage, fileguard.RootDownloads, absolute); err != nil {
			return err
		}
		if err := mediafiles.RemoveEmptyDirectory(root, absolute); err != nil {
			return err
		}
		parent := path.Dir(directory)
		if parent == directory {
			break
		}
		directory = parent
	}
	return nil
}
