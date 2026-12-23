package fileguard

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
)

// PendingOperation объединяет незавершённые записи журнала файловых
// операций, импорта и сканирования. Он не изменяет данные, а только даёт
// вызывающему коду единый способ проверить, что файл ещё зарезервирован.
type PendingOperation struct {
	ID               int64
	Source           string
	Type             string
	Status           string
	Phase            string
	SourceRoot       RootKind
	SourcePath       string
	TargetRoot       RootKind
	TargetPath       string
	FileIdentity     string
	MediaFileID      int64
	DownloadedFileID int64
}

func normalizeOperationPath(value string) string {
	if value == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(filepath.FromSlash(value)))
}

/*
 * ListPendingOperations собирает все незавершённые действия, которые могут
 * удерживать файл или препятствовать безопасной операции:
 *  - active/partial записи operation_history с сохранённым намерением;
 *  - незавершённые импорты файлов (queued/running/partial/recovery_required);
 *  - выполняющиеся сканирования загрузок и медиатеки.
 * Завершённые, ошибочные и отменённые записи намеренно не считаются
 * незавершёнными: они не должны бесконечно блокировать файловые операции.
 */
func ListPendingOperations(ctx context.Context, db *sql.DB) ([]PendingOperation, error) {
	var result []PendingOperation

	rows, err := db.QueryContext(ctx, `SELECT id, type, status, coalesce(phase, ''),
		coalesce(source_path, ''), coalesce(target_path, ''), coalesce(file_identity, ''),
		coalesce(media_file_id, 0), coalesce(downloaded_file_id, 0)
		FROM operation_history
		WHERE status = 'running'
			OR (status = 'partial' AND phase IN ('prepared', 'db_applied', 'ambiguous'))
		ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var item PendingOperation
		item.Source = "operation_history"
		if err := rows.Scan(&item.ID, &item.Type, &item.Status, &item.Phase,
			&item.SourcePath, &item.TargetPath, &item.FileIdentity, &item.MediaFileID,
			&item.DownloadedFileID); err != nil {
			rows.Close()
			return nil, err
		}
		item.SourcePath = normalizeOperationPath(item.SourcePath)
		item.TargetPath = normalizeOperationPath(item.TargetPath)
		item.SourceRoot, item.TargetRoot = operationHistoryRoots(item.Type)
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.QueryContext(ctx, `SELECT id, state, coalesce(phase, ''),
		source_relative_path, target_relative_path, coalesce(source_file_identity, ''),
		coalesce(source_file_id, 0), coalesce(target_media_file_id, 0)
		FROM file_imports
		WHERE state IN ('queued', 'running', 'partial', 'recovery_required')
		ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var item PendingOperation
		item.Source = "file_imports"
		item.Type = "import"
		item.SourceRoot = RootDownloads
		item.TargetRoot = RootMedia
		if err := rows.Scan(&item.ID, &item.Status, &item.Phase,
			&item.SourcePath, &item.TargetPath, &item.FileIdentity,
			&item.DownloadedFileID, &item.MediaFileID); err != nil {
			rows.Close()
			return nil, err
		}
		item.SourcePath = normalizeOperationPath(item.SourcePath)
		item.TargetPath = normalizeOperationPath(item.TargetPath)
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	for _, scan := range []struct {
		table string
		kind  string
	}{
		{table: "download_scans", kind: "download_scan"},
		{table: "library_scans", kind: "scan"},
	} {
		rows, err := db.QueryContext(ctx, "SELECT id, status FROM "+scan.table+
			" WHERE status = 'running' ORDER BY id")
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var item PendingOperation
			item.Source = scan.table
			item.Type = scan.kind
			if err := rows.Scan(&item.ID, &item.Status); err != nil {
				rows.Close()
				return nil, err
			}
			result = append(result, item)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return result, nil
}

func HasPendingOperations(ctx context.Context, db *sql.DB) (bool, error) {
	operations, err := ListPendingOperations(ctx, db)
	if err != nil {
		return false, err
	}
	return len(operations) != 0, nil
}

/*
 * operationHistoryRoots определяет корень относительных путей записи
 * operation_history. Библиотечные операции работают внутри медиатеки, а
 * import может иметь исходник в загрузках и цель в медиатеке. Неизвестный тип
 * не сопоставляется по относительному пути, чтобы не блокировать чужой корень.
 */
func operationHistoryRoots(kind string) (RootKind, RootKind) {
	switch kind {
	case "torrent_remove",
		"downloaded_rename", "downloaded_trash", "downloaded_restore", "downloaded_delete":
		return RootDownloads, RootDownloads
	case "rename", "trash", "restore", "delete":
		return RootMedia, RootMedia
	case "import", "downloaded_import":
		return RootDownloads, RootMedia
	default:
		return "", ""
	}
}

func operationPathMatchesTarget(operationPath string, operationRoot, targetRoot RootKind,
	relativePath, absolutePath string) bool {
	if operationPath == "" {
		return false
	}
	cleaned := filepath.Clean(filepath.FromSlash(operationPath))
	if filepath.IsAbs(cleaned) {
		return cleaned == filepath.Clean(absolutePath)
	}
	if operationRoot == "" || operationRoot != targetRoot {
		return false
	}
	candidate := strings.TrimPrefix(normalizeOperationPath(operationPath), "./")
	return candidate == relativePath
}

func operationMatchesTarget(operation PendingOperation, target Target, relativePath, absolutePath,
	identity string, downloadedFileID int64) bool {
	if operation.MediaFileID != 0 && target.MediaFileID != 0 &&
		operation.MediaFileID == target.MediaFileID {
		return true
	}
	if operation.DownloadedFileID != 0 && downloadedFileID != 0 &&
		operation.DownloadedFileID == downloadedFileID {
		return true
	}
	if operation.FileIdentity != "" && identity != "" && operation.FileIdentity == identity {
		return true
	}
	return operationPathMatchesTarget(operation.SourcePath, operation.SourceRoot,
		target.Root, relativePath, absolutePath) ||
		operationPathMatchesTarget(operation.TargetPath, operation.TargetRoot,
			target.Root, relativePath, absolutePath)
}
