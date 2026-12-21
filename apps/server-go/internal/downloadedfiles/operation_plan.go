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

	"reelshelf/server/internal/fileguard"
	"reelshelf/server/internal/storage"
)

func downloadsStoragePublicError(err error) error {
	switch {
	case errors.Is(err, storage.ErrPathOutsideMount):
		return apiError("DOWNLOADS_PATH_OUTSIDE_MOUNT",
			"Каталог загрузок находится вне обязательной точки монтирования.", 409)
	case errors.Is(err, storage.ErrMountIdentityMismatch):
		return apiError("DOWNLOADS_STORAGE_MISMATCH",
			"Подключено другое хранилище вместо ожидаемого тома загрузок.", 503)
	default:
		return apiError("DOWNLOADS_STORAGE_UNAVAILABLE",
			"Каталог загрузок недоступен. Проверьте точку монтирования.", 503)
	}
}

func mapDownloadedFileError(err error) error {
	if err == nil {
		return nil
	}
	var known *Error
	if errors.As(err, &known) {
		return err
	}
	if fileguard.IsStorageError(err) {
		return downloadsStoragePublicError(err)
	}
	switch {
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return apiError("DOWNLOADED_NO_SPACE",
			"На диске загрузок недостаточно свободного места.", 507)
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
		return apiError("DOWNLOADED_ACCESS_DENIED",
			"Недостаточно прав для изменения файлов в каталоге загрузок.", 403)
	default:
		return apiError("DOWNLOADED_OPERATION_FAILED",
			"Не удалось выполнить файловую операцию.", 500)
	}
}

/*
 * rootIdentityFor возвращает подтверждённую идентичность корня загрузок.
 * При настроенной обязательной точке монтирования её идентичность
 * дополнительно связывается с dev:ino самого каталога, который не меняется
 * при переименовании файлов внутри корня, в отличие от размера и mtime.
 */
func (s *Service) rootIdentityFor(canonicalRoot string) (string, error) {
	info, err := os.Stat(canonicalRoot)
	if err != nil {
		return "", err
	}
	raw, err := fileguard.FileIdentity(info)
	if err != nil {
		return "", err
	}
	object := devInoFromIdentity(raw)
	if object == "" {
		return "", fmt.Errorf("root identity unavailable")
	}
	if mount := fileguard.StorageIdentity(s.storage, fileguard.RootDownloads); mount != "" {
		return mount + "|" + object, nil
	}
	return object, nil
}

func (s *Service) operationContext(ctx context.Context) (downloadsOperationContext, error) {
	roots, err := fileguard.LoadRoots(ctx, s.DB)
	if err != nil {
		return downloadsOperationContext{}, err
	}
	rootValue := strings.TrimSpace(roots.Downloads)
	if rootValue == "" || !filepath.IsAbs(rootValue) {
		return downloadsOperationContext{}, apiError("DOWNLOADS_NOT_CONFIGURED",
			"Каталог загрузок не настроен. Укажите абсолютный путь в настройках.", 409)
	}
	if err := fileguard.CheckStorageTree(s.storage, fileguard.RootDownloads, rootValue); err != nil {
		return downloadsOperationContext{}, downloadsStoragePublicError(err)
	}
	canonical, err := filepath.EvalSymlinks(rootValue)
	if err != nil {
		return downloadsOperationContext{}, downloadsStoragePublicError(err)
	}
	info, err := os.Stat(canonical)
	if err != nil || !info.IsDir() {
		return downloadsOperationContext{}, apiError("DOWNLOADS_STORAGE_UNAVAILABLE",
			"Каталог загрузок недоступен. Проверьте точку монтирования.", 503)
	}
	identity, err := s.rootIdentityFor(canonical)
	if err != nil {
		return downloadsOperationContext{}, apiError("DOWNLOADS_STORAGE_UNAVAILABLE",
			"Каталог загрузок недоступен. Проверьте точку монтирования.", 503)
	}
	indexIdentity := fileguard.StorageIdentity(s.storage, fileguard.RootDownloads)
	if indexIdentity == "" {
		indexIdentity = identity
	}
	return downloadsOperationContext{canonicalRoot: canonical, rootIdentity: identity, indexRootIdentity: indexIdentity, roots: roots}, nil
}

