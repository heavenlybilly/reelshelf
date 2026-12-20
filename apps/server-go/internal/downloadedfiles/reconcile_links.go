package downloadedfiles

import (
	"database/sql"
	"fmt"
	"sort"

	"reelshelf/server/internal/fileguard"
)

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

func desiredLinksByKey(input applyInput, idByPath map[string]int64) map[string]desiredLink {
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
	return desiredByKey
}

func sortedKeys(values map[string]desiredLink) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func saveDesiredLink(tx *sql.Tx, desired desiredLink, observation LinkObservation,
	tasks map[string]*activeTask, matchingRow *linkRow, now int64) error {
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
	if matchingRow != nil {
		_, err := tx.Exec(`UPDATE torrent_file_links SET
			task_id = ?, task_file_id = ?, downloaded_file_id = ?, info_hash = ?,
			task_name = ?, file_index = ?, root_kind = 'downloads', relative_path = ?,
			file_identity = ?, link_kind = ?, confidence = ?, observed_at = ?
			WHERE id = ?`,
			nullableInt64(taskID), nullableInt64(taskFileID), nullableInt64(desired.fileID),
			observation.InfoHash, nullableString(taskName), observation.FileIndex,
			desired.relativePath, nullableString(desired.fileIdentity), observation.LinkKind,
			observation.Confidence, now, matchingRow.id)
		return err
	}
	_, err := tx.Exec(`INSERT INTO torrent_file_links
		(task_id, task_file_id, downloaded_file_id, info_hash, task_name, file_index,
		root_kind, relative_path, file_identity, link_kind, confidence, observed_at)
		VALUES (?, ?, ?, ?, ?, ?, 'downloads', ?, ?, ?, ?, ?)`,
		nullableInt64(taskID), nullableInt64(taskFileID), nullableInt64(desired.fileID),
		observation.InfoHash, nullableString(taskName), observation.FileIndex,
		desired.relativePath, nullableString(desired.fileIdentity), observation.LinkKind,
		observation.Confidence, now)
	return err
}

/*
 * reconcileLinks приводит таблицу torrent_file_links к свежему снимку
 * Transmission. Уже существующие строки переиспользуются по ключу связи,
 * новые добавляются, а ссылки предыдущих снимков без задачи, которые свежий
 * снимок больше не подтверждает, удаляются после успешной сверки.
 * Исторические строки с задачей и неоднозначные ссылки сохраняются.
 */
func reconcileLinks(tx *sql.Tx, input applyInput, idByPath map[string]int64,
	tasks map[string]*activeTask, now int64) error {
	rows, err := loadLinkRows(tx)
	if err != nil {
		return err
	}
	if !input.SnapshotReconciled {
		return nil
	}
	desiredByKey := desiredLinksByKey(input, idByPath)
	keys := sortedKeys(desiredByKey)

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
		var matchingRow *linkRow
		for _, index := range availableRows[key] {
			if !used[index] {
				used[index] = true
				matchingRow = &rows[index]
				break
			}
		}
		if err := saveDesiredLink(tx, desired, desired.observation, tasks, matchingRow, now); err != nil {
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
