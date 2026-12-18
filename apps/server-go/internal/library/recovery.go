package library

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"reelshelf/server/internal/mediafiles"
)

type pendingFileOperation struct {
	id       int64
	kind     string
	title    string
	mediaID  sql.NullInt64
	source   string
	target   string
	phase    string
	status   string
	identity string
}

type recoveryFileState int

const (
	recoveryMissing recoveryFileState = iota
	recoveryPresent
	recoveryAmbiguous
)

func recoveryRelativePath(relative string) (string, bool) {
	if relative == "" {
		return "", false
	}
	name := filepath.FromSlash(relative)
	if filepath.IsAbs(name) || !filepath.IsLocal(name) || name == "." {
		return "", false
	}
	return name, true
}

func inspectRecoveryFile(root, relative string, expectedSize int64, expectedIdentity string) (string, recoveryFileState, string) {
	name, ok := recoveryRelativePath(relative)
	if !ok {
		return "", recoveryAmbiguous, "некорректный сохранённый путь"
	}
	path := filepath.Join(root, name)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return path, recoveryMissing, ""
	}
	if err != nil {
		return path, recoveryAmbiguous, fmt.Sprintf("не удалось проверить файл: %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return path, recoveryAmbiguous, "путь не является обычным файлом"
	}
	if expectedSize > 0 && info.Size() != expectedSize {
		return path, recoveryAmbiguous, "размер файла не совпадает с сохранённой записью"
	}
	if expectedIdentity != "" {
		actualIdentity, identityErr := identifyFile(info)
		if identityErr != nil || actualIdentity != expectedIdentity {
			return path, recoveryAmbiguous, "идентичность файла не совпадает с сохранённой перед операцией"
		}
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return path, recoveryAmbiguous, "файл находится через символическую ссылку"
	}
	return path, recoveryPresent, ""
}