func validateDownloadedFileName(name string) error {
	if name == "" || len(name) > 255 || name == "." || name == ".." ||
		strings.ContainsAny(name, "/\\") || strings.IndexByte(name, 0) >= 0 ||
		strings.IndexFunc(name, func(r rune) bool { return r < 32 || r == 127 }) >= 0 ||
		strings.HasPrefix(strings.ToLower(name), serviceDirectoryPrefix) {
		return apiError("DOWNLOADED_NAME_INVALID",
			"Укажите допустимое имя файла без пути и служебных имён.", 400)
	}
	if _, err := fileguard.ValidateRelativePath(name); err != nil {
		return apiError("DOWNLOADED_NAME_INVALID",
			"Укажите допустимое имя файла без пути и служебных имён.", 400)
	}
	return nil
}

func validateDownloadedUserPath(relative string) (string, error) {
	clean, err := fileguard.ValidateRelativePath(relative)
	if err != nil {
		return "", apiError("DOWNLOADED_FILE_CHANGED",
			"Запись индекса содержит недопустимый путь.", 409)
	}
	for _, segment := range strings.Split(clean, "/") {
		if strings.HasPrefix(strings.ToLower(segment), serviceDirectoryPrefix) {
			return "", apiError("DOWNLOADED_FILE_CHANGED",
				"Запись индекса указывает на служебный путь.", 409)
		}
	}
	return clean, nil
}

func insideTrashDirectory(relative string) bool {
	return strings.HasPrefix(relative, downloadsTrashDirectory+"/")
}

func renameTargetRelative(source, name string) (string, error) {
	if err := validateDownloadedFileName(name); err != nil {
		return "", err
	}
	parent := path.Dir(source)
	target := name
	if parent != "" && parent != "." {
		target = parent + "/" + name
	}
	if _, err := fileguard.ValidateRelativePath(target); err != nil {
		return "", apiError("DOWNLOADED_NAME_INVALID",
			"Укажите допустимое имя файла без пути и служебных имён.", 400)
	}
	if target == source {
		return "", apiError("DOWNLOADED_NAME_INVALID",
			"Новое имя совпадает с текущим именем файла.", 400)
	}
	return target, nil
}

func trashTargetRelative(row operationFileRow) (string, error) {
	base := path.Base(row.relativePath)
	if base == "" || base == "." || base == "/" {
		return "", apiError("DOWNLOADED_FILE_CHANGED", "Запись индекса содержит недопустимый путь.", 409)
	}
	target := fmt.Sprintf("%s/%d-v%d/%s", downloadsTrashDirectory, row.id, row.version, base)
	if _, err := fileguard.ValidateRelativePath(target); err != nil {
		return "", apiError("DOWNLOADED_FILE_CHANGED", "Запись индекса содержит недопустимый путь.", 409)
	}
	return target, nil
}

func (s *Service) loadOperationFile(ctx context.Context, id int64) (operationFileRow, error) {
	var row operationFileRow
	err := s.DB.QueryRowContext(ctx, `SELECT id, relative_path, file_type, size_bytes, modified_at,
		coalesce(file_identity, ''), availability_state, completeness_state, download_comment,
		version, coalesce(root_identity, ''), original_relative_path, trash_relative_path, trashed_at
		FROM downloaded_files WHERE id = ?`, id).Scan(
		&row.id, &row.relativePath, &row.fileType, &row.sizeBytes, &row.modifiedAt,
		&row.fileIdentity, &row.availability, &row.completeness, &row.comment,
		&row.version, &row.rootIdentity, &row.originalRelativePath, &row.trashRelativePath,
		&row.trashedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return row, apiError("DOWNLOADED_FILE_NOT_FOUND", "Скачанный файл не найден.", 404)
	}
	return row, err
}

