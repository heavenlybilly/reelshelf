package downloadedfiles

import (
	"database/sql"
	"strings"

	"reelshelf/server/internal/fileguard"
	"reelshelf/server/internal/mediascan"
)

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

func upsertScannedFiles(tx *sql.Tx, input applyInput, files []ScannedFile,
	existing map[string]*existingFile, tasks map[string]*activeTask, now int64) (map[int64]bool, map[string]int64, int, int, error) {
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
	added, changed := 0, 0
	for _, file := range files {
		previous := existing[file.RelativePath]
		if previous == nil && file.FileIdentity != "" && newIdentityCount[file.FileIdentity] == 1 {
			candidates := identityCandidates[file.FileIdentity]
			if len(candidates) == 1 && !reusedIDs[candidates[0].id] {
				previous = candidates[0]
			}
		}
		if previous != nil {
			changedFile, err := updateScannedFile(tx, input, file, previous, tasks, now)
			if err != nil {
				return nil, nil, 0, 0, err
			}
			matchedIDs[previous.id] = true
			reusedIDs[previous.id] = true
			idByPath[file.RelativePath] = previous.id
			if changedFile {
				changed++
			}
			continue
		}
		id, err := insertScannedFile(tx, input, file, tasks, now)
		if err != nil {
			return nil, nil, 0, 0, err
		}
		matchedIDs[id] = true
		idByPath[file.RelativePath] = id
		added++
	}
	return matchedIDs, idByPath, added, changed, nil
}

func updateScannedFile(tx *sql.Tx, input applyInput, file ScannedFile, previous *existingFile,
	tasks map[string]*activeTask, now int64) (bool, error) {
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
		return false, err
	}
	return replacement || pathChanged || availabilityChanged, nil
}

func insertScannedFile(tx *sql.Tx, input applyInput, file ScannedFile,
	tasks map[string]*activeTask, now int64) (int64, error) {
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
		return 0, err
	}
	return result.LastInsertId()
}

/*
 * markMissingFiles помечает записи, не найденные при полном обходе. При
 * частичном обходе (есть failures) отсутствие файла не доказано, поэтому
 * предыдущие записи сохраняют последнее подтверждённое состояние.
 */
func markMissingFiles(tx *sql.Tx, existing map[string]*existingFile, matchedIDs map[int64]bool,
	failures []mediascan.Failure, now int64) (int, error) {
	if len(failures) != 0 {
		return 0, nil
	}
	missing := 0
	for _, previous := range existing {
		if matchedIDs[previous.id] {
			continue
		}
		if previous.availability != "missing" {
			missing++
		}
		if _, err := tx.Exec(`UPDATE downloaded_files SET availability_state = 'missing', updated_at = ?
			WHERE id = ? AND trashed_at IS NULL`, now, previous.id); err != nil {
			return 0, err
		}
	}
	return missing, nil
}
