package fileguard

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

/*
 * usageSnapshot — неизменяемый снимок общих входных данных для проверки
 * использования нескольких файлов в одном read-only запросе. Он содержит
 * только прочитанные копии записей и индекс путей/физических связей; свежесть
 * самих целевых файлов по-прежнему проверяется для каждого элемента списка.
 */
type usageSnapshot struct {
	activeTasks   []usageTorrentTask
	fileLinks     []usageFileLink
	taskFiles     []usageTaskFile
	jobs          []usageLegacyJob
	activeHashes  map[string]bool
	activeTorrent int
	staging       []usageStagingFile
	rpc           *rpcUsageSnapshot
}

type usageTorrentTask struct {
	id             int64
	hash           string
	dir            string
	operationState string
}

type usageFileLink struct {
	id               int64
	hash             string
	taskID           int64
	downloadedFileID int64
	rootKind         string
	path             string
	identity         string
	confidence       string
	active           bool
}

type usageTaskFile struct {
	hash      string
	fileIndex int
	paths     []string
}

type usageLegacyJob struct {
	hash        string
	status      string
	mediaFileID int64
	canonical   string
}

type usageStagingFile struct {
	reason   string
	info     os.FileInfo
	identity string
}

func loadUsageSnapshot(ctx context.Context, db *sql.DB, source TorrentSource, roots Roots) (*usageSnapshot, error) {
	snapshot := &usageSnapshot{activeHashes: make(map[string]bool)}
	if err := snapshot.loadDatabase(ctx, db); err != nil {
		return nil, err
	}
	staging, err := loadStagingFiles(roots)
	if err != nil {
		return nil, err
	}
	snapshot.staging = staging
	if source != nil {
		snapshot.rpc = loadRPCUsageSnapshot(ctx, source)
	}
	return snapshot, nil
}