func (s *Service) validateTrashDirectory(root string) error {
	absolute, err := fileguard.ResolvePath(root, downloadsTrashDirectory)
	if err != nil {
		if errors.Is(err, fileguard.ErrRootNotConfigured) {
			return downloadsStoragePublicError(err)
		}
		if errors.Is(err, fileguard.ErrPathOutsideRoot) || errors.Is(err, fileguard.ErrInvalidRelativePath) {
			return apiError("DOWNLOADED_PATH_INVALID",
				"Служебный каталог корзины имеет недопустимый путь.", 409)
		}
		return mapDownloadedFileError(err)
	}
	info, err := os.Lstat(absolute)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return mapDownloadedFileError(err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return apiError("DOWNLOADED_PATH_INVALID",
			"Служебный каталог корзины имеет недопустимый тип.", 409)
	}
	return nil
}

func (s *Service) checkTargetAbsent(root, relative string) (string, error) {
	clean, err := fileguard.ValidateRelativePath(relative)
	if err != nil {
		return "", apiError("DOWNLOADED_PATH_INVALID",
			"Укажите допустимый относительный путь внутри каталога загрузок.", 400)
	}
	absolute, err := fileguard.ResolvePath(root, clean)
	if err != nil {
		if errors.Is(err, fileguard.ErrInvalidRelativePath) || errors.Is(err, fileguard.ErrPathOutsideRoot) {
			return "", apiError("DOWNLOADED_PATH_INVALID",
				"Целевой путь выходит за пределы каталога загрузок или проходит через символическую ссылку.", 409)
		}
		return "", mapDownloadedFileError(err)
	}
	info, err := os.Lstat(absolute)
	if err == nil {
		_ = info
		return "", apiError("DOWNLOADED_FILE_CONFLICT",
			"Файл или каталог с целевым путём уже существует.", 409)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", mapDownloadedFileError(err)
	}
	return absolute, nil
}

func (s *Service) checkTargetIndexFree(ctx context.Context, target string, fileID int64) error {
	var existing int64
	err := s.DB.QueryRowContext(ctx, `SELECT id FROM downloaded_files
		WHERE root_kind = 'downloads' AND relative_path = ? AND trashed_at IS NULL AND id <> ?`,
		target, fileID).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return apiError("DOWNLOADED_FILE_CONFLICT",
		"Целевой путь уже занят другой записью индекса скачанных файлов.", 409)
}

func (s *Service) inspectOperationSource(root, relative string, row operationFileRow) (string, os.FileInfo, string, error) {
	clean, err := fileguard.ValidateRelativePath(relative)
	if err != nil {
		return "", nil, "", apiError("DOWNLOADED_FILE_CHANGED",
			"Запись индекса содержит недопустимый путь.", 409)
	}
	absolute, err := fileguard.ResolvePath(root, clean)
	if err != nil {
		if errors.Is(err, fileguard.ErrInvalidRelativePath) || errors.Is(err, fileguard.ErrPathOutsideRoot) {
			return "", nil, "", apiError("DOWNLOADED_FILE_CHANGED",
				"Путь файла выходит за пределы каталога загрузок или проходит через символическую ссылку.", 409)
		}
		return "", nil, "", mapDownloadedFileError(err)
	}
	info, err := os.Lstat(absolute)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil, "", apiError("DOWNLOADED_FILE_MISSING", "Файл отсутствует на диске.", 409)
	}
	if err != nil {
		return "", nil, "", mapDownloadedFileError(err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", nil, "", apiError("DOWNLOADED_FILE_CHANGED",
			"Путь не является обычным файлом.", 409)
	}
	if err := fileguard.CheckStorage(s.storage, fileguard.RootDownloads, absolute); err != nil {
		return "", nil, "", downloadsStoragePublicError(err)
	}
	identity, err := fileguard.FileIdentity(info)
	if err != nil {
		return "", nil, "", apiError("DOWNLOADED_FILE_CHANGED",
			"Не удалось подтвердить идентичность файла.", 409)
	}
	if row.fileIdentity == "" || identity != row.fileIdentity || info.Size() != row.sizeBytes {
		return "", nil, "", apiError("DOWNLOADED_FILE_CHANGED",
			"Файл изменился после сканирования. Выполните сканирование и повторите операцию.", 409)
	}
	if !fileguard.SinglePhysicalLink(info) {
		return "", nil, "", apiError("DOWNLOADED_FILE_IN_USE",
			"Файл имеет дополнительные жёсткие ссылки; операция заблокирована.", 409)
	}
	return absolute, info, identity, nil
}

