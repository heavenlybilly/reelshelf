package downloadedfiles

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/fileguard"
	"reelshelf/server/internal/mediascan"
	"reelshelf/server/internal/storage"
)

// errScanUnsupported возвращает безопасный отказ нового сканирования на
// платформах вне целевых Linux и macOS без обхода и изменения индекса.
var errScanUnsupported = errors.New("downloads scanning is not supported on this platform")

// storageUnavailableError отличает недоступность корня или обязательного
// хранилища от ошибки отдельного подкаталога, которая является частичным обходом.
type storageUnavailableError struct {
	cause error
}

func (e *storageUnavailableError) Error() string {
	return "downloads storage unavailable: " + e.cause.Error()
}

func (e *storageUnavailableError) Unwrap() error { return e.cause }

/*
 * snapshotCache выполняет не более одного свежего read-only снимка Transmission
 * на один обход или HTTP-чтение. Все проверки fileguard для файлов получают
 * один и тот же снимок и не делают отдельный RPC-запрос на каждый файл.
 */
type snapshotCache struct {
	source   fileguard.TorrentSource
	once     sync.Once
	snapshot downloads.SafetySnapshot
	err      error
}

func (c *snapshotCache) load(ctx context.Context) (downloads.SafetySnapshot, error) {
	c.once.Do(func() {
		if c.source == nil {
			c.snapshot = downloads.SafetySnapshot{IncompleteDirKnown: false}
			return
		}
		if source, ok := c.source.(fileguard.SafetySnapshotSource); ok {
			c.snapshot, c.err = source.ReadSafetySnapshot(ctx)
			return
		}
		torrents, err := c.source.ReadSafetyTorrents(ctx)
		if err != nil {
			c.err = err
			return
		}
		c.snapshot = downloads.SafetySnapshot{Torrents: torrents, IncompleteDirKnown: false}
	})
	return c.snapshot, c.err
}

func (c *snapshotCache) ReadSafetySnapshot(ctx context.Context) (downloads.SafetySnapshot, error) {
	return c.load(ctx)
}

func (c *snapshotCache) ReadSafetyTorrents(ctx context.Context) ([]downloads.SafetyTorrent, error) {
	snapshot, err := c.load(ctx)
	if err != nil {
		return nil, err
	}
	return snapshot.Torrents, nil
}

type LinkObservation struct {
	InfoHash   string
	TaskName   string
	FileIndex  int
	LinkKind   string
	Confidence string
}

type ScannedFile struct {
	RelativePath        string
	FileType            string
	SizeBytes           int64
	ModifiedAt          int64
	FileIdentity        string
	Incomplete          bool
	TorrentCompleteness string
	Links               []LinkObservation
}

type scanRunResult struct {
	Files              []ScannedFile
	Failures           []mediascan.Failure
	SnapshotReconciled bool
	RootIdentity       string
}

type walkedFile struct {
	relativePath string
	fileType     string
	sizeBytes    int64
	modifiedAt   int64
	fileIdentity string
}

type verifyTarget struct {
	relativePath string
	fileIdentity string
}

type walkOptions struct {
	guard               *storage.Guard
	incompleteRel       string
	beforeOpenDirectory func(relative string)
}

type walkResult struct {
	files        []walkedFile
	failures     []mediascan.Failure
	rootIdentity string
	rootInfo     os.FileInfo
}

func resolvedForCompare(value string) string {
	clean := filepath.Clean(value)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	if parent, err := filepath.EvalSymlinks(filepath.Dir(clean)); err == nil {
		return filepath.Join(parent, filepath.Base(clean))
	}
	return clean
}

/*
 * incompleteExclusion вычисляет относительный путь выделенного incomplete-каталога
 * Transmission, только если он действительно расположен внутри корня загрузок.
 * Каталог на одном уровне с корнем или равный корню не исключает сам корень.
 */
