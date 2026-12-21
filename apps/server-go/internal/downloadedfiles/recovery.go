package downloadedfiles

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"reelshelf/server/internal/fileguard"
	"reelshelf/server/internal/mediafiles"
)

type pendingDownloadedOperation struct {
	id               int64
	historyType      string
	downloadedFileID int64
	rootKind         string
	expectedVersion  int
	rootIdentity     string
	fileIdentity     string
	source           string
	target           string
	phase            string
	status           string
}

type downloadsRecoveryContext struct {
	canonicalRoot string
	rootIdentity  string
	roots         fileguard.Roots
}

type downloadedRecoveryRow struct {
	relativePath         string
	fileIdentity         string
	sizeBytes            int64
	availability         string
	version              int
	originalRelativePath sql.NullString
	trashRelativePath    sql.NullString
	trashedAt            sql.NullInt64
}

type recoveryFileState int

const (
	recoveryFileMissing recoveryFileState = iota
	recoveryFilePresent
	recoveryFileAmbiguous
)

func operationForHistoryType(historyType string) string {
	switch historyType {
	case historyDownloadedRename:
		return operationRename
	case historyDownloadedTrash:
		return operationTrash
	case historyDownloadedRestore:
		return operationRestore
	case historyDownloadedDelete:
		return operationDelete
	default:
		return ""
	}
}

/*
 * RecoverInterrupted разбирает прерванные операции скачанных файлов по
 * сохранённому намерению. Он обрабатывает только собственные типы
 * operation_history и не затрагивает библиотечные операции или удаление
 * torrent-задач этапа 4. Отсутствие или недоступность корня не считается
 * успехом: намерение остаётся в состоянии partial и повторяется позже.
 */
func (s *Service) RecoverInterrupted() error {
	release, ok := s.gate.TryAcquire()
	if !ok {
		return nil
	}
	defer release()
	return s.recoverPendingLocked(false)
}

func (s *Service) downloadsRecoveryContext(ctx context.Context) (downloadsRecoveryContext, string, error) {
	op, err := s.operationContext(ctx)
	if err != nil {
		return downloadsRecoveryContext{}, err.Error(), err
	}
	return downloadsRecoveryContext{canonicalRoot: op.canonicalRoot, rootIdentity: op.rootIdentity, roots: op.roots}, "", nil
}

func (s *Service) loadPendingDownloadedOperations(ctx context.Context) ([]pendingDownloadedOperation, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, type, coalesce(downloaded_file_id, 0),
		coalesce(root_kind, ''), coalesce(expected_version, 0), coalesce(root_identity, ''),
		coalesce(file_identity, ''), coalesce(source_path, ''), coalesce(target_path, ''),
		coalesce(phase, ''), status
		FROM operation_history
		WHERE type IN ('downloaded_rename', 'downloaded_trash', 'downloaded_restore', 'downloaded_delete')
			AND (status = 'running'
				OR (status = 'partial' AND phase IN ('prepared', 'db_applied', 'ambiguous')))
		ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var operations []pendingDownloadedOperation
	for rows.Next() {
		var item pendingDownloadedOperation
		if err := rows.Scan(&item.id, &item.historyType, &item.downloadedFileID,
			&item.rootKind, &item.expectedVersion, &item.rootIdentity,
			&item.fileIdentity, &item.source, &item.target, &item.phase, &item.status); err != nil {
			return nil, err
		}
		operations = append(operations, item)
	}
	return operations, rows.Err()
}

/*
 * recoverPendingLocked пытается восстановить все намерения скачанных файлов.
 * Каждая независимая запись обрабатывается отдельно, поэтому повреждённая
 * или неоднозначная чужая операция не мешает восстановить остальные.
 * requireResolved=true используется перед сканированием и сменой состояния:
 * пока есть неразрешённые намерения, полный обход корня запрещён.
 */