func (s *Service) checkOperationUsage(reader *fileguard.UsageReader, row operationFileRow, relative, identity string, allowMissing bool, ownID int64) error {
	target := fileguard.Target{Root: fileguard.RootDownloads, RelativePath: relative, FileIdentity: identity}
	if !allowMissing {
		target.DownloadedFileID = row.id
	}
	usage, err := reader.InspectOperationPath(target, allowMissing, ownID)
	if err != nil {
		if fileguard.IsStorageError(err) {
			return downloadsStoragePublicError(err)
		}
		if errors.Is(err, fileguard.ErrRootNotConfigured) {
			return apiError("DOWNLOADS_NOT_CONFIGURED", "Каталог загрузок не настроен.", 409)
		}
		if isNonFatalUsageError(err) {
			return apiError("DOWNLOADED_FILE_CHANGED", "Не удалось проверить текущий файл перед операцией.", 409)
		}
		return err
	}
	if s.source == nil && usage.State == fileguard.UsageFree {
		return operationUsageError(fileguard.UsageUnknown)
	}
	return operationUsageError(usage.State)
}

func operationUsageError(state string) error {
	switch state {
	case fileguard.UsageFree:
		return nil
	case fileguard.UsageTorrentLinked:
		return apiError("DOWNLOADED_FILE_IN_USE",
			"Файл связан с торрент-задачей или защищённой ссылкой. Освободите его перед операцией.", 409)
	case fileguard.UsageOperationInProgress:
		return apiError("DOWNLOADED_OPERATION_IN_PROGRESS",
			"Файл участвует в другой незавершённой файловой операции.", 409)
	case fileguard.UsageRecoveryRequired:
		return apiError("DOWNLOADED_RECOVERY_REQUIRED",
			"Файл требует восстановления прерванной операции или ручной проверки.", 409)
	default:
		return apiError("DOWNLOADED_USAGE_UNKNOWN",
			"Не удалось подтвердить, что файл свободен от торрент-задач и незавершённых операций.", 409)
	}
}

/*
 * prepareOperation выполняет все read-only проверки для предпросмотра или
 * исполнения: состояние записи, корень и хранилище, фактический файл и его
 * идентичность, свежий снимок использования через fileguard, отсутствие
 * целевого пути и подтверждение клиента. Изменения файлов и БД здесь не
 * выполняются.
 */