func (s *usageSnapshot) loadDatabase(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `SELECT id, info_hash, download_dir, operation_state
		FROM torrent_tasks
		WHERE removed_at IS NULL AND operation_state <> 'removed'
		ORDER BY id`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var hash, downloadDir, operationState string
		if err := rows.Scan(&id, &hash, &downloadDir, &operationState); err != nil {
			rows.Close()
			return err
		}
		s.activeTorrent++
		if hash != "" {
			s.activeHashes[hash] = true
		}
		s.activeTasks = append(s.activeTasks, usageTorrentTask{
			id: id, hash: hash, dir: normalizeOperationPath(downloadDir), operationState: operationState,
		})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	rows, err = db.QueryContext(ctx, `SELECT l.id, l.info_hash, coalesce(l.task_id, 0), coalesce(l.downloaded_file_id, 0),
		coalesce(l.root_kind, ''), l.relative_path, coalesce(l.file_identity, ''), coalesce(l.confidence, ''),
		CASE WHEN t.id IS NOT NULL AND t.removed_at IS NULL AND t.operation_state <> 'removed'
			THEN 1 ELSE 0 END
		FROM torrent_file_links l
		LEFT JOIN torrent_tasks t ON t.id = l.task_id
		ORDER BY l.id`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var link usageFileLink
		var active int
		if err := rows.Scan(&link.id, &link.hash, &link.taskID, &link.downloadedFileID,
			&link.rootKind, &link.path, &link.identity, &link.confidence, &active); err != nil {
			rows.Close()
			return err
		}
		link.path = normalizeOperationPath(link.path)
		link.active = active != 0
		s.fileLinks = append(s.fileLinks, link)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	rows, err = db.QueryContext(ctx, `SELECT tf.task_id, t.info_hash, tf.file_index,
		tf.expected_relative_path, coalesce(tf.observed_relative_path, ''), t.download_dir
		FROM torrent_task_files tf
		JOIN torrent_tasks t ON t.id = tf.task_id
		WHERE t.removed_at IS NULL AND t.operation_state <> 'removed'
		ORDER BY tf.task_id, tf.file_index`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var taskID int64
		var hash, expected, observed, downloadDir string
		var fileIndex int
		if err := rows.Scan(&taskID, &hash, &fileIndex, &expected, &observed, &downloadDir); err != nil {
			rows.Close()
			return err
		}
		dir := normalizeOperationPath(downloadDir)
		paths := []string{}
		for _, filePath := range []string{expected, observed} {
			filePath = normalizeOperationPath(filePath)
			if filePath == "" {
				continue
			}
			paths = append(paths, filePath)
			if dir != "" {
				paths = append(paths, normalizeOperationPath(filepath.ToSlash(
					filepath.Join(filepath.FromSlash(dir), filepath.FromSlash(filePath)))))
			}
		}
		s.taskFiles = append(s.taskFiles, usageTaskFile{hash: hash, fileIndex: fileIndex, paths: paths})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	rows, err = db.QueryContext(ctx, `SELECT hash, original_title, release_year,
		CASE WHEN status='completed' AND add_pending<>0 THEN 'pending_add' ELSE status END, coalesce(media_file_id, 0)
		FROM legacy_download_jobs WHERE status<>'completed' OR add_pending<>0
		ORDER BY created_at, hash`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var hash, title, status string
		var year int
		var mediaFileID int64
		if err := rows.Scan(&hash, &title, &year, &status, &mediaFileID); err != nil {
			rows.Close()
			return err
		}
		s.activeTorrent++
		if hash != "" {
			s.activeHashes[hash] = true
		}
		s.jobs = append(s.jobs, usageLegacyJob{
			hash: hash, status: status, mediaFileID: mediaFileID,
			canonical: normalizeOperationPath(fmt.Sprintf("%s (%d)", title, year)),
		})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	return nil
}

func (s *usageSnapshot) collectDatabaseUsage(target Target, relative, absolute, identity string, collector *usageCollector) {
	for _, task := range s.activeTasks {
		if target.Root == RootDownloads && task.dir != "" && (pathMatchesDirectory(relative, task.dir) || pathMatchesDirectory(filepath.ToSlash(absolute), task.dir)) {
			collector.link(fmt.Sprintf("torrent_task:%d:%s", task.id, task.operationState))
		}
	}
	for _, link := range s.fileLinks {
		if link.taskID != 0 && !link.active {
			// Ссылка историческая: запись задачи удалена после подтверждения.
			continue
		}
		matches := linkMatchesTarget(link.rootKind, link.path, link.identity, link.downloadedFileID,
			target.Root, target.DownloadedFileID, relative, identity)
		if link.taskID == 0 && !link.active {
			// Неоднозначная историческая ссылка блокирует только файлы,
			// которые действительно могут быть с ней связаны: тот же путь
			// в том же корне, ту же идентичность или ту же запись файла.
			if link.confidence == "ambiguous" && matches {
				collector.markUnknown(fmt.Sprintf("ambiguous_link:%d", link.id))
			}
			continue
		}
		if matches {
			collector.link(fmt.Sprintf("torrent_link:%s", link.hash))
		}
	}
	if target.Root == RootDownloads {
		for _, taskFile := range s.taskFiles {
			for _, candidate := range taskFile.paths {
				if candidate == relative || candidate == filepath.ToSlash(absolute) {
					collector.link(fmt.Sprintf("torrent_file:%s:%d", taskFile.hash, taskFile.fileIndex))
					break
				}
			}
		}
	}
	for _, job := range s.jobs {
		if target.MediaFileID != 0 && job.mediaFileID != 0 && target.MediaFileID == job.mediaFileID {
			collector.link(fmt.Sprintf("legacy_job:%s:%s", job.hash, job.status))
		}
		if job.canonical != "" && pathMatchesDirectory(relative, job.canonical) {
			collector.link(fmt.Sprintf("legacy_job:%s:%s", job.hash, job.status))
		}
	}
}

func loadStagingFiles(roots Roots) ([]usageStagingFile, error) {
	result := []usageStagingFile{}
	for _, kind := range []RootKind{RootDownloads, RootMedia} {
		root := roots.Path(kind)
		if root == "" {
			continue
		}
		stage, err := ResolvePath(root, ".reelshelf-torrents")
		if err != nil {
			if errors.Is(err, ErrRootNotConfigured) {
				continue
			}
			return nil, err
		}
		if _, err := os.Lstat(stage); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		err = filepath.WalkDir(stage, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				if errors.Is(walkErr, os.ErrNotExist) {
					return nil
				}
				return walkErr
			}
			if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return nil
				}
				return err
			}
			identity, _ := FileIdentity(info)
			result = append(result, usageStagingFile{
				reason: "hardlink_staging:" + filepath.ToSlash(path), info: info, identity: identity,
			})
			return nil
		})
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	return result, nil
}

func (s *usageSnapshot) collectHardlinkUsage(identity string, targetInfo os.FileInfo, collector *usageCollector) {
	if identity == "" && targetInfo == nil {
		return
	}
	for _, candidate := range s.staging {
		if (identity != "" && candidate.identity == identity) ||
			(targetInfo != nil && os.SameFile(targetInfo, candidate.info)) {
			collector.link(candidate.reason)
		}
	}
}
