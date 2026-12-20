package downloadedfiles

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"time"

	"reelshelf/server/internal/mediascan"
)

const downloadScanErrorLimit = 100

type applyInput struct {
	ScanID             int64
	RootIdentity       string
	Files              []ScannedFile
	Failures           []mediascan.Failure
	SnapshotReconciled bool
}

/*
 * Apply применяет результаты одного сканирования в единой транзакции SQLite.
 * Внутри транзакции последовательно обновляются записи файлов, помечаются
 * отсутствующие пути (только при полном обходе), сверяются ссылки на торренты
 * и фиксируется завершение сканирования. Любая ошибка откатывает весь набор,
 * поэтому прежний индекс и история не остаются частично обновлёнными.
 */
func Apply(db *sql.DB, input applyInput) error {
	if input.ScanID <= 0 || input.Files == nil || input.Failures == nil {
		return errors.New("incomplete download scan result")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := applyScan(tx, input); err != nil {
		return err
	}
	return tx.Commit()
}

func applyScan(tx *sql.Tx, input applyInput) error {
	now := time.Now().UTC().UnixMilli()
	existing, err := loadExistingFiles(tx)
	if err != nil {
		return err
	}
	tasks, err := loadActiveTasks(tx)
	if err != nil {
		return err
	}
	files := append([]ScannedFile(nil), input.Files...)
	sort.Slice(files, func(i, j int) bool { return files[i].RelativePath < files[j].RelativePath })

	matchedIDs, idByPath, added, changed, err := upsertScannedFiles(tx, input, files, existing, tasks, now)
	if err != nil {
		return err
	}
	missing, err := markMissingFiles(tx, existing, matchedIDs, input.Failures, now)
	if err != nil {
		return err
	}
	if err := reconcileLinks(tx, input, idByPath, tasks, now); err != nil {
		return err
	}
	return completeDownloadScan(tx, input, now, added, changed, missing)
}

func completeDownloadScan(tx *sql.Tx, input applyInput, now int64, added, changed, missing int) error {
	status := "completed"
	if len(input.Failures) != 0 {
		status = "completed_with_errors"
	}
	limit := min(len(input.Failures), downloadScanErrorLimit)
	for _, failure := range input.Failures[:limit] {
		if _, err := tx.Exec(`INSERT INTO download_scan_errors (scan_id, relative_path, code, message)
			VALUES (?, ?, ?, ?)`, input.ScanID, failure.RelativePath, failure.Code, failure.Message); err != nil {
			return err
		}
	}
	result, err := tx.Exec(`UPDATE download_scans SET status = ?, completed_at = ?,
		discovered_files = ?, added_files = ?, changed_files = ?, missing_files = ?,
		error_count = ?, error_message = NULL,
		root_identity = coalesce(nullif(?, ''), root_identity)
		WHERE id = ? AND status = 'running'`,
		status, now, len(input.Files), added, changed, missing,
		len(input.Failures), input.RootIdentity, input.ScanID)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("download scan %d is not running", input.ScanID)
	}
	return nil
}