func incompleteExclusion(root string, snapshot downloads.SafetySnapshot) string {
	if !snapshot.IncompleteDirEnabled || !snapshot.IncompleteDirKnown {
		return ""
	}
	if strings.TrimSpace(snapshot.IncompleteDir) == "" || !filepath.IsAbs(snapshot.IncompleteDir) {
		return ""
	}
	rootResolved := resolvedForCompare(root)
	dirResolved := resolvedForCompare(snapshot.IncompleteDir)
	relative, err := filepath.Rel(rootResolved, dirResolved)
	if err != nil || relative == "." || !filepath.IsLocal(relative) {
		return ""
	}
	return filepath.ToSlash(relative)
}

func serviceEntry(name string) bool {
	// Пространство .reelshelf-* зарезервировано для служебных каталогов и
	// маркеров ReelShelf, включая будущий временный каталог импорта.
	return strings.HasPrefix(name, ".reelshelf-")
}

func isIncompleteName(relative string) bool {
	return strings.HasSuffix(strings.ToLower(path.Base(relative)), ".part")
}

// devInoFromIdentity возвращает краткую часть dev:ino для сравнения
// жёстких ссылок в пределах целевых Unix-платформ.
func devInoFromIdentity(identity string) string {
	parts := strings.SplitN(identity, ":", 3)
	if len(parts) < 3 || parts[0] == "" || parts[1] == "" {
		return identity
	}
	return parts[0] + ":" + parts[1]
}

func rootIdentitiesMatch(expected, current string) bool {
	if expected == "" || current == "" {
		return false
	}
	return devInoFromIdentity(expected) == devInoFromIdentity(current)
}

func directoryIdentitiesMatch(expected, current string) bool {
	return rootIdentitiesMatch(expected, current)
}

func rootObjectsMatch(expectedInfo, currentInfo os.FileInfo, expectedIdentity, currentIdentity string) bool {
	if expectedInfo != nil && currentInfo != nil {
		return os.SameFile(expectedInfo, currentInfo)
	}
	return rootIdentitiesMatch(expectedIdentity, currentIdentity)
}

func sortWalkFailures(failures []mediascan.Failure) {
	sort.Slice(failures, func(i, j int) bool {
		if failures[i].RelativePath != failures[j].RelativePath {
			return failures[i].RelativePath < failures[j].RelativePath
		}
		if failures[i].Code != failures[j].Code {
			return failures[i].Code < failures[j].Code
		}
		return failures[i].Message < failures[j].Message
	})
}

/*
 * safeDownloadFailure формирует безопасные для API описание ошибки и
 * машинный код без абсолютных путей сервера. Подробные системные ошибки
 * файловой системы не попадают в download_scan_errors и HTTP-ответ.
 */
func safeDownloadFailure(relative, operation string, err error) mediascan.Failure {
	code := "SCAN_FILE_UNAVAILABLE"
	action := "Не удалось обработать элемент каталога."
	switch operation {
	case "opendir", "readdir":
		action = "Не удалось прочитать каталог."
	case "stat", "realpath":
		action = "Не удалось получить сведения о файле."
	}
	var errno syscall.Errno
	if err != nil && errors.As(err, &errno) {
		message := "Ошибка файловой системы."
		switch errno {
		case syscall.ENOENT:
			code, message = "ENOENT", "Файл или каталог не найден."
		case syscall.ENOTDIR:
			code, message = "ENOTDIR", "Ожидался каталог."
		case syscall.EACCES:
			code, message = "EACCES", "Доступ запрещён."
		case syscall.EPERM:
			code, message = "EPERM", "Операция не разрешена."
		case syscall.ELOOP:
			code, message = "ELOOP", "Обнаружена недопустимая символическая ссылка."
		case syscall.ENAMETOOLONG:
			code, message = "ENAMETOOLONG", "Слишком длинное имя файла."
		case syscall.EIO:
			code, message = "EIO", "Ошибка ввода-вывода."
		case syscall.EMFILE, syscall.ENFILE:
			code, message = "EMFILE", "Слишком много открытых файлов."
		default:
			message = fmt.Sprintf("Ошибка файловой системы: %s.", errno.Error())
		}
		return mediascan.Failure{RelativePath: relative, Code: code, Message: action + " " + message}
	}
	return mediascan.Failure{RelativePath: relative, Code: code, Message: action}
}

