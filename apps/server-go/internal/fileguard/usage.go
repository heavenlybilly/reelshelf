package fileguard

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"reelshelf/server/internal/downloads"
)

const (
	UsageFree                = "free"
	UsageTorrentLinked       = "torrent_linked"
	UsageUnknown             = "unknown"
	UsageOperationInProgress = "operation_in_progress"
	UsageRecoveryRequired    = "recovery_required"
)

type UsageResult struct {
	State   string
	Reasons []string
}

func (r UsageResult) Free() bool {
	return r.State == UsageFree
}

type Target struct {
	Root             RootKind
	RelativePath     string
	MediaFileID      int64
	DownloadedFileID int64
	FileIdentity     string
}

// TorrentSource предоставляет свежий снимок всех задач Transmission.
// Метод ReadSafetyTorrents у downloads.Client не использует кеш отображения и
// возвращает задачи без фильтра по метке ReelShelf.
type TorrentSource interface {
	ReadSafetyTorrents(context.Context) ([]downloads.SafetyTorrent, error)
}

// SafetySnapshotSource расширяет TorrentSource сведениями о конфигурации
// incomplete-каталога. Если источник их не предоставляет, расположение
// незавершённых файлов считается неподтверждённым и операциями блокируется.
type SafetySnapshotSource interface {
	ReadSafetySnapshot(context.Context) (downloads.SafetySnapshot, error)
}

func readSafetySnapshot(ctx context.Context, source TorrentSource) (downloads.SafetySnapshot, error) {
	if snapshotSource, ok := source.(SafetySnapshotSource); ok {
		return snapshotSource.ReadSafetySnapshot(ctx)
	}
	torrents, err := source.ReadSafetyTorrents(ctx)
	if err != nil {
		return downloads.SafetySnapshot{}, err
	}
	return downloads.SafetySnapshot{Torrents: torrents, IncompleteDirKnown: false}, nil
}

type usageCollector struct {
	reasons       []string
	unknown       []string
	linked        bool
	activeHashes  map[string]bool
	activeTorrent int
}

func newUsageCollector() *usageCollector {
	return &usageCollector{activeHashes: make(map[string]bool)}
}

func addUnique(list *[]string, value string) {
	for _, existing := range *list {
		if existing == value {
			return
		}
	}
	*list = append(*list, value)
}

func (c *usageCollector) link(reason string) {
	c.linked = true
	addUnique(&c.reasons, reason)
}

func (c *usageCollector) markUnknown(reason string) {
	addUnique(&c.unknown, reason)
}

func (c *usageCollector) addActiveHash(hash string) {
	if hash != "" {
		c.activeHashes[hash] = true
	}
}

func (c *usageCollector) result() UsageResult {
	if c.linked {
		return UsageResult{
			State:   UsageTorrentLinked,
			Reasons: append(append([]string{}, c.reasons...), c.unknown...),
		}
	}
	if len(c.unknown) > 0 {
		return UsageResult{State: UsageUnknown, Reasons: append([]string{}, c.unknown...)}
	}
	return UsageResult{State: UsageFree, Reasons: []string{}}
}

/*
 * InspectFileUsage проверяет, можно ли считать файл свободным от торрент-задач
 * и незавершённых операций. Механизм объединяет:
 *  - актуальный снимок всех задач Transmission, включая внешние без метки;
 *  - новые таблицы torrent_tasks/torrent_task_files/torrent_file_links;
 *  - legacy download_jobs до их безопасного вывода;
 *  - жёсткие ссылки в служебном .reelshelf-torrents и маркеры владения;
 *  - записи незавершённых операций и импортов.
 * При недоступном RPC или неоднозначных данных файл не объявляется свободным:
 * возвращается unknown, который обязан блокировать изменяющие операции.
 */