func (s *Service) prepareOperation(ctx context.Context, id int64, operation, name string,
	mutating bool, confirmation *OperationConfirmation) (operationPlan, error) {
	row, err := s.loadOperationFile(ctx, id)
	if err != nil {
		return operationPlan{}, err
	}
	opCtx, err := s.operationContext(ctx)
	if err != nil {
		return operationPlan{}, err
	}
	if row.rootIdentity != "" && row.rootIdentity != opCtx.indexRootIdentity && row.rootIdentity != opCtx.rootIdentity {
		return operationPlan{}, apiError("DOWNLOADS_STORAGE_MISMATCH",
			"Подключено другое хранилище вместо ожидаемого тома загрузок.", 503)
	}
	plan := operationPlan{operation: operation, row: row, opCtx: opCtx}
	switch operation {
	case operationRename:
		if row.trashed() {
			return plan, apiError("DOWNLOADED_FILE_TRASHED", "Файл находится в корзине.", 409)
		}
		if row.availability != "present" {
			return plan, availabilityOperationError(row.availability)
		}
		if row.completeness == "known_partial" || strings.HasSuffix(strings.ToLower(row.relativePath), ".part") || strings.HasSuffix(strings.ToLower(name), ".part") {
			return plan, apiError("DOWNLOADED_FILE_INCOMPLETE",
				"Неполный файл нельзя переименовывать, пока полнота не подтверждена.", 409)
		}
		target, err := renameTargetRelative(row.relativePath, name)
		if err != nil {
			return plan, err
		}
		plan.sourceRelative = row.relativePath
		plan.targetRelative = target
	case operationTrash:
		if row.trashed() {
			return plan, apiError("DOWNLOADED_FILE_TRASHED", "Файл уже находится в корзине.", 409)
		}
		if row.availability != "present" {
			return plan, availabilityOperationError(row.availability)
		}
		target, err := trashTargetRelative(row)
		if err != nil {
			return plan, err
		}
		plan.sourceRelative = row.relativePath
		plan.targetRelative = target
	case operationRestore:
		if !row.trashed() {
			return plan, apiError("DOWNLOADED_FILE_NOT_TRASHED", "Файл не находится в корзине.", 409)
		}
		if row.availability != "trashed" {
			return plan, apiError("DOWNLOADED_FILE_CHANGED",
				"Состояние записи корзины не подтверждено. Выполните сканирование.", 409)
		}
		if !row.trashRelativePath.Valid || !row.originalRelativePath.Valid {
			return plan, apiError("DOWNLOADED_FILE_CHANGED",
				"Запись корзины не содержит исходного или текущего пути.", 409)
		}
		source, err := fileguard.ValidateRelativePath(row.trashRelativePath.String)
		if err != nil || !insideTrashDirectory(source) {
			return plan, apiError("DOWNLOADED_FILE_CHANGED",
				"Путь корзины повреждён; операция заблокирована.", 409)
		}
		target, err := validateDownloadedUserPath(row.originalRelativePath.String)
		if err != nil {
			return plan, err
		}
		plan.sourceRelative = source
		plan.targetRelative = target
	case operationDelete:
		if !row.trashed() {
			return plan, apiError("DOWNLOADED_FILE_NOT_TRASHED",
				"Окончательно удалить можно только файл из корзины.", 409)
		}
		if row.availability != "trashed" {
			return plan, apiError("DOWNLOADED_FILE_CHANGED",
				"Состояние записи корзины не подтверждено. Выполните сканирование.", 409)
		}
		if !row.trashRelativePath.Valid {
			return plan, apiError("DOWNLOADED_FILE_CHANGED",
				"Запись корзины не содержит текущего пути.", 409)
		}
		source, err := fileguard.ValidateRelativePath(row.trashRelativePath.String)
		if err != nil || !insideTrashDirectory(source) {
			return plan, apiError("DOWNLOADED_FILE_CHANGED",
				"Путь корзины повреждён; удаление заблокировано.", 409)
		}
		plan.sourceRelative = source
	default:
		return plan, apiError("VALIDATION_ERROR", "Неизвестная операция со скачанным файлом.", 400)
	}
	if operation == operationRename || operation == operationTrash {
		if _, err := validateDownloadedUserPath(plan.sourceRelative); err != nil {
			return plan, err
		}
	}
	if plan.sourceRelative == "" {
		return plan, apiError("DOWNLOADED_FILE_CHANGED", "Запись индекса содержит недопустимый путь.", 409)
	}
	sourceAbsolute, sourceInfo, identity, err := s.inspectOperationSource(
		opCtx.canonicalRoot, plan.sourceRelative, row)
	if err != nil {
		return plan, err
	}
	plan.sourceAbsolute = sourceAbsolute
	plan.sourceInfo = sourceInfo
	plan.sourceIdentity = identity
	reader := fileguard.NewUsageReader(ctx, s.DB, s.source, opCtx.roots)
	if err := s.checkOperationUsage(reader, row, plan.sourceRelative, identity, false, 0); err != nil {
		return plan, err
	}
	if operation == operationTrash || operation == operationRestore || operation == operationDelete {
		if err := s.validateTrashDirectory(opCtx.canonicalRoot); err != nil {
			return plan, err
		}
	}
	if plan.targetRelative != "" {
		if operation == operationRename || operation == operationRestore {
			if _, err := validateDownloadedUserPath(plan.targetRelative); err != nil {
				return plan, err
			}
			if err := s.checkTargetIndexFree(ctx, plan.targetRelative, row.id); err != nil {
				return plan, err
			}
		}
		targetAbsolute, err := s.checkTargetAbsent(opCtx.canonicalRoot, plan.targetRelative)
		if err != nil {
			return plan, err
		}
		plan.targetAbsolute = targetAbsolute
		if err := s.checkOperationUsage(reader, row, plan.targetRelative, "", true, 0); err != nil {
			return plan, err
		}
	}
	if mutating && confirmation != nil {
		if confirmation.ExpectedVersion <= 0 || confirmation.ExpectedVersion != row.version {
			return plan, apiError("DOWNLOADED_VERSION_CONFLICT",
				"Предпросмотр устарел: версия файла изменилась. Обновите предпросмотр.", 409)
		}
		if strings.TrimSpace(confirmation.FileIdentity) == "" || confirmation.FileIdentity != identity {
			return plan, apiError("DOWNLOADED_VERSION_CONFLICT",
				"Предпросмотр устарел: идентичность файла не подтверждена. Обновите предпросмотр.", 409)
		}
		if strings.TrimSpace(confirmation.RootIdentity) == "" || confirmation.RootIdentity != opCtx.rootIdentity {
			return plan, apiError("DOWNLOADED_VERSION_CONFLICT",
				"Предпросмотр устарел: идентичность корня загрузок не подтверждена. Обновите предпросмотр.", 409)
		}
	}
	targetPath := (*string)(nil)
	if plan.targetRelative != "" {
		value := plan.targetRelative
		targetPath = &value
	}
	plan.preview = OperationPreview{
		ID:              row.id,
		Operation:       operation,
		SourcePath:      plan.sourceRelative,
		TargetPath:      targetPath,
		ExpectedVersion: row.version,
		FileIdentity:    identity,
		RootIdentity:    opCtx.rootIdentity,
	}
	return plan, nil
}

