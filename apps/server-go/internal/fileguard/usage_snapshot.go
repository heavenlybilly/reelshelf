package fileguard

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

/*
 * UsageReader выполняет проверки использования файлов в пределах одного
 * read-only запроса. Незавершённые операции, таблицы SQLite, staging-каталоги,
 * снимок Transmission и индексы путей/физических идентичностей читаются не
 * более одного раза и переиспользуются для всех файлов запроса.
 *
 * UsageReader не является долгоживущим кешем: он создаётся на один запрос или
 * обход и не сохраняется в Service. Перед изменяющими операциями используется
 * отдельный свежий InspectFileUsage.
 */
type UsageReader struct {
	ctx    context.Context
	db     *sql.DB
	source TorrentSource
	roots  Roots

	pendingOnce sync.Once
	pending     []PendingOperation
	pendingErr  error

	snapshotOnce sync.Once
	snapshot     *usageSnapshot
	snapshotErr  error
}

func NewUsageReader(ctx context.Context, db *sql.DB, source TorrentSource, roots Roots) *UsageReader {
	return &UsageReader{ctx: ctx, db: db, source: source, roots: roots}
}

func (r *UsageReader) pendingOperations() ([]PendingOperation, error) {
	r.pendingOnce.Do(func() {
		r.pending, r.pendingErr = ListPendingOperations(r.ctx, r.db)
	})
	return r.pending, r.pendingErr
}

func (r *UsageReader) readSnapshot() (*usageSnapshot, error) {
	r.snapshotOnce.Do(func() {
		r.snapshot, r.snapshotErr = loadUsageSnapshot(r.ctx, r.db, r.source, r.roots)
	})
	return r.snapshot, r.snapshotErr
}

func (r *UsageReader) Inspect(target Target) (UsageResult, error) {
	if !target.Root.Valid() {
		return UsageResult{}, fmt.Errorf("%w: unknown root %q", ErrRootNotConfigured, target.Root)
	}
	relative, err := ValidateRelativePath(target.RelativePath)
	if err != nil {
		return UsageResult{}, err
	}
	rootPath := r.roots.Path(target.Root)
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
	downloadedFileID, err := resolveTargetDownloadedFileID(r.ctx, r.db, target, relative)
	if err != nil {
		return UsageResult{}, err
	}
	target.DownloadedFileID = downloadedFileID

	operations, err := r.pendingOperations()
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

	snapshot, err := r.readSnapshot()
	if err != nil {
		return UsageResult{}, err
	}
	collector := newUsageCollector()
	collector.activeHashes = snapshot.activeHashes
	collector.activeTorrent = snapshot.activeTorrent
	snapshot.collectDatabaseUsage(target, relative, identity, collector)
	snapshot.collectHardlinkUsage(identity, targetInfo, collector)
	if err := collectOwnerMarkerUsage(rootPath, target, relative, collector); err != nil {
		return UsageResult{}, err
	}
	snapshot.collectRPCSafetyUsage(absolutePath, targetInfo, collector)
	if r.source == nil && collector.activeTorrent > 0 {
		collector.markUnknown("transmission_not_configured")
	}
	return collector.result(), nil
}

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