func InspectFileUsage(ctx context.Context, db *sql.DB, source TorrentSource, roots Roots, target Target) (UsageResult, error) {
	if !target.Root.Valid() {
		return UsageResult{}, fmt.Errorf("%w: unknown root %q", ErrRootNotConfigured, target.Root)
	}
	relative, err := ValidateRelativePath(target.RelativePath)
	if err != nil {
		return UsageResult{}, err
	}
	rootPath := roots.Path(target.Root)
	if rootPath == "" {
		return UsageResult{}, ErrRootNotConfigured
	}
	absolutePath, err := ResolvePath(rootPath, relative)
	if err != nil {
		return UsageResult{}, err
	}
	info, statErr := os.Lstat(absolutePath)
	if statErr != nil {
		reason := "file_unavailable"
		if errors.Is(statErr, os.ErrNotExist) {
			reason = "file_missing"
		}
		return UsageResult{State: UsageUnknown, Reasons: []string{reason}}, nil
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return UsageResult{State: UsageUnknown, Reasons: []string{"file_not_regular"}}, nil
	}
	actualIdentity, identityErr := FileIdentity(info)
	if identityErr != nil {
		return UsageResult{State: UsageUnknown, Reasons: []string{"file_identity_unavailable"}}, nil
	}
	if target.FileIdentity != "" && target.FileIdentity != actualIdentity {
		return UsageResult{State: UsageUnknown, Reasons: []string{"file_identity_mismatch"}}, nil
	}
	identity := actualIdentity
	targetInfo := info
	downloadedFileID, err := resolveTargetDownloadedFileID(ctx, db, target, relative)
	if err != nil {
		return UsageResult{}, err
	}
	target.DownloadedFileID = downloadedFileID

	operations, err := ListPendingOperations(ctx, db)
	if err != nil {
		return UsageResult{}, err
	}
	pendingReasons := []string{}
	recoveryRequired := false
	for _, operation := range operations {
		if !operationMatchesTarget(operation, target, relative, absolutePath, identity, downloadedFileID) {
			continue
		}
		addUnique(&pendingReasons, fmt.Sprintf("%s:%d:%s", operation.Source, operation.ID, operation.Status))
		if operation.Status == "partial" || operation.Status == "recovery_required" || operation.Phase == "ambiguous" {
			recoveryRequired = true
		}
	}
	if len(pendingReasons) > 0 {
		state := UsageOperationInProgress
		if recoveryRequired {
			state = UsageRecoveryRequired
		}
		return UsageResult{State: state, Reasons: pendingReasons}, nil
	}

	collector := newUsageCollector()
	if err := collectDatabaseUsage(ctx, db, target, relative, identity, collector); err != nil {
		return UsageResult{}, err
	}
	if err := collectHardlinkUsage(roots, absolutePath, identity, targetInfo, collector); err != nil {
		return UsageResult{}, err
	}
	if err := collectOwnerMarkerUsage(rootPath, target, relative, collector); err != nil {
		return UsageResult{}, err
	}
	if err := collectRPCSafetyUsage(ctx, source, collector, absolutePath, targetInfo); err != nil {
		return UsageResult{}, err
	}
	if source == nil && collector.activeTorrent > 0 {
		collector.markUnknown("transmission_not_configured")
	}
	return collector.result(), nil
}

/*
 * resolveTargetDownloadedFileID находит стабильный ID скачанного файла по
 * текущему относительному пути, если вызывающий код не передал его явно.
 * Незавершённый импорт может хранить прежний путь в снимке, поэтому проверка
 * незавершённых операций должна уметь сопоставить файл и по ID.
 */
func resolveTargetDownloadedFileID(ctx context.Context, db *sql.DB, target Target, relative string) (int64, error) {
	if target.DownloadedFileID != 0 || target.Root != RootDownloads {
		return target.DownloadedFileID, nil
	}
	var id int64
	err := db.QueryRowContext(ctx, `SELECT id FROM downloaded_files
		WHERE root_kind = ? AND relative_path = ? AND trashed_at IS NULL
		ORDER BY id LIMIT 1`, string(target.Root), relative).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return id, nil
}