func availabilityOperationError(availability string) error {
	switch availability {
	case "missing":
		return apiError("DOWNLOADED_FILE_MISSING", "Файл отсутствует на диске.", 409)
	case "storage_unavailable":
		return apiError("DOWNLOADS_STORAGE_UNAVAILABLE",
			"Файл недоступен вместе с хранилищем. Проверьте точку монтирования.", 503)
	case "trashed":
		return apiError("DOWNLOADED_FILE_TRASHED", "Файл находится в корзине.", 409)
	default:
		return apiError("DOWNLOADED_FILE_CHANGED",
			"Состояние файла изменилось. Выполните сканирование и повторите операцию.", 409)
	}
}

func previewResult(plan operationPlan) OperationPreview {
	return plan.preview
}

// PreviewRename возвращает read-only план переименования файла.
func (s *Service) PreviewRename(ctx context.Context, id int64, name string) (OperationPreview, error) {
	plan, err := s.prepareOperation(ctx, id, operationRename, name, false, nil)
	if err != nil {
		return OperationPreview{}, err
	}
	return previewResult(plan), nil
}

// PreviewTrash возвращает read-only план перемещения файла в корзину.
func (s *Service) PreviewTrash(ctx context.Context, id int64) (OperationPreview, error) {
	plan, err := s.prepareOperation(ctx, id, operationTrash, "", false, nil)
	if err != nil {
		return OperationPreview{}, err
	}
	return previewResult(plan), nil
}

// PreviewRestore возвращает read-only план восстановления файла из корзины.
func (s *Service) PreviewRestore(ctx context.Context, id int64) (OperationPreview, error) {
	plan, err := s.prepareOperation(ctx, id, operationRestore, "", false, nil)
	if err != nil {
		return OperationPreview{}, err
	}
	return previewResult(plan), nil
}

// PreviewDelete возвращает read-only план окончательного удаления из корзины.
func (s *Service) PreviewDelete(ctx context.Context, id int64) (OperationPreview, error) {
	plan, err := s.prepareOperation(ctx, id, operationDelete, "", false, nil)
	if err != nil {
		return OperationPreview{}, err
	}
	return previewResult(plan), nil
}