func (s *service) loadRecoveryOperations() ([]pendingFileOperation, error) {
	rows, err := s.db.Query(`SELECT id, type, title, media_file_id, coalesce(source_path, ''),
		coalesce(target_path, ''), coalesce(phase, ''), status, coalesce(file_identity, '')
		FROM operation_history
		WHERE type IN ('rename', 'trash', 'restore', 'delete')
		AND ((status = 'running' AND phase IS NOT NULL AND phase <> '')
			OR (status = 'partial' AND phase IN ('prepared', 'db_applied', 'ambiguous')))
		ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var operations []pendingFileOperation
	for rows.Next() {
		var item pendingFileOperation
		if err := rows.Scan(&item.id, &item.kind, &item.title, &item.mediaID,
			&item.source, &item.target, &item.phase, &item.status, &item.identity); err != nil {
			return nil, err
		}
		operations = append(operations, item)
	}
	return operations, rows.Err()
}

func (s *service) recoveryContext() (string, string, error) {
	rootValue, err := s.mediaRoot()
	if err != nil {
		return "", "", err
	}
	if rootValue == "" {
		public := &apiError{"MEDIA_NOT_CONFIGURED", "Каталог медиатеки не настроен. Укажите путь в настройках.", 409}
		return "", public.Message, public
	}
	if err := s.checkMediaStorage(rootValue); err != nil {
		public := mediaStorageError(err)
		return "", public.Error(), public
	}
	if err := s.checkMediaTree(rootValue); err != nil {
		public := mediaStorageError(err)
		return "", public.Error(), public
	}
	canonical, err := filepath.EvalSymlinks(rootValue)
	if err != nil {
		public := &apiError{"MEDIA_STORAGE_UNAVAILABLE", "Обязательное хранилище медиатеки недоступно. Проверьте точку монтирования.", 503}
		return "", public.Message, public
	}
	return canonical, "", nil
}

/*
 * RecoverInterrupted разбирает файловые операции, прерванные между
 * изменением файловой системы и обновлением SQLite. Намерение операции
 * записывается в operation_history до перемещения файла (phase='prepared'),
 * а переход media_files и phase='db_applied' выполняются одной транзакцией.
 *
 * Если файл ещё лежит по исходному пути, операция не начиналась. Если он
 * уже по целевому пути, а база не изменена, принадлежность проверяется по
 * сохранённой паре устройство+inode (а также размеру и mtime), после чего
 * перемещение безопасно откатывается через mediafiles.Move без перезаписи.
 * Любое неоднозначное сочетание не изменяется и сохраняется как
 * диагностическое состояние partial/ambiguous.
 *
 * При отсутствии каталога медиатеки или несовпадении идентичности хранилища
 * восстановление откладывается; последующие сканирование или изменение
 * файлов сначала повторят его под общей блокировкой.
 */
func (s *service) RecoverInterrupted() error {
	release, ok := s.gate.TryAcquire()
	if !ok {
		return &apiError{"OPERATION_IN_PROGRESS", "Дождитесь завершения текущих файловых операций.", 409}
	}
	defer release()
	return s.recoverPendingLocked(false)
}

// RecoverDeferredLocked повторяет отложенное восстановление под уже
// захваченной общей блокировкой. Вызывающий обязан удерживать s.gate.
func (s *service) RecoverDeferredLocked() error {
	return s.recoverPendingLocked(true)
}

func (s *service) recoverPendingLocked(requireResolved bool) error {
	operations, err := s.loadRecoveryOperations()
	if err != nil {
		return err
	}
	if len(operations) > 0 {
		root, failure, cause := s.recoveryContext()
		if failure != "" {
			for _, item := range operations {
				message := "Восстановление прерванной операции отложено: " + failure
				if err := s.markRecoveryDeferred(item, message); err != nil {
					return err
				}
			}
			if requireResolved {
				return cause
			}
			return nil
		}
		for _, item := range operations {
			if err := s.recoverFileOperation(root, item); err != nil {
				return err
			}
		}
	}
	if !requireResolved {
		return nil
	}
	var unresolved int
	err = s.db.QueryRow(`SELECT count(*) FROM operation_history
		WHERE type IN ('rename', 'trash', 'restore', 'delete')
		AND (status = 'running'
			OR (status = 'partial' AND phase IN ('prepared', 'db_applied', 'ambiguous')))`).Scan(&unresolved)
	if err != nil {
		return err
	}
	if unresolved > 0 {
		return &apiError{
			"OPERATION_RECOVERY_REQUIRED",
			"Есть прерванная файловая операция, требующая восстановления или ручной проверки. Сканирование и изменения файлов заблокированы до устранения причины.",
			409,
		}
	}
	return nil
}

func (s *service) recoverExpectedSize(item pendingFileOperation) (int64, bool, error) {
	if !item.mediaID.Valid {
		return 0, false, nil
	}
	var size int64
	err := s.db.QueryRow("SELECT size_bytes FROM media_files WHERE id = ?", item.mediaID.Int64).Scan(&size)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return size, true, nil
}

func (s *service) recoverFileOperation(root string, item pendingFileOperation) error {
	size, found, err := s.recoverExpectedSize(item)
	if err != nil {
		return err
	}
	if !found && item.kind != "delete" {
		return s.markRecoveryTerminal(item, "partial", "ambiguous",
			"Запись media_files для прерванной операции отсутствует. Файлы не изменялись; требуется ручная проверка.")
	}
	if item.phase == "db_applied" {
		if err := s.finishRecoveryCleanup(root, item); err != nil {
			return s.markRecoveryTerminal(item, "partial", "db_applied",
				"Операция применена в базе, но очистка каталогов не завершена: "+err.Error())
		}
		return s.markRecoveryTerminal(item, "completed", "db_applied", "")
	}
	// partial/ambiguous сохраняет исходное намерение операции. Повторная
	// проверка после ручного устранения конфликта снова проходит ту же
	// безопасную сверку путей и идентичности файла.
	if item.phase != "prepared" && item.phase != "ambiguous" {
		return s.markRecoveryTerminal(item, "partial", "ambiguous",
			"Не удалось определить состояние прерванной операции.")
	}

	if item.kind == "delete" {
		_, state, reason := inspectRecoveryFile(root, item.source, size, item.identity)
		switch state {
		case recoveryMissing:
			if err := s.completeRecoveredDelete(item); err != nil {
				return err
			}
			if err := s.cleanupRecoveryDelete(root, item.source); err != nil {
				return s.markRecoveryTerminal(item, "partial", "db_applied",
					"Удаление завершено при восстановлении, но очистка каталога корзины не выполнена: "+err.Error())
			}
			return s.markRecoveryTerminal(item, "completed", "db_applied", "")
		case recoveryPresent:
			return s.markRecoveryTerminal(item, "error", "interrupted",
				"Операция удаления прервана до изменения файла; запись и файл сохранены.")
		default:
			return s.markRecoveryTerminal(item, "partial", "ambiguous",
				"Состояние прерванного удаления неоднозначно: "+reason+". Требуется ручная проверка.")
		}
	}

	sourcePath, sourceState, sourceReason := inspectRecoveryFile(root, item.source, size, item.identity)
	targetPath, targetState, targetReason := inspectRecoveryFile(root, item.target, size, item.identity)
	if sourceState == recoveryAmbiguous || targetState == recoveryAmbiguous {
		reason := sourceReason
		if reason == "" {
			reason = targetReason
		}
		return s.markRecoveryTerminal(item, "partial", "ambiguous",
			"Состояние прерванной операции неоднозначно: "+reason+". Файлы и запись сохранены для ручной проверки.")
	}
	if item.source == item.target {
		if sourceState == recoveryPresent {
			return s.markRecoveryTerminal(item, "error", "interrupted",
				"Операция прервана до изменения базы данных; файл не изменён.")
		}
		return s.markRecoveryTerminal(item, "partial", "ambiguous",
			"Файл не найден по ожидаемому пути. Требуется ручная проверка.")
	}
	switch {
	case sourceState == recoveryPresent && targetState == recoveryMissing:
		return s.markRecoveryTerminal(item, "error", "interrupted",
			"Операция прервана до изменения файлов; файл остался на исходном месте.")
	case sourceState == recoveryMissing && targetState == recoveryPresent:
		if item.identity == "" {
			return s.markRecoveryTerminal(item, "partial", "ambiguous",
				"Журнал операции не содержит идентичности файла; автоматический откат не выполнялся. Требуется ручная проверка.")
		}
		if err := s.checkMediaStorage(targetPath); err != nil {
			return s.markRecoveryTerminal(item, "partial", "ambiguous",
				"Файл находится по целевому пути, но хранилище недоступно для безопасного отката.")
		}
		if err := s.checkMediaStorage(sourcePath); err != nil {
			return s.markRecoveryTerminal(item, "partial", "ambiguous",
				"Файл находится по целевому пути, но хранилище недоступно для безопасного отката.")
		}
		if err := mediafiles.Move(root, targetPath, sourcePath); err != nil {
			return s.markRecoveryTerminal(item, "partial", "ambiguous",
				"Не удалось безопасно вернуть файл на исходный путь: "+err.Error()+". Требуется ручная проверка.")
		}
		s.cleanupRecoveryTarget(root, item, targetPath)
		return s.markRecoveryTerminal(item, "error", "rolled_back",
			"Операция была прервана после перемещения файла; файл возвращён на исходное место.")
	case sourceState == recoveryMissing && targetState == recoveryMissing:
		return s.markRecoveryTerminal(item, "partial", "ambiguous",
			"Файл отсутствует и по исходному, и по целевому пути. Требуется ручная проверка.")
	default:
		return s.markRecoveryTerminal(item, "partial", "ambiguous",
			"Файл присутствует и по исходному, и по целевому пути. Автоматическое восстановление не выполнялось.")
	}
}

func (s *service) completeRecoveredDelete(item pendingFileOperation) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if item.mediaID.Valid {
		if _, err := tx.Exec("DELETE FROM media_files WHERE id = ?", item.mediaID.Int64); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE operation_history SET status = 'completed', completed_at = ?,
		error_message = NULL, phase = 'db_applied' WHERE id = ?`, time.Now().UnixMilli(), item.id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *service) cleanupRecoveryDelete(root, relative string) error {
	name, ok := recoveryRelativePath(relative)
	if !ok {
		return nil
	}
	target := filepath.Join(root, name)
	boundary := filepath.Join(root, ".reelshelf-trash")
	if !inside(boundary, target) {
		return nil
	}
	return s.cleanParent(root, boundary, target)
}

func (s *service) cleanupRecoveryTarget(root string, item pendingFileOperation, targetPath string) {
	// Целевой каталог мог быть создан перемещением; удаляем только пустой
	// каталог внутри медиатеки и только для rename.
	if item.kind != "rename" {
		return
	}
	_ = s.cleanParent(root, root, targetPath)
}

func (s *service) finishRecoveryCleanup(root string, item pendingFileOperation) error {
	if item.kind == "delete" {
		return s.cleanupRecoveryDelete(root, item.source)
	}
	name, ok := recoveryRelativePath(item.source)
	if !ok {
		return nil
	}
	source := filepath.Join(root, name)
	if item.kind == "restore" {
		boundary := filepath.Join(root, ".reelshelf-trash")
		if inside(boundary, source) {
			return s.cleanParent(root, boundary, source)
		}
	}
	return s.cleanParent(root, root, source)
}

func (s *service) markRecoveryDeferred(item pendingFileOperation, message string) error {
	_, err := s.db.Exec(`UPDATE operation_history SET status = 'partial', completed_at = NULL,
		error_message = ? WHERE id = ?`, message, item.id)
	return err
}

func (s *service) markRecoveryTerminal(item pendingFileOperation, status, phase, message string) error {
	var cause any
	if strings.TrimSpace(message) != "" {
		cause = message
	}
	_, err := s.db.Exec(`UPDATE operation_history SET status = ?, phase = ?, completed_at = ?,
		error_message = ? WHERE id = ?`, status, phase, time.Now().UnixMilli(), cause, item.id)
	return err
}
