//go:build linux || darwin

package downloadedfiles

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/unix"

	"reelshelf/server/internal/fileguard"
	"reelshelf/server/internal/mediascan"
)

type statInfo struct {
	identity   string
	size       int64
	modifiedAt int64
	dir        bool
	regular    bool
	symlink    bool
}

func scanningSupported() bool { return true }

func readEntryMetadata(dirFd int, name string) (statInfo, error) {
	var stat unix.Stat_t
	if err := unix.Fstatat(dirFd, name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return statInfo{}, err
	}
	return statInfoFromUnix(&stat), nil
}

func openRootDirectory(root string) (*os.File, error) {
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), root), nil
}

func openDirAt(parentFd int, name string) (*os.File, error) {
	fd, err := unix.Openat(parentFd, name,
		unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func verifyRootPath(root, expectedIdentity string, expectedInfo os.FileInfo) error {
	handle, err := openRootDirectory(root)
	if err != nil {
		return err
	}
	defer handle.Close()
	currentInfo, err := handle.Stat()
	if err != nil {
		return err
	}
	currentIdentity, err := fileguard.FileIdentity(currentInfo)
	if err != nil {
		return err
	}
	if !rootObjectsMatch(expectedInfo, currentInfo, expectedIdentity, currentIdentity) {
		return fmt.Errorf("downloads root identity changed")
	}
	return nil
}

/*
 * verifyFileWithinRoot повторно проходит путь от дескриптора корня без
 * следования по символическим ссылкам и подтверждает идентичность файла перед
 * применением результатов обхода.
 */
func verifyFileWithinRoot(rootFile *os.File, target verifyTarget) error {
	relative := target.relativePath
	expectedIdentity := target.fileIdentity
	clean, err := fileguard.ValidateRelativePath(relative)
	if err != nil {
		return err
	}
	segments := strings.Split(clean, "/")
	currentFD := int(rootFile.Fd())
	var opened []*os.File
	defer func() {
		for _, file := range opened {
			_ = file.Close()
		}
	}()
	for _, segment := range segments[:len(segments)-1] {
		child, err := openDirAt(currentFD, segment)
		if err != nil {
			return err
		}
		opened = append(opened, child)
		currentFD = int(child.Fd())
	}
	meta, err := readEntryMetadata(currentFD, segments[len(segments)-1])
	if err != nil {
		return err
	}
	if meta.symlink || !meta.regular {
		return fmt.Errorf("downloads path is not a regular file: %s", relative)
	}
	if expectedIdentity == "" || meta.identity != expectedIdentity {
		return fmt.Errorf("downloads file identity changed: %s", relative)
	}
	return nil
}

func walkDownloads(ctx context.Context, root string, options walkOptions) (walkResult, error) {
	result := walkResult{files: []walkedFile{}, failures: []mediascan.Failure{}}
	rootHandle, err := openRootDirectory(root)
	if err != nil {
		return walkResult{}, &storageUnavailableError{cause: err}
	}
	defer rootHandle.Close()
	rootInfo, err := rootHandle.Stat()
	if err != nil {
		return walkResult{}, &storageUnavailableError{cause: err}
	}
	rootIdentity, err := fileguard.FileIdentity(rootInfo)
	if err != nil {
		return walkResult{}, &storageUnavailableError{cause: err}
	}
	result.rootIdentity = rootIdentity
	result.rootInfo = rootInfo
	if err := walkDownloadDirectory(ctx, root, "", options, rootHandle, &result.files, &result.failures); err != nil {
		return walkResult{}, err
	}
	sort.Slice(result.files, func(i, j int) bool {
		return result.files[i].relativePath < result.files[j].relativePath
	})
	sortWalkFailures(result.failures)
	return result, nil
}

func walkDownloadDirectory(ctx context.Context, root, relativeDir string, options walkOptions,
	directory *os.File, files *[]walkedFile, failures *[]mediascan.Failure) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	directoryPath := root
	if relativeDir != "" {
		directoryPath = filepath.Join(root, filepath.FromSlash(relativeDir))
	}
	if err := fileguard.CheckStorage(options.guard, fileguard.RootDownloads, directoryPath); err != nil {
		if fileguard.IsStorageError(err) {
			return &storageUnavailableError{cause: err}
		}
		return err
	}
	dirFd := int(directory.Fd())
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, readErr := directory.ReadDir(32)
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := entry.Name()
			if serviceEntry(name) {
				continue
			}
			relative := filepath.ToSlash(filepath.Join(filepath.FromSlash(relativeDir), name))
			if options.incompleteRel != "" && relative == options.incompleteRel {
				continue
			}
			meta, metadataErr := readEntryMetadata(dirFd, name)
			if metadataErr != nil {
				*failures = append(*failures, safeDownloadFailure(relative, "stat", metadataErr))
				continue
			}
			if meta.symlink {
				continue
			}
			if meta.dir {
				if relativeDir == "" && name == "incomplete" {
					continue
				}
				if options.beforeOpenDirectory != nil {
					options.beforeOpenDirectory(relative)
				}
				child, openErr := openDirAt(dirFd, name)
				if openErr != nil {
					*failures = append(*failures, safeDownloadFailure(relative, "opendir", openErr))
					continue
				}
				openedInfo, statErr := child.Stat()
				if statErr != nil {
					_ = child.Close()
					*failures = append(*failures, safeDownloadFailure(relative, "stat", statErr))
					continue
				}
				openedIdentity, identityErr := fileguard.FileIdentity(openedInfo)
				if identityErr != nil || !openedInfo.IsDir() || !directoryIdentitiesMatch(meta.identity, openedIdentity) {
					_ = child.Close()
					*failures = append(*failures, mediascan.Failure{
						RelativePath: relative,
						Code:         "DIRECTORY_CHANGED",
						Message:      "Каталог изменён во время обхода.",
					})
					continue
				}
				walkErr := walkDownloadDirectory(ctx, root, relative, options, child, files, failures)
				_ = child.Close()
				if walkErr != nil {
					return walkErr
				}
				continue
			}
			if !meta.regular {
				// Специальные файлы (FIFO, сокеты, устройства) не индексируются.
				continue
			}
			if _, err := fileguard.ValidateRelativePath(relative); err != nil {
				*failures = append(*failures, mediascan.Failure{
					RelativePath: relative,
					Code:         "INVALID_PATH",
					Message:      "Имя файла не может быть сохранено как относительный путь.",
				})
				continue
			}
			fileType := "other"
			if mediascan.IsVideoFile(name) {
				fileType = "video"
			}
			*files = append(*files, walkedFile{
				relativePath: relative,
				fileType:     fileType,
				sizeBytes:    meta.size,
				modifiedAt:   meta.modifiedAt,
				fileIdentity: meta.identity,
			})
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			if relativeDir == "" {
				return &storageUnavailableError{cause: readErr}
			}
			*failures = append(*failures, safeDownloadFailure(relativeDir, "readdir", readErr))
			return nil
		}
	}
}
