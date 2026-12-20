package downloadedfiles

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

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

/*
 * scanFiles выполняет один снимок индекса: проверяет доступность корня,
 * получает свежий снимок Transmission, обходит каталог через безопасный
 * дескрипторный обход и повторно подтверждает корень и каждый путь перед
 * сопоставлением с торрент-связями. Любая ошибка хранилища отменяет
 * применение результатов, чтобы не сохранить неполный снимок.
 */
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
	if err := ctx.Err(); err != nil {
		return scanRunResult{}, err
	}
	failures := walked.failures
	verified, failures, err := s.verifyWalkedFiles(ctx, canonicalRoot, root, walked, failures)
	if err != nil {
		return scanRunResult{}, err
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

/*
 * verifyWalkedFiles повторно проверяет дерево хранилища, идентичность корня
 * и каждого найденного файла через открытый дескриптор корня. Подмена корня
 * или хранилища прерывает скан, а изменённый отдельный файл исключается с
 * записью безопасной ошибки в failures.
 */
func (s *Service) verifyWalkedFiles(ctx context.Context, canonicalRoot, root string, walked walkResult,
	failures []mediascan.Failure) ([]walkedFile, []mediascan.Failure, error) {
	if err := ctx.Err(); err != nil {
		return nil, failures, err
	}
	// Хранилище могло отключиться или подмениться во время обхода: повторная
	// проверка дерева, корня и каждого найденного пути запрещает применять
	// неполный или подменённый снимок.
	if err := fileguard.CheckStorageTree(s.storage, fileguard.RootDownloads, root); err != nil {
		return nil, failures, &storageUnavailableError{cause: err}
	}
	if err := verifyRootPath(canonicalRoot, walked.rootIdentity, walked.rootInfo); err != nil {
		return nil, failures, &storageUnavailableError{cause: err}
	}
	rootHandle, err := openRootDirectory(canonicalRoot)
	if err != nil {
		return nil, failures, &storageUnavailableError{cause: err}
	}
	defer rootHandle.Close()
	openedRootInfo, err := rootHandle.Stat()
	if err != nil {
		return nil, failures, &storageUnavailableError{cause: err}
	}
	openedRootIdentity, err := fileguard.FileIdentity(openedRootInfo)
	if err != nil || !rootObjectsMatch(walked.rootInfo, openedRootInfo, walked.rootIdentity, openedRootIdentity) {
		return nil, failures, &storageUnavailableError{cause: fmt.Errorf("downloads root identity changed during scan")}
	}
	verified := make([]walkedFile, 0, len(walked.files))
	for _, file := range walked.files {
		absolute := filepath.Join(canonicalRoot, filepath.FromSlash(file.relativePath))
		if err := fileguard.CheckStorage(s.storage, fileguard.RootDownloads, absolute); err != nil {
			return nil, failures, &storageUnavailableError{cause: err}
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
		return nil, failures, &storageUnavailableError{cause: err}
	}
	return verified, failures, nil
}