type snapshotCandidate struct {
	torrent downloads.SafetyTorrent
	file    downloads.SafetyTorrentFile
}

type snapshotCandidateRef struct {
	owner     int
	candidate int
}

/*
 * snapshotFileIndex один раз индексирует допустимые пути-кандидаты снимка
 * Transmission, их разрешённые пути и надёжные dev:ino. Сопоставление
 * нескольких найденных файлов затем не повторяет Lstat/EvalSymlinks одного
 * и того же кандидата для каждого файла.
 */
type snapshotFileIndex struct {
	candidates []snapshotCandidate
	paths      map[string][]snapshotCandidateRef
	resolved   map[string][]snapshotCandidateRef
	hardlinks  map[string][]snapshotCandidateRef
}

func buildSnapshotFileIndex(snapshot downloads.SafetySnapshot) *snapshotFileIndex {
	index := &snapshotFileIndex{
		paths:     make(map[string][]snapshotCandidateRef),
		resolved:  make(map[string][]snapshotCandidateRef),
		hardlinks: make(map[string][]snapshotCandidateRef),
	}
	incompleteDir := ""
	if snapshot.IncompleteDirKnown && snapshot.IncompleteDirEnabled &&
		strings.TrimSpace(snapshot.IncompleteDir) != "" && filepath.IsAbs(snapshot.IncompleteDir) {
		incompleteDir = filepath.Clean(snapshot.IncompleteDir)
	}
	for _, torrent := range snapshot.Torrents {
		if strings.TrimSpace(torrent.DownloadDir) == "" || !filepath.IsAbs(torrent.DownloadDir) {
			continue
		}
		downloadDir := filepath.Clean(torrent.DownloadDir)
		for _, torrentFile := range torrent.Files {
			if _, err := fileguard.ValidateRelativePath(torrentFile.Name); err != nil {
				continue
			}
			relativeName := filepath.FromSlash(torrentFile.Name)
			candidates := []string{
				filepath.Join(downloadDir, relativeName),
				filepath.Join(downloadDir, relativeName+".part"),
			}
			if incompleteDir != "" {
				candidates = append(candidates,
					filepath.Join(incompleteDir, relativeName),
					filepath.Join(incompleteDir, relativeName+".part"))
			}
			owner := len(index.candidates)
			index.candidates = append(index.candidates, snapshotCandidate{torrent: torrent, file: torrentFile})
			for candidateIndex, candidate := range candidates {
				clean := filepath.Clean(candidate)
				info, statErr := os.Lstat(clean)
				if statErr == nil && info.Mode()&os.ModeSymlink != 0 {
					// Символическая ссылка не считается путём физического файла.
					continue
				}
				ref := snapshotCandidateRef{owner: owner, candidate: candidateIndex}
				index.paths[clean] = append(index.paths[clean], ref)
				if resolved, err := filepath.EvalSymlinks(clean); err == nil {
					index.resolved[resolved] = append(index.resolved[resolved], ref)
				}
				if statErr == nil && info.Mode().IsRegular() {
					if identity, err := fileguard.FileIdentity(info); err == nil {
						if key := devInoFromIdentity(identity); key != "" {
							index.hardlinks[key] = append(index.hardlinks[key], ref)
						}
					}
				}
			}
		}
	}
	return index
}

type snapshotCandidateMatch struct {
	candidate int
	kind      string
}

func addSnapshotCandidateMatch(matches map[int]snapshotCandidateMatch, ref snapshotCandidateRef, kind string) {
	existing, found := matches[ref.owner]
	if found {
		if ref.candidate > existing.candidate {
			return
		}
		if ref.candidate == existing.candidate && existing.kind == "path" {
			return
		}
	}
	matches[ref.owner] = snapshotCandidateMatch{candidate: ref.candidate, kind: kind}
}