func (s *Service) recoverPendingLocked(requireResolved bool) error {
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	operations, err := s.loadPendingDownloadedOperations(ctx)
	if err != nil {
		return err
	}
	if len(operations) > 0 {
		recoveryCtx, failure, cause := s.downloadsRecoveryContext(ctx)
		if failure != "" {
			var deferErr error
			for _, item := range operations {
				if err := s.markRecoveryDeferred(item, failure); err != nil && deferErr == nil {
					deferErr = err
				}
			}
			if deferErr != nil {
				return deferErr
			}
			if requireResolved {
				return cause
			}
			return nil
		}
		var firstErr error
		for _, item := range operations {
			if err := s.recoverDownloadedOperation(ctx, recoveryCtx, item); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if firstErr != nil {
			return firstErr
		}
	}
	if !requireResolved {
		return nil
	}
	var unresolved int
	err = s.DB.QueryRowContext(ctx, `SELECT count(*) FROM operation_history
		WHERE type IN ('downloaded_rename', 'downloaded_trash', 'downloaded_restore', 'downloaded_delete')
			AND (status = 'running'
				OR (status = 'partial' AND phase IN ('prepared', 'db_applied', 'ambiguous')))`).Scan(&unresolved)
	if err != nil {
		return err
	}
	if unresolved > 0 {
		return apiError("DOWNLOADED_RECOVERY_REQUIRED",
			"Есть прерванная операция со скачанным файлом, требующая восстановления или ручной проверки.", 409)
	}
	pending, err := fileguard.HasPendingOperations(ctx, s.DB)
	if err != nil {
		return err
	}
	if pending {
		return apiError("DOWNLOADED_OPERATION_IN_PROGRESS", "Сканирование отложено: есть незавершённая файловая операция или импорт.", 409)
	}
	return nil
}

func (s *Service) loadRecoveryRow(ctx context.Context, id int64) (downloadedRecoveryRow, bool, error) {
	var row downloadedRecoveryRow
	err := s.DB.QueryRowContext(ctx, `SELECT relative_path, coalesce(file_identity, ''),
		size_bytes, availability_state, version, original_relative_path,
		trash_relative_path, trashed_at FROM downloaded_files WHERE id = ?`, id).Scan(
		&row.relativePath, &row.fileIdentity, &row.sizeBytes, &row.availability,
		&row.version, &row.originalRelativePath, &row.trashRelativePath, &row.trashedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return row, false, nil
	}
	return row, err == nil, err
}

func (s *Service) recoverDownloadedOperation(ctx context.Context,
	recoveryCtx downloadsRecoveryContext, item pendingDownloadedOperation) error {
	kind := operationForHistoryType(item.historyType)
	if kind == "" {
		return s.markRecoveryDeferred(item, "Не удалось определить тип прерванной операции.")
	}
	if item.rootKind != string(fileguard.RootDownloads) || item.rootIdentity == "" {
		return s.markRecoveryTerminal(item, "partial", "ambiguous",
			"Прерванная операция относится к неизвестному корню. Файлы не изменялись; требуется ручная проверка.")
	}
	if item.rootIdentity != recoveryCtx.rootIdentity {
		return s.markRecoveryDeferred(item,
			"Подключено другое хранилище вместо корня прерванной операции. Восстановление отложено.")
	}
	if item.downloadedFileID <= 0 || item.expectedVersion <= 0 || item.source == "" || item.fileIdentity == "" || !validRecoveryPaths(kind, item.source, item.target) {
		return s.markRecoveryTerminal(item, "partial", "ambiguous", "Намерение операции неполно или содержит недопустимые пути.")
	}
	if item.phase == "db_applied" {
		if err := s.verifyAppliedRecovery(ctx, recoveryCtx, item, kind); err != nil {
			return s.markRecoveryDeferred(item, "Не удалось подтвердить применённую операцию: "+err.Error())
		}
		if err := s.cleanupRecoveryOperation(recoveryCtx.canonicalRoot, kind, item.source, item.id, item.rootIdentity); err != nil {
			return s.markRecoveryTerminal(item, "partial", "db_applied",
				"Операция применена в базе, но очистка пустых каталогов не завершена.")
		}
		return s.markRecoveryTerminal(item, "completed", "db_applied", "")
	}
	if item.phase != "prepared" && item.phase != "ambiguous" && item.phase != "" {
		return s.markRecoveryTerminal(item, "partial", "ambiguous",
			"Не удалось определить состояние прерванной операции. Файлы не изменялись; требуется ручная проверка.")
	}
	if item.phase == "" {
		return s.markRecoveryTerminal(item, "partial", "ambiguous",
			"Намерение операции не содержит фазы. Файлы не изменялись; требуется ручная проверка.")
	}
	if item.downloadedFileID <= 0 || item.source == "" || item.fileIdentity == "" {
		return s.markRecoveryTerminal(item, "partial", "ambiguous",
			"Намерение операции неполно. Файлы не изменялись; требуется ручная проверка.")
	}
	row, found, err := s.loadRecoveryRow(ctx, item.downloadedFileID)
	if err != nil {
		return err
	}
	if !found {
		return s.markRecoveryTerminal(item, "partial", "ambiguous",
			"Запись скачанного файла для прерванной операции отсутствует. Файлы не изменялись; требуется ручная проверка.")
	}
	if row.version != item.expectedVersion || row.fileIdentity != item.fileIdentity {
		return s.markRecoveryTerminal(item, "partial", "ambiguous",
			"Версия записи скачанного файла изменилась. Файлы не изменялись; требуется ручная проверка.")
	}
	if kind == operationDelete {
		return s.recoverDownloadedDelete(ctx, item, row, recoveryCtx)
	}
	if item.target == "" {
		return s.markRecoveryTerminal(item, "partial", "ambiguous",
			"Намерение перемещения не содержит целевого пути. Файлы не изменялись; требуется ручная проверка.")
	}
	if err := validateRecoveryRowState(kind, item, row); err != nil {
		return s.markRecoveryTerminal(item, "partial", "ambiguous", err.Error())
	}
	sourcePath, sourceState, sourceReason := inspectDownloadedRecoveryFile(
		recoveryCtx.canonicalRoot, item.source, item.fileIdentity, row.sizeBytes)
	targetPath, targetState, targetReason := inspectDownloadedRecoveryFile(
		recoveryCtx.canonicalRoot, item.target, item.fileIdentity, row.sizeBytes)
	if sourceState == recoveryFileAmbiguous || targetState == recoveryFileAmbiguous {
		reason := sourceReason
		if reason == "" {
			reason = targetReason
		}
		return s.markRecoveryTerminal(item, "partial", "ambiguous",
			"Состояние прерванной операции неоднозначно: "+reason+". Файлы и запись сохранены.")
	}
	switch {
	case sourceState == recoveryFilePresent && targetState == recoveryFileMissing:
		return s.markRecoveryTerminal(item, "error", "interrupted",
			"Операция прервана до изменения файла; файл остался на исходном месте.")
	case sourceState == recoveryFileMissing && targetState == recoveryFilePresent:
		if err := s.checkRecoveryMove(ctx, recoveryCtx, item, targetPath); err != nil {
			return s.markRecoveryDeferred(item, "Восстановление отложено: "+err.Error())
		}
		if err := s.rollbackRecoveredMove(item, kind, recoveryCtx.canonicalRoot, targetPath, sourcePath); err != nil {
			return s.markRecoveryTerminal(item, "partial", "ambiguous",
				"Не удалось безопасно вернуть файл на исходный путь: требуется ручная проверка.")
		}
		return s.markRecoveryTerminal(item, "error", "rolled_back",
			"Операция была прервана после перемещения файла; файл возвращён на исходное место.")
	case sourceState == recoveryFileMissing && targetState == recoveryFileMissing:
		return s.markRecoveryTerminal(item, "partial", "ambiguous",
			"Файл отсутствует и по исходному, и по целевому пути. Требуется ручная проверка.")
	default:
		return s.markRecoveryTerminal(item, "partial", "ambiguous",
			"Файл присутствует и по исходному, и по целевому пути. Автоматическое восстановление не выполнялось.")
	}
}

// The database phase is atomic, but the filesystem may have changed before
// restart. Only finish the journal after checking the applied row and payload.
func (s *Service) verifyAppliedRecovery(ctx context.Context, rc downloadsRecoveryContext, item pendingDownloadedOperation, kind string) error {
	row, found, err := s.loadRecoveryRow(ctx, item.downloadedFileID)
	if err != nil {
		return err
	}
	if kind == operationDelete {
		if found {
			return apiError("DOWNLOADED_RECOVERY_REQUIRED", "Удалённая запись снова существует.", 409)
		}
		_, state, _ := inspectDownloadedRecoveryFile(rc.canonicalRoot, item.source, item.fileIdentity, 0)
		if state != recoveryFileMissing {
			return apiError("DOWNLOADED_RECOVERY_REQUIRED", "Путь удаления снова занят.", 409)
		}
		return s.checkRecoveryPath(ctx, rc, item, item.source, "", true)
	}
	if !found || row.version != item.expectedVersion+1 || row.relativePath != item.target || row.fileIdentity != item.fileIdentity || row.trashedAt.Valid != (kind == operationTrash) {
		return apiError("DOWNLOADED_RECOVERY_REQUIRED", "Индекс не соответствует применённой операции.", 409)
	}
	_, state, _ := inspectDownloadedRecoveryFile(rc.canonicalRoot, item.target, item.fileIdentity, row.sizeBytes)
	if state != recoveryFilePresent {
		return apiError("DOWNLOADED_RECOVERY_REQUIRED", "Целевой файл не подтверждён.", 409)
	}
	return nil
}

func validRecoveryPaths(kind, source, target string) bool {
	userPath := func(p string) bool { _, err := validateDownloadedUserPath(p); return err == nil }
	trashPath := func(p string) bool {
		_, err := fileguard.ValidateRelativePath(p)
		return err == nil && insideTrashDirectory(p)
	}
	switch kind {
	case operationRename:
		return userPath(source) && userPath(target) && filepath.Dir(source) == filepath.Dir(target) && source != target
	case operationTrash:
		return userPath(source) && trashPath(target)
	case operationRestore:
		return trashPath(source) && userPath(target)
	case operationDelete:
		return trashPath(source) && target == ""
	}
	return false
}

func (s *Service) checkRecoveryPath(ctx context.Context, rc downloadsRecoveryContext, item pendingDownloadedOperation, relative, identity string, missing bool) error {
	reader := fileguard.NewUsageReader(ctx, s.DB, s.source, rc.roots)
	row := operationFileRow{id: item.downloadedFileID}
	return s.checkOperationUsage(reader, row, relative, identity, missing, item.id)
}

func (s *Service) checkRecoveryMove(ctx context.Context, rc downloadsRecoveryContext, item pendingDownloadedOperation, targetPath string) error {
	current, err := s.operationContext(ctx)
	if err != nil {
		return err
	}
	if current.rootIdentity != rc.rootIdentity || current.canonicalRoot != rc.canonicalRoot {
		return apiError("DOWNLOADS_STORAGE_MISMATCH", "Корень изменился.", 503)
	}
	info, err := os.Lstat(targetPath)
	if err != nil {
		return err
	}
	identity, err := fileguard.FileIdentity(info)
	if err != nil || identity != item.fileIdentity || !info.Mode().IsRegular() || !fileguard.SinglePhysicalLink(info) {
		return apiError("DOWNLOADED_FILE_CHANGED", "Файл восстановления изменился.", 409)
	}
	reader := fileguard.NewUsageReader(ctx, s.DB, s.source, rc.roots)
	row := operationFileRow{id: item.downloadedFileID}
	if err = s.checkOperationUsage(reader, row, item.target, item.fileIdentity, false, item.id); err != nil {
		return err
	}
	return s.checkOperationUsage(reader, row, item.source, "", true, item.id)
}

func validateRecoveryRowState(kind string, item pendingDownloadedOperation, row downloadedRecoveryRow) error {
	switch kind {
	case operationRename:
		if row.trashedAt.Valid || row.relativePath != item.source {
			return apiError("DOWNLOADED_RECOVERY_UNAVAILABLE",
				"Запись файла не соответствует намерению переименования. Требуется ручная проверка.", 409)
		}
	case operationTrash:
		if row.trashedAt.Valid || row.relativePath != item.source {
			return apiError("DOWNLOADED_RECOVERY_UNAVAILABLE",
				"Запись файла не соответствует намерению перемещения в корзину. Требуется ручная проверка.", 409)
		}
	case operationRestore:
		if !row.trashedAt.Valid || !row.trashRelativePath.Valid ||
			row.trashRelativePath.String != item.source || !row.originalRelativePath.Valid ||
			row.originalRelativePath.String != item.target {
			return apiError("DOWNLOADED_RECOVERY_UNAVAILABLE",
				"Запись корзины не соответствует намерению восстановления. Требуется ручная проверка.", 409)
		}
	}
	return nil
}

func inspectDownloadedRecoveryFile(root, relative, expectedIdentity string, expectedSize int64) (string, recoveryFileState, string) {
	if relative == "" {
		return "", recoveryFileAmbiguous, "некорректный сохранённый путь"
	}
	clean, err := fileguard.ValidateRelativePath(relative)
	if err != nil {
		return "", recoveryFileAmbiguous, "некорректный сохранённый путь"
	}
	absolute, err := fileguard.ResolvePath(root, clean)
	if err != nil {
		if errors.Is(err, fileguard.ErrInvalidRelativePath) || errors.Is(err, fileguard.ErrPathOutsideRoot) {
			return "", recoveryFileAmbiguous, "путь выходит за пределы корня или проходит через символическую ссылку"
		}
		return "", recoveryFileAmbiguous, "не удалось проверить файл"
	}
	info, err := os.Lstat(absolute)
	if errors.Is(err, os.ErrNotExist) {
		return absolute, recoveryFileMissing, ""
	}
	if err != nil {
		return absolute, recoveryFileAmbiguous, "не удалось проверить файл"
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return absolute, recoveryFileAmbiguous, "путь не является обычным файлом"
	}
	if expectedSize > 0 && info.Size() != expectedSize {
		return absolute, recoveryFileAmbiguous, "размер файла не совпадает с сохранённой записью"
	}
	actual, err := fileguard.FileIdentity(info)
	if err != nil || expectedIdentity == "" || actual != expectedIdentity {
		return absolute, recoveryFileAmbiguous, "идентичность файла не совпадает с сохранённой перед операцией"
	}
	return absolute, recoveryFilePresent, ""
}

func (s *Service) rollbackRecoveredMove(item pendingDownloadedOperation, kind, root, targetPath, sourcePath string) error {
	if err := mediafiles.Move(root, targetPath, sourcePath); err != nil {
		return err
	}
	if kind == operationTrash {
		_ = s.cleanupDownloadParents(root, item.target, downloadsTrashDirectory, item.id, item.rootIdentity)
	}
	return nil
}

func (s *Service) recoverDownloadedDelete(ctx context.Context, item pendingDownloadedOperation, row downloadedRecoveryRow, recoveryCtx downloadsRecoveryContext) error {
	root := recoveryCtx.canonicalRoot
	if !row.trashedAt.Valid || !row.trashRelativePath.Valid ||
		row.trashRelativePath.String != item.source {
		return s.markRecoveryTerminal(item, "partial", "ambiguous",
			"Запись корзины не соответствует намерению удаления. Требуется ручная проверка.")
	}
	clean, err := fileguard.ValidateRelativePath(item.source)
	if err != nil || !insideTrashDirectory(clean) {
		return s.markRecoveryTerminal(item, "partial", "ambiguous",
			"Путь удаляемого файла не принадлежит корзине. Удаление не выполнялось.")
	}
	_, state, reason := inspectDownloadedRecoveryFile(root, item.source, item.fileIdentity, row.sizeBytes)
	switch state {
	case recoveryFileMissing:
		if err := s.checkRecoveryPath(ctx, recoveryCtx, item, item.source, "", true); err != nil {
			return s.markRecoveryDeferred(item, "Удаление отложено: "+err.Error())
		}
		if err := s.completeRecoveredDelete(item, row); err != nil {
			if errors.Is(err, errRecoveredDeleteConflict) {
				return s.markRecoveryTerminal(item, "partial", "ambiguous",
					"Запись удаляемого файла изменилась во время восстановления. Требуется ручная проверка.")
			}
			return err
		}
		if err := s.cleanupRecoveryOperation(root, operationDelete, item.source, item.id, item.rootIdentity); err != nil {
			return s.markRecoveryTerminal(item, "partial", "db_applied",
				"Удаление завершено при восстановлении, но очистка пустых каталогов не завершена.")
		}
		return s.markRecoveryTerminal(item, "completed", "db_applied", "")
	case recoveryFilePresent:
		return s.markRecoveryTerminal(item, "error", "interrupted",
			"Операция удаления прервана до изменения файла; запись и файл сохранены.")
	default:
		return s.markRecoveryTerminal(item, "partial", "ambiguous",
			"Состояние прерванного удаления неоднозначно: "+reason+". Требуется ручная проверка.")
	}
}

var errRecoveredDeleteConflict = errors.New("downloaded file changed during recovered delete")

func (s *Service) completeRecoveredDelete(item pendingDownloadedOperation, row downloadedRecoveryRow) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`DELETE FROM downloaded_files
		WHERE id = ? AND trashed_at IS NOT NULL AND version = ?`, item.downloadedFileID, row.version)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return errRecoveredDeleteConflict
	}
	if _, err := tx.Exec(`UPDATE operation_history SET phase = 'db_applied' WHERE id = ?`, item.id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	item.phase = "db_applied"
	return nil
}

func (s *Service) cleanupRecoveryOperation(root, kind, source string, operationID int64, rootIdentity string) error {
	switch kind {
	case operationTrash:
		return s.cleanupDownloadParents(root, source, "", operationID, rootIdentity)
	case operationRestore, operationDelete:
		return s.cleanupDownloadParents(root, source, downloadsTrashDirectory, operationID, rootIdentity)
	default:
		return nil
	}
}

func (s *Service) markRecoveryDeferred(item pendingDownloadedOperation, message string) error {
	_, err := s.DB.Exec(`UPDATE operation_history SET status = 'partial', completed_at = NULL,
		phase = CASE WHEN phase IS NULL OR phase = '' THEN 'ambiguous' ELSE phase END,
		error_message = ? WHERE id = ?`, message, item.id)
	return err
}

func (s *Service) markRecoveryTerminal(item pendingDownloadedOperation, status, phase, message string) error {
	var cause any
	if strings.TrimSpace(message) != "" {
		cause = message
	}
	_, err := s.DB.Exec(`UPDATE operation_history SET status = ?, phase = ?, completed_at = ?,
		error_message = ? WHERE id = ?`, status, phase, time.Now().UTC().UnixMilli(), cause, item.id)
	return err
}