func (s *usageSnapshot) collectDatabaseUsage(target Target, relative, identity string, collector *usageCollector) {
	for _, task := range s.activeTasks {
		if target.Root == RootDownloads && task.dir != "" && pathMatchesDirectory(relative, task.dir) {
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
				if candidate == relative {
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

type rpcUsageSnapshot struct {
	unavailable        bool
	baseUnknown        []string
	incompleteDir      string
	incompleteResolved string
	torrents           []rpcUsageTorrent
	pathIndex          map[string][]int
	identityIndex      map[string][]int
	candidates         []rpcUsageCandidate
}

type rpcUsageTorrent struct {
	hash                string
	invalidDir          bool
	emptyFiles          bool
	invalidPath         bool
	downloadDirResolved string
	separateIncomplete  bool
}

type rpcUsageCandidate struct {
	torrentIndex int
	info         os.FileInfo
}

func loadRPCUsageSnapshot(ctx context.Context, source TorrentSource) *rpcUsageSnapshot {
	snapshot, err := readSafetySnapshot(ctx, source)
	if err != nil {
		return &rpcUsageSnapshot{unavailable: true}
	}
	result := &rpcUsageSnapshot{
		pathIndex:     make(map[string][]int),
		identityIndex: make(map[string][]int),
	}
	if !snapshot.IncompleteDirKnown {
		addUnique(&result.baseUnknown, "transmission_incomplete_dir_unknown")
	} else if snapshot.IncompleteDirEnabled {
		if strings.TrimSpace(snapshot.IncompleteDir) == "" || !filepath.IsAbs(snapshot.IncompleteDir) {
			addUnique(&result.baseUnknown, "transmission_incomplete_dir_invalid")
		} else {
			result.incompleteDir = filepath.Clean(snapshot.IncompleteDir)
			result.incompleteResolved = resolvedPathForCompare(result.incompleteDir)
		}
	}
	for _, torrent := range snapshot.Torrents {
		torrentIndex := len(result.torrents)
		entry := rpcUsageTorrent{hash: torrent.Hash}
		if strings.TrimSpace(torrent.DownloadDir) == "" || !filepath.IsAbs(torrent.DownloadDir) {
			entry.invalidDir = true
			result.torrents = append(result.torrents, entry)
			continue
		}
		downloadDir := filepath.Clean(torrent.DownloadDir)
		entry.downloadDirResolved = resolvedPathForCompare(downloadDir)
		entry.separateIncomplete = result.incompleteDir != "" &&
			result.incompleteResolved != entry.downloadDirResolved
		entry.emptyFiles = len(torrent.Files) == 0
		result.torrents = append(result.torrents, entry)
		if entry.emptyFiles {
			continue
		}
		for _, file := range torrent.Files {
			if _, err := ValidateRelativePath(file.Name); err != nil {
				result.torrents[torrentIndex].invalidPath = true
				continue
			}
			relativeName := filepath.FromSlash(file.Name)
			candidates := []string{
				filepath.Join(downloadDir, relativeName),
				filepath.Join(downloadDir, relativeName+".part"),
			}
			if result.incompleteDir != "" {
				candidates = append(candidates,
					filepath.Join(result.incompleteDir, relativeName),
					filepath.Join(result.incompleteDir, relativeName+".part"))
			}
			for _, candidate := range candidates {
				resolved := resolvedPathForCompare(candidate)
				result.pathIndex[resolved] = append(result.pathIndex[resolved], torrentIndex)
				info, statErr := os.Stat(candidate)
				if statErr != nil {
					continue
				}
				if key := physicalIdentityKey(info); key != "" {
					result.identityIndex[key] = append(result.identityIndex[key], torrentIndex)
				}
				result.candidates = append(result.candidates, rpcUsageCandidate{torrentIndex: torrentIndex, info: info})
			}
		}
	}
	return result
}

func pathInsideResolvedValues(rootResolved, targetResolved string) bool {
	relative, err := filepath.Rel(rootResolved, targetResolved)
	if err != nil || relative == "." || !filepath.IsLocal(relative) {
		return false
	}
	return true
}

func pathInsideOrEqualResolvedValues(rootResolved, targetResolved string) bool {
	return rootResolved == targetResolved ||
		pathInsideResolvedValues(rootResolved, targetResolved)
}

func (s *usageSnapshot) collectRPCSafetyUsage(targetPath string, targetInfo os.FileInfo, collector *usageCollector) {
	rpc := s.rpc
	if rpc == nil {
		return
	}
	if rpc.unavailable {
		collector.markUnknown("transmission_snapshot_unavailable")
		return
	}
	for _, reason := range rpc.baseUnknown {
		collector.markUnknown(reason)
	}
	targetResolved := resolvedPathForCompare(targetPath)
	matchedTorrents := make(map[int]bool)
	for _, torrentIndex := range rpc.pathIndex[targetResolved] {
		matchedTorrents[torrentIndex] = true
	}
	if targetInfo != nil {
		if key := physicalIdentityKey(targetInfo); key != "" {
			for _, torrentIndex := range rpc.identityIndex[key] {
				matchedTorrents[torrentIndex] = true
			}
		} else {
			for _, candidate := range rpc.candidates {
				if candidate.info != nil && os.SameFile(targetInfo, candidate.info) {
					matchedTorrents[candidate.torrentIndex] = true
				}
			}
		}
	}
	hasPartSuffix := strings.HasSuffix(targetPath, ".part")
	insideIncomplete := rpc.incompleteDir != "" &&
		pathInsideResolvedValues(rpc.incompleteResolved, targetResolved)
	for torrentIndex, torrent := range rpc.torrents {
		if torrent.invalidDir {
			collector.markUnknown("torrent_download_dir_unknown:" + torrent.hash)
			continue
		}
		if torrent.separateIncomplete && insideIncomplete {
			// incomplete-каталог Transmission может содержать файлы с именами,
			// изменёнными клиентом, поэтому защищаем весь выделенный каталог.
			collector.link("torrent_incomplete_dir:" + torrent.hash)
		}
		if torrent.emptyFiles {
			if pathInsideOrEqualResolvedValues(torrent.downloadDirResolved, targetResolved) ||
				(rpc.incompleteDir != "" && pathInsideOrEqualResolvedValues(rpc.incompleteResolved, targetResolved)) {
				collector.markUnknown("torrent_files_unknown:" + torrent.hash)
			}
			continue
		}
		if torrent.invalidPath {
			collector.markUnknown("torrent_file_path_invalid:" + torrent.hash)
		}
		if matchedTorrents[torrentIndex] {
			collector.link("torrent:" + torrent.hash)
		}
		// Файл с суффиксом .part внутри каталога задачи может быть временным
		// файлом Transmission даже при нестандартном имени.
		if hasPartSuffix && pathInsideResolvedValues(torrent.downloadDirResolved, targetResolved) {
			collector.link("torrent:" + torrent.hash)
		}
	}
}