func collectDatabaseUsage(ctx context.Context, db *sql.DB, target Target, relative, identity string, collector *usageCollector) error {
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
		collector.activeTorrent++
		collector.addActiveHash(hash)
		dir := normalizeOperationPath(downloadDir)
		if target.Root == RootDownloads && dir != "" && pathMatchesDirectory(relative, dir) {
			collector.link(fmt.Sprintf("torrent_task:%d:%s", id, operationState))
		}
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
		var id, taskID, downloadedFileID int64
		var hash, rootKind, path, fileIdentity, confidence string
		var active int
		if err := rows.Scan(&id, &hash, &taskID, &downloadedFileID, &rootKind, &path,
			&fileIdentity, &confidence, &active); err != nil {
			rows.Close()
			return err
		}
		if taskID != 0 && active == 0 {
			// Ссылка историческая: запись задачи удалена после подтверждения.
			continue
		}
		matches := linkMatchesTarget(rootKind, path, fileIdentity, downloadedFileID, target.Root, target.DownloadedFileID, relative, identity)
		if taskID == 0 && active == 0 {
			// Неоднозначная историческая ссылка блокирует только файлы,
			// которые действительно могут быть с ней связаны: тот же путь
			// в том же корне, ту же идентичность или ту же запись файла.
			if confidence == "ambiguous" && matches {
				collector.markUnknown(fmt.Sprintf("ambiguous_link:%d", id))
			}
			continue
		}
		if matches {
			collector.link(fmt.Sprintf("torrent_link:%s", hash))
		}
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
		var fileIndex int
		var hash, expected, observed, downloadDir string
		if err := rows.Scan(&taskID, &hash, &fileIndex, &expected, &observed, &downloadDir); err != nil {
			rows.Close()
			return err
		}
		if target.Root != RootDownloads {
			continue
		}
		dir := normalizeOperationPath(downloadDir)
		for _, filePath := range []string{expected, observed} {
			filePath = normalizeOperationPath(filePath)
			if filePath == "" {
				continue
			}
			if filePath == relative || (dir != "" && normalizeOperationPath(filepath.ToSlash(filepath.Join(filepath.FromSlash(dir), filepath.FromSlash(filePath)))) == relative) {
				collector.link(fmt.Sprintf("torrent_file:%s:%d", hash, fileIndex))
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	rows, err = db.QueryContext(ctx, `SELECT hash, original_title, release_year, status,
		coalesce(media_file_id, 0)
		FROM download_jobs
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
		if status == "completed" {
			continue
		}
		collector.activeTorrent++
		collector.addActiveHash(hash)
		if target.MediaFileID != 0 && mediaFileID != 0 && target.MediaFileID == mediaFileID {
			collector.link(fmt.Sprintf("legacy_job:%s:%s", hash, status))
		}
		canonical := normalizeOperationPath(fmt.Sprintf("%s (%d)", title, year))
		if canonical != "" && pathMatchesDirectory(relative, canonical) {
			collector.link(fmt.Sprintf("legacy_job:%s:%s", hash, status))
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	return nil
}

func pathMatchesDirectory(relative, directory string) bool {
	return relative == directory || strings.HasPrefix(relative, directory+"/")
}

func linkMatchesTarget(rootKind, linkPath, linkIdentity string, linkDownloadedFileID int64,
	targetRoot RootKind, targetDownloadedFileID int64, relative, identity string) bool {
	if rootKind == string(targetRoot) && normalizeOperationPath(linkPath) == relative {
		return true
	}
	if linkIdentity != "" && identity != "" && linkIdentity == identity {
		return true
	}
	return linkDownloadedFileID != 0 && targetDownloadedFileID != 0 &&
		linkDownloadedFileID == targetDownloadedFileID
}

func resolvedPathForCompare(path string) string {
	clean := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	if parent, err := filepath.EvalSymlinks(filepath.Dir(clean)); err == nil {
		return filepath.Join(parent, filepath.Base(clean))
	}
	return clean
}

func samePhysicalPath(left, right string) bool {
	if resolvedPathForCompare(left) == resolvedPathForCompare(right) {
		return true
	}
	leftInfo, leftErr := os.Stat(left)
	rightInfo, rightErr := os.Stat(right)
	return leftErr == nil && rightErr == nil && os.SameFile(leftInfo, rightInfo)
}

func collectHardlinkUsage(roots Roots, targetPath, identity string, targetInfo os.FileInfo, collector *usageCollector) error {
	if identity == "" && targetInfo == nil {
		return nil
	}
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
			return err
		}
		if _, err := os.Lstat(stage); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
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
			candidateIdentity, _ := FileIdentity(info)
			if (identity != "" && candidateIdentity == identity) ||
				(targetInfo != nil && os.SameFile(targetInfo, info)) {
				collector.link("hardlink_staging:" + filepath.ToSlash(path))
			}
			return nil
		})
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func collectOwnerMarkerUsage(rootPath string, target Target, relative string, collector *usageCollector) error {
	if target.Root != RootDownloads {
		return nil
	}
	directory := filepath.ToSlash(filepath.Dir(filepath.FromSlash(relative)))
	for directory != "" && directory != "." && directory != "/" {
		hash, found, err := ReadOwnerMarker(rootPath, directory)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		} else if found {
			if collector.activeHashes[hash] {
				collector.link("owner_marker:" + hash)
			} else {
				collector.markUnknown("owner_marker_unconfirmed:" + hash)
			}
		}
		// Проверяем все родительские каталоги до границы корня: вложенный
		// файл может находиться в подкаталоге каталога задачи с маркером.
		parent := path.Dir(directory)
		if parent == directory {
			break
		}
		directory = parent
	}
	return nil
}

func collectRPCSafetyUsage(ctx context.Context, source TorrentSource, collector *usageCollector, targetPath string, targetInfo os.FileInfo) error {
	if source == nil {
		return nil
	}
	snapshot, err := readSafetySnapshot(ctx, source)
	if err != nil {
		collector.markUnknown("transmission_snapshot_unavailable")
		return nil
	}
	incompleteDir := ""
	if !snapshot.IncompleteDirKnown {
		collector.markUnknown("transmission_incomplete_dir_unknown")
	} else if snapshot.IncompleteDirEnabled {
		if strings.TrimSpace(snapshot.IncompleteDir) == "" || !filepath.IsAbs(snapshot.IncompleteDir) {
			collector.markUnknown("transmission_incomplete_dir_invalid")
		} else {
			incompleteDir = filepath.Clean(snapshot.IncompleteDir)
		}
	}
	for _, torrent := range snapshot.Torrents {
		if strings.TrimSpace(torrent.DownloadDir) == "" || !filepath.IsAbs(torrent.DownloadDir) {
			collector.markUnknown("torrent_download_dir_unknown:" + torrent.Hash)
			continue
		}
		downloadDir := filepath.Clean(torrent.DownloadDir)
		separateIncompleteDir := incompleteDir != "" &&
			resolvedPathForCompare(incompleteDir) != resolvedPathForCompare(downloadDir)
		if separateIncompleteDir && pathInsideResolved(incompleteDir, targetPath) {
			// incomplete-каталог Transmission может содержать файлы с именами,
			// изменёнными клиентом, поэтому защищаем весь выделенный каталог.
			collector.link("torrent_incomplete_dir:" + torrent.Hash)
		}
		if len(torrent.Files) == 0 {
			if pathInsideOrEqualResolved(downloadDir, targetPath) ||
				(incompleteDir != "" && pathInsideOrEqualResolved(incompleteDir, targetPath)) {
				collector.markUnknown("torrent_files_unknown:" + torrent.Hash)
			}
			continue
		}
		for _, file := range torrent.Files {
			if _, err := ValidateRelativePath(file.Name); err != nil {
				collector.markUnknown("torrent_file_path_invalid:" + torrent.Hash)
				continue
			}
			relativeName := filepath.FromSlash(file.Name)
			candidates := []string{
				filepath.Join(downloadDir, relativeName),
				filepath.Join(downloadDir, relativeName+".part"),
			}
			if incompleteDir != "" {
				candidates = append(candidates,
					filepath.Join(incompleteDir, relativeName),
					filepath.Join(incompleteDir, relativeName+".part"))
			}
			matched := false
			for _, candidate := range candidates {
				if samePhysicalPath(candidate, targetPath) {
					matched = true
					break
				}
				if targetInfo == nil {
					continue
				}
				if candidateInfo, statErr := os.Stat(candidate); statErr == nil && os.SameFile(targetInfo, candidateInfo) {
					matched = true
					break
				}
			}
			if matched {
				collector.link("torrent:" + torrent.Hash)
			}
		}
		// Файл с суффиксом .part внутри каталога задачи может быть временным
		// файлом Transmission даже при нестандартном имени.
		if strings.HasSuffix(targetPath, ".part") && pathInsideResolved(downloadDir, targetPath) {
			collector.link("torrent:" + torrent.Hash)
		}
	}
	return nil
}

func pathInsideResolved(root, target string) bool {
	root = resolvedPathForCompare(root)
	target = resolvedPathForCompare(target)
	relative, err := filepath.Rel(root, target)
	if err != nil || relative == "." || !filepath.IsLocal(relative) {
		return false
	}
	return true
}

func pathInsideOrEqualResolved(root, target string) bool {
	return resolvedPathForCompare(root) == resolvedPathForCompare(target) ||
		pathInsideResolved(root, target)
}