func (index *snapshotFileIndex) match(actualPath, actualIdentity string) map[int]snapshotCandidateMatch {
	matches := make(map[int]snapshotCandidateMatch)
	for _, ref := range index.paths[actualPath] {
		addSnapshotCandidateMatch(matches, ref, "path")
	}
	for _, ref := range index.resolved[actualPath] {
		addSnapshotCandidateMatch(matches, ref, "path")
	}
	if actualDevIno := devInoFromIdentity(actualIdentity); actualDevIno != "" {
		for _, ref := range index.hardlinks[actualDevIno] {
			addSnapshotCandidateMatch(matches, ref, "hardlink")
		}
	}
	return matches
}

/*
 * matchSnapshotFiles объединяет физические файлы со свежим снимком Transmission.
 * Полнота подтверждается только данными Transmission и совпадением фактического
 * размера; размер или расширение сами по себе никогда не считаются подтверждением.
 */
func matchSnapshotFiles(root string, walked []walkedFile, snapshot downloads.SafetySnapshot, available bool) []ScannedFile {
	result := make([]ScannedFile, 0, len(walked))
	var index *snapshotFileIndex
	if available && len(walked) > 0 {
		index = buildSnapshotFileIndex(snapshot)
	}
	for _, file := range walked {
		actualPath := filepath.Join(root, filepath.FromSlash(file.relativePath))
		scanned := ScannedFile{
			RelativePath: file.relativePath,
			FileType:     file.fileType,
			SizeBytes:    file.sizeBytes,
			ModifiedAt:   file.modifiedAt,
			FileIdentity: file.fileIdentity,
			Incomplete:   isIncompleteName(file.relativePath),
		}
		if index != nil {
			matches := index.match(actualPath, file.fileIdentity)
			if len(matches) > 0 {
				owners := make([]int, 0, len(matches))
				for owner := range matches {
					owners = append(owners, owner)
				}
				sort.Ints(owners)
				links := make([]LinkObservation, 0, len(owners))
				var pairs []snapshotCandidate
				for _, owner := range owners {
					pair := index.candidates[owner]
					kind := matches[owner].kind
					pairs = append(pairs, pair)
					links = append(links, LinkObservation{
						InfoHash:   pair.torrent.Hash,
						TaskName:   pair.torrent.Name,
						FileIndex:  pair.file.Index,
						LinkKind:   kind,
						Confidence: "confirmed",
					})
				}
				sort.Slice(links, func(i, j int) bool {
					if links[i].InfoHash != links[j].InfoHash {
						return links[i].InfoHash < links[j].InfoHash
					}
					if links[i].FileIndex != links[j].FileIndex {
						return links[i].FileIndex < links[j].FileIndex
					}
					return links[i].LinkKind < links[j].LinkKind
				})
				scanned.Links = links
				partial, confirmed, unverified := false, false, false
				for _, pair := range pairs {
					completeness := fileguard.FileCompleteness(pair.torrent, pair.file)
					if completeness == fileguard.CompletenessConfirmedComplete && pair.file.Size != file.sizeBytes {
						completeness = fileguard.CompletenessUnverified
					}
					switch completeness {
					case fileguard.CompletenessKnownPartial:
						partial = true
					case fileguard.CompletenessConfirmedComplete:
						confirmed = true
					default:
						unverified = true
					}
				}
				switch {
				case partial:
					scanned.TorrentCompleteness = string(fileguard.CompletenessKnownPartial)
				case confirmed && !unverified:
					scanned.TorrentCompleteness = string(fileguard.CompletenessConfirmedComplete)
				default:
					scanned.TorrentCompleteness = string(fileguard.CompletenessUnverified)
				}
			}
		}
		result = append(result, scanned)
	}
	return result
}

