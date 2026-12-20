package downloadedfiles

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"reelshelf/server/internal/fileguard"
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

type existingFile struct {
	id           int64
	relativePath string
	sizeBytes    int64
	modifiedAt   int64
	fileIdentity string
	availability string
	completeness string
	comment      sql.NullString
	version      int
	rootIdentity string
}

type activeTask struct {
	id      int64
	comment string
	files   map[int]int64
}

type linkRow struct {
	id               int64
	taskID           sql.NullInt64
	taskFileID       sql.NullInt64
	downloadedFileID sql.NullInt64
	infoHash         string
	taskName         sql.NullString
	fileIndex        sql.NullInt64
	rootKind         string
	relativePath     string
	fileIdentity     string
	linkKind         string
	confidence       string
	observedAt       int64
}

type desiredLink struct {
	fileID       int64
	relativePath string
	fileIdentity string
	observation  LinkObservation
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func nullableNullString(value sql.NullString) any {
	if !value.Valid {
		return nil
	}
	return value.String
}

func nullableInt64(value int64) any {
	if value <= 0 {
		return nil
	}
	return value
}

func loadExistingFiles(tx *sql.Tx) (map[string]*existingFile, error) {
	rows, err := tx.Query(`SELECT id, relative_path, size_bytes, modified_at,
		coalesce(file_identity, ''), availability_state, completeness_state,
		download_comment, version, coalesce(root_identity, '')
		FROM downloaded_files WHERE trashed_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]*existingFile)
	for rows.Next() {
		file := &existingFile{}
		if err := rows.Scan(&file.id, &file.relativePath, &file.sizeBytes, &file.modifiedAt,
			&file.fileIdentity, &file.availability, &file.completeness, &file.comment,
			&file.version, &file.rootIdentity); err != nil {
			return nil, err
		}
		result[file.relativePath] = file
	}
	return result, rows.Err()
}

func loadActiveTasks(tx *sql.Tx) (map[string]*activeTask, error) {
	rows, err := tx.Query(`SELECT t.id, t.info_hash, t.comment, tf.id, tf.file_index
		FROM torrent_tasks t
		LEFT JOIN torrent_task_files tf ON tf.task_id = t.id
		WHERE t.removed_at IS NULL AND t.operation_state <> 'removed'
		ORDER BY t.id, tf.file_index`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tasks := make(map[string]*activeTask)
	for rows.Next() {
		var id int64
		var hash string
		var comment sql.NullString
		var taskFileID, fileIndex sql.NullInt64
		if err := rows.Scan(&id, &hash, &comment, &taskFileID, &fileIndex); err != nil {
			return nil, err
		}
		task := tasks[hash]
		if task == nil {
			task = &activeTask{id: id, files: make(map[int]int64)}
			tasks[hash] = task
		}
		if strings.TrimSpace(task.comment) == "" && comment.Valid && strings.TrimSpace(comment.String) != "" {
			task.comment = comment.String
		}
		if taskFileID.Valid && fileIndex.Valid {
			task.files[int(fileIndex.Int64)] = taskFileID.Int64
		}
	}
	return tasks, rows.Err()
}

func commentForFile(file ScannedFile, tasks map[string]*activeTask) string {
	for _, link := range file.Links {
		if task := tasks[link.InfoHash]; task != nil && strings.TrimSpace(task.comment) != "" {
			return task.comment
		}
	}
	return ""
}

/*
 * computedCompleteness сохраняет ранее подтверждённую полноту только для
 * неизменившегося файла (та же идентичность) и не использует старое
 * подтверждение для заменённого файла. Живое подтверждение Transmission не
 * применяется к файлу, заменённому по тому же пути.
 */
func computedCompleteness(file ScannedFile, previous *existingFile, sameIdentity, replacement bool) string {
	if file.Incomplete {
		return string(fileguard.CompletenessKnownPartial)
	}
	switch file.TorrentCompleteness {
	case string(fileguard.CompletenessKnownPartial):
		return string(fileguard.CompletenessKnownPartial)
	case string(fileguard.CompletenessConfirmedComplete):
		if replacement {
			return string(fileguard.CompletenessUnverified)
		}
		return string(fileguard.CompletenessConfirmedComplete)
	case string(fileguard.CompletenessUnverified):
		return string(fileguard.CompletenessUnverified)
	}
	if previous != nil && sameIdentity {
		switch previous.completeness {
		case string(fileguard.CompletenessConfirmedComplete):
			return string(fileguard.CompletenessConfirmedComplete)
		case string(fileguard.CompletenessKnownPartial):
			return string(fileguard.CompletenessKnownPartial)
		}
	}
	return string(fileguard.CompletenessUnverified)
}

func loadLinkRows(tx *sql.Tx) ([]linkRow, error) {
	rows, err := tx.Query(`SELECT id, task_id, task_file_id, downloaded_file_id, info_hash,
		task_name, file_index, root_kind, relative_path, coalesce(file_identity, ''),
		link_kind, confidence, observed_at
		FROM torrent_file_links ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []linkRow{}
	for rows.Next() {
		var row linkRow
		if err := rows.Scan(&row.id, &row.taskID, &row.taskFileID, &row.downloadedFileID,
			&row.infoHash, &row.taskName, &row.fileIndex, &row.rootKind, &row.relativePath,
			&row.fileIdentity, &row.linkKind, &row.confidence, &row.observedAt); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

func linkKey(infoHash string, fileIndex int, rootKind, relativePath, linkKind, confidence string) string {
	return fmt.Sprintf("%s\x00%d\x00%s\x00%s\x00%s\x00%s",
		infoHash, fileIndex, rootKind, relativePath, linkKind, confidence)
}

func reconcileLinks(tx *sql.Tx, input applyInput, idByPath map[string]int64,
	tasks map[string]*activeTask, now int64) error {
	rows, err := loadLinkRows(tx)
	if err != nil {
		return err
	}
	if !input.SnapshotReconciled {
		return nil
	}
	desiredByKey := make(map[string]desiredLink)
	for _, file := range input.Files {
		fileID, ok := idByPath[file.RelativePath]
		if !ok {
			continue
		}
		for _, observation := range file.Links {
			key := linkKey(observation.InfoHash, observation.FileIndex, string(fileguard.RootDownloads),
				file.RelativePath, observation.LinkKind, observation.Confidence)
			desiredByKey[key] = desiredLink{
				fileID:       fileID,
				relativePath: file.RelativePath,
				fileIdentity: file.FileIdentity,
				observation:  observation,
			}
		}
	}
	keys := make([]string, 0, len(desiredByKey))
	for key := range desiredByKey {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	availableRows := make(map[string][]int)
	for index, row := range rows {
		if !row.fileIndex.Valid {
			continue
		}
		key := linkKey(row.infoHash, int(row.fileIndex.Int64), row.rootKind, row.relativePath,
			row.linkKind, row.confidence)
		availableRows[key] = append(availableRows[key], index)
	}
	used := make(map[int]bool)
	for _, key := range keys {
		desired := desiredByKey[key]
		observation := desired.observation
		var taskID, taskFileID int64
		var taskName string
		if task := tasks[observation.InfoHash]; task != nil {
			taskID = task.id
			taskFileID = task.files[observation.FileIndex]
			taskName = observation.TaskName
		}
		if taskName == "" {
			taskName = observation.TaskName
		}
		var matchingIndex = -1
		for _, index := range availableRows[key] {
			if !used[index] {
				matchingIndex = index
				break
			}
		}
		if matchingIndex >= 0 {
			used[matchingIndex] = true
			row := rows[matchingIndex]
			if _, err := tx.Exec(`UPDATE torrent_file_links SET
				task_id = ?, task_file_id = ?, downloaded_file_id = ?, info_hash = ?,
				task_name = ?, file_index = ?, root_kind = 'downloads', relative_path = ?,
				file_identity = ?, link_kind = ?, confidence = ?, observed_at = ?
				WHERE id = ?`,
				nullableInt64(taskID), nullableInt64(taskFileID), nullableInt64(desired.fileID),
				observation.InfoHash, nullableString(taskName), observation.FileIndex,
				desired.relativePath, nullableString(desired.fileIdentity), observation.LinkKind,
				observation.Confidence, now, row.id); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.Exec(`INSERT INTO torrent_file_links
			(task_id, task_file_id, downloaded_file_id, info_hash, task_name, file_index,
			root_kind, relative_path, file_identity, link_kind, confidence, observed_at)
			VALUES (?, ?, ?, ?, ?, ?, 'downloads', ?, ?, ?, ?, ?)`,
			nullableInt64(taskID), nullableInt64(taskFileID), nullableInt64(desired.fileID),
			observation.InfoHash, nullableString(taskName), observation.FileIndex,
			desired.relativePath, nullableString(desired.fileIdentity), observation.LinkKind,
			observation.Confidence, now); err != nil {
			return err
		}
	}

	// Ссылки, созданные предыдущими снимками Transmission без записи задачи,
	// удаляются после успешной сверки, если свежий снимок их больше не
	// подтверждает. Исторические/неоднозначные ссылки и ссылки задач сохраняются.
	for index, row := range rows {
		if used[index] || row.taskID.Valid || !row.taskName.Valid {
			continue
		}
		if row.rootKind != string(fileguard.RootDownloads) || row.confidence == "ambiguous" {
			continue
		}
		if row.linkKind != "path" && row.linkKind != "hardlink" {
			continue
		}
		if _, err := tx.Exec(`DELETE FROM torrent_file_links WHERE id = ?`, row.id); err != nil {
			return err
		}
	}
	return nil
}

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

	pathSet := make(map[string]bool, len(files))
	newIdentityCount := make(map[string]int)
	for _, file := range files {
		pathSet[file.RelativePath] = true
		if _, found := existing[file.RelativePath]; !found && file.FileIdentity != "" {
			newIdentityCount[file.FileIdentity]++
		}
	}
	identityCandidates := make(map[string][]*existingFile)
	for _, previous := range existing {
		if pathSet[previous.relativePath] || previous.fileIdentity == "" {
			continue
		}
		identityCandidates[previous.fileIdentity] = append(identityCandidates[previous.fileIdentity], previous)
	}

	matchedIDs := make(map[int64]bool)
	reusedIDs := make(map[int64]bool)
	idByPath := make(map[string]int64)
	added, changed, missing := 0, 0, 0

	for _, file := range files {
		previous := existing[file.RelativePath]
		if previous == nil && file.FileIdentity != "" && newIdentityCount[file.FileIdentity] == 1 {
			candidates := identityCandidates[file.FileIdentity]
			if len(candidates) == 1 && !reusedIDs[candidates[0].id] {
				previous = candidates[0]
			}
		}
		if previous != nil {
			sameIdentity := previous.fileIdentity != "" && previous.fileIdentity == file.FileIdentity
			pathChanged := previous.relativePath != file.RelativePath
			replacement := !sameIdentity || previous.sizeBytes != file.SizeBytes || previous.modifiedAt != file.ModifiedAt
			completeness := computedCompleteness(file, previous, sameIdentity, replacement)
			version := previous.version
			if replacement || pathChanged {
				version++
			}
			availabilityChanged := previous.availability != "present"
			comment := previous.comment
			if !comment.Valid || strings.TrimSpace(comment.String) == "" {
				if value := commentForFile(file, tasks); value != "" {
					comment = sql.NullString{String: value, Valid: true}
				}
			}
			rootIdentity := input.RootIdentity
			if rootIdentity == "" {
				rootIdentity = previous.rootIdentity
			}
			if _, err := tx.Exec(`UPDATE downloaded_files SET
				relative_path = ?, file_type = ?, size_bytes = ?, modified_at = ?,
				file_identity = ?, last_seen_at = ?, availability_state = 'present',
				completeness_state = ?, download_comment = ?, root_identity = ?,
				version = ?, updated_at = ?
				WHERE id = ? AND trashed_at IS NULL`,
				file.RelativePath, file.FileType, file.SizeBytes, file.ModifiedAt,
				nullableString(file.FileIdentity), now, completeness, nullableNullString(comment),
				nullableString(rootIdentity), version, now, previous.id); err != nil {
				return err
			}
			matchedIDs[previous.id] = true
			reusedIDs[previous.id] = true
			idByPath[file.RelativePath] = previous.id
			if replacement || pathChanged || availabilityChanged {
				changed++
			}
			continue
		}

		completeness := computedCompleteness(file, nil, false, false)
		comment := commentForFile(file, tasks)
		result, err := tx.Exec(`INSERT INTO downloaded_files
			(root_kind, relative_path, file_type, size_bytes, modified_at, file_identity,
			first_seen_at, last_seen_at, availability_state, completeness_state,
			download_comment, root_identity, version, updated_at)
			VALUES ('downloads', ?, ?, ?, ?, ?, ?, ?, 'present', ?, ?, ?, 1, ?)`,
			file.RelativePath, file.FileType, file.SizeBytes, file.ModifiedAt,
			nullableString(file.FileIdentity), now, now, completeness,
			nullableString(comment), nullableString(input.RootIdentity), now)
		if err != nil {
			return err
		}
		id, err := result.LastInsertId()
		if err != nil {
			return err
		}
		matchedIDs[id] = true
		idByPath[file.RelativePath] = id
		added++
	}

	// Частичный обход не доказывает отсутствие файлов: записи в областях с
	// ошибками и за их пределами сохраняют последнее подтверждённое состояние.
	if len(input.Failures) == 0 {
		for _, previous := range existing {
			if matchedIDs[previous.id] {
				continue
			}
			if previous.availability != "missing" {
				missing++
			}
			if _, err := tx.Exec(`UPDATE downloaded_files SET availability_state = 'missing', updated_at = ?
				WHERE id = ? AND trashed_at IS NULL`, now, previous.id); err != nil {
				return err
			}
		}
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