func (s *Service) scanFiles(ctx context.Context, root string) (scanRunResult, error) {
	if err := ctx.Err(); err != nil {
		return scanRunResult{}, err
	}
	if !scanningSupported() {
		return scanRunResult{}, errScanUnsupported
	}
	if err := fileguard.CheckStorageTree(s.storage, fileguard.RootDownloads, root); err != nil {
		return scanRunResult{}, &storageUnavailableError{cause: err}
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return scanRunResult{}, &storageUnavailableError{cause: err}
	}
	info, err := os.Stat(canonicalRoot)
	if err != nil {
		return scanRunResult{}, &storageUnavailableError{cause: err}
	}
	if !info.IsDir() {
		return scanRunResult{}, &storageUnavailableError{cause: fmt.Errorf("downloads root is not a directory")}
	}

	var snapshot downloads.SafetySnapshot
	snapshotReconciled := false
	if s.source != nil {
		cache := &snapshotCache{source: s.source}
		loaded, snapshotErr := cache.load(ctx)
		if ctx.Err() != nil {
			return scanRunResult{}, ctx.Err()
		}
		if snapshotErr == nil {
			snapshot = loaded
			snapshotReconciled = true
		}
	}

	incompleteRel := incompleteExclusion(canonicalRoot, snapshot)
	walked, err := walkDownloads(ctx, canonicalRoot, walkOptions{
		guard:               s.storage,
		incompleteRel:       incompleteRel,
		beforeOpenDirectory: s.beforeOpenDirectory,
	})
	if err != nil {
		if ctx.Err() != nil {
			return scanRunResult{}, ctx.Err()
		}
		return scanRunResult{}, err
	}
	failures := walked.failures
	if err := ctx.Err(); err != nil {
		return scanRunResult{}, err
	}
	// Хранилище могло отключиться или подмениться во время обхода: повторная
	// проверка дерева, корня и каждого найденного пути запрещает применять
	// неполный или подменённый снимок.
	if err := fileguard.CheckStorageTree(s.storage, fileguard.RootDownloads, root); err != nil {
		return scanRunResult{}, &storageUnavailableError{cause: err}
	}
	if err := verifyRootPath(canonicalRoot, walked.rootIdentity, walked.rootInfo); err != nil {
		return scanRunResult{}, &storageUnavailableError{cause: err}
	}
	rootHandle, err := openRootDirectory(canonicalRoot)
	if err != nil {
		return scanRunResult{}, &storageUnavailableError{cause: err}
	}
	defer rootHandle.Close()
	openedRootInfo, err := rootHandle.Stat()
	if err != nil {
		return scanRunResult{}, &storageUnavailableError{cause: err}
	}
	openedRootIdentity, err := fileguard.FileIdentity(openedRootInfo)
	if err != nil || !rootObjectsMatch(walked.rootInfo, openedRootInfo, walked.rootIdentity, openedRootIdentity) {
		return scanRunResult{}, &storageUnavailableError{cause: fmt.Errorf("downloads root identity changed during scan")}
	}
	verified := make([]walkedFile, 0, len(walked.files))
	for _, file := range walked.files {
		absolute := filepath.Join(canonicalRoot, filepath.FromSlash(file.relativePath))
		if err := fileguard.CheckStorage(s.storage, fileguard.RootDownloads, absolute); err != nil {
			return scanRunResult{}, &storageUnavailableError{cause: err}
		}
		if s.beforeVerify != nil {
			s.beforeVerify(file.relativePath)
		}
		target := verifyTarget{
			relativePath: file.relativePath, fileIdentity: file.fileIdentity,
		}
		if err := verifyFileWithinRoot(rootHandle, target); err != nil {
			failures = append(failures, mediascan.Failure{
				RelativePath: file.relativePath,
				Code:         "FILE_CHANGED_DURING_SCAN",
				Message:      "Путь или файл изменён во время обхода.",
			})
			continue
		}
		verified = append(verified, file)
	}
	if err := verifyRootPath(canonicalRoot, walked.rootIdentity, walked.rootInfo); err != nil {
		return scanRunResult{}, &storageUnavailableError{cause: err}
	}
	if err := ctx.Err(); err != nil {
		return scanRunResult{}, err
	}
	sortWalkFailures(failures)
	files := matchSnapshotFiles(canonicalRoot, verified, snapshot, snapshotReconciled)
	return scanRunResult{
		Files:              files,
		Failures:           failures,
		SnapshotReconciled: snapshotReconciled,
		RootIdentity:       fileguard.StorageIdentity(s.storage, fileguard.RootDownloads),
	}, nil
}
