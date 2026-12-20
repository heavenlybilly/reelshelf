// Package mediascan discovers video files without modifying the media library.
package mediascan

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
)

type StructureStatus string

const (
	Unmatched StructureStatus = "unmatched"
	Invalid   StructureStatus = "invalid"
	Valid     StructureStatus = "valid"
)

type File struct {
	CanonicalTitle   *string         `json:"canonicalTitle"`
	CanonicalYear    *int            `json:"canonicalYear"`
	DisplayName      string          `json:"displayName"`
	Extension        string          `json:"extension"`
	ModifiedAt       float64         `json:"modifiedAt"`
	OriginalFileName string          `json:"originalFileName"`
	RelativePath     string          `json:"relativePath"`
	SizeBytes        int64           `json:"sizeBytes"`
	StructureStatus  StructureStatus `json:"structureStatus"`
}

type Failure struct {
	RelativePath string `json:"relativePath"`
	Code         string `json:"code"`
	Message      string `json:"message"`
}

type Result struct {
	Discovered map[string]File `json:"discovered"`
	Failures   []Failure       `json:"failures"`
}

var videoExtensions = map[string]bool{
	".3gp": true, ".avi": true, ".flv": true, ".m2ts": true,
	".m4v": true, ".mkv": true, ".mov": true, ".mp4": true,
	".mpeg": true, ".mpg": true, ".mts": true, ".ogv": true,
	".ts": true, ".webm": true, ".wmv": true,
}

const outsideRootMessage = "Путь выходит за пределы корня медиатеки."

// IsVideoFile сообщает, относится ли имя файла к известным видеоформатам.
// Проверка выполняется по расширению и используется также индексом скачанных файлов.
func IsVideoFile(name string) bool {
	return videoExtensions[strings.ToLower(extension(name))]
}

// Scan walks root and returns discovered files alongside recoverable filesystem
// failures. Cancellation returns a context error and discards partial results.
func Scan(ctx context.Context, root string) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return Result{}, err
	}
	result := Result{Discovered: make(map[string]File), Failures: []Failure{}}
	// Check the user-supplied root before opening it, since it may be a
	// regular file or a FIFO. Entries below the root come from ReadDir.
	info, err := os.Stat(root)
	if cancelErr := ctx.Err(); cancelErr != nil {
		return Result{}, cancelErr
	}
	if err == nil && !info.IsDir() {
		err = syscall.ENOTDIR
	}
	if err != nil {
		result.Failures = append(result.Failures, filesystemFailure(".", root, "opendir", err))
		return result, nil
	}
	if err := walk(ctx, absoluteRoot, root, &result); err != nil {
		return Result{}, err
	}
	return result, nil
}

func walk(ctx context.Context, root, directory string, result *Result) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	absoluteDirectory, err := filepath.Abs(directory)
	if err != nil {
		return err
	}
	handle, err := os.Open(directory)
	if err != nil {
		result.Failures = append(result.Failures, filesystemFailure(relativePath(root, absoluteDirectory), directory, "opendir", err))
		return nil
	}
	defer handle.Close()

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, readErr := handle.ReadDir(32)
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := entry.Name()
			if entry.Type()&os.ModeSymlink != 0 || name == ".reelshelf-trash" ||
				(absoluteDirectory == root && name == ".reelshelf-torrents") {
				continue
			}
			path := filepath.Join(absoluteDirectory, name)
			if entry.IsDir() {
				if err := walk(ctx, root, path, result); err != nil {
					return err
				}
			} else if entry.Type().IsRegular() {
				discover(root, path, name, result)
			}
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				return readErr
			}
			return ctx.Err()
		}
	}
}

func discover(root, path, name string, result *Result) {
	ext := extension(name)
	lowerExt := strings.ToLower(ext)
	if !videoExtensions[lowerExt] {
		return
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		result.Failures = append(result.Failures, filesystemFailure(relativePath(root, path), path, "realpath", err))
		return
	}
	resolvedRelative := relativePath(root, resolved)
	if resolvedRelative == "." || resolvedRelative == ".." || strings.HasPrefix(resolvedRelative, "../") {
		result.Failures = append(result.Failures, Failure{
			RelativePath: relativePath(root, path),
			Code:         "PATH_OUTSIDE_MEDIA_ROOT",
			Message:      outsideRootMessage,
		})
		return
	}
	info, err := os.Stat(resolved)
	if err != nil {
		result.Failures = append(result.Failures, filesystemFailure(relativePath(root, path), resolved, "stat", err))
		return
	}
	if !info.Mode().IsRegular() {
		return
	}
	relative := relativePath(root, path)
	status, title, year := canonicalStructure(relative, strings.TrimSuffix(name, ext))
	modified := info.ModTime()
	result.Discovered[relative] = File{
		CanonicalTitle: title, CanonicalYear: year,
		DisplayName: strings.TrimSuffix(name, lowerExt), Extension: lowerExt,
		ModifiedAt:       float64(modified.Unix()*1000) + float64(modified.Nanosecond())/1e6,
		OriginalFileName: name, RelativePath: relative,
		SizeBytes: info.Size(), StructureStatus: status,
	}
}

func relativePath(root, path string) string {
	// Both arguments are absolute paths on the same filesystem volume.
	relative, _ := filepath.Rel(root, path)
	return filepath.ToSlash(relative)
}

func extension(name string) string {
	ext := filepath.Ext(name)
	if ext == name {
		return ""
	}
	return ext
}

var canonicalDirectory = regexp.MustCompile(`^([^\n\r\x{2028}\x{2029}]+) \(([0-9]{4})\)$`)

func canonicalStructure(path, baseName string) (StructureStatus, *string, *int) {
	directory, file, found := strings.Cut(path, "/")
	if !found || strings.Contains(file, "/") {
		return Unmatched, nil, nil
	}
	match := canonicalDirectory.FindStringSubmatch(directory)
	if match == nil {
		return Unmatched, nil, nil
	}
	title := strings.TrimFunc(match[1], func(r rune) bool {
		// Match ECMAScript String.trim, including the byte order mark.
		return r != '\u0085' && (unicode.IsSpace(r) || r == '\uFEFF')
	})
	year, _ := strconv.Atoi(match[2])
	if title == "" || year < 1888 || year > time.Now().UTC().Year()+1 || baseName != directory {
		return Invalid, &title, &year
	}
	return Valid, &title, &year
}

// Preserve the error details consumed by the existing scan result contract.
func filesystemFailure(relative, path, operation string, err error) Failure {
	code, message := "SCAN_FILE_UNAVAILABLE", err.Error()
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case syscall.ENOENT:
			code, message = "ENOENT", "no such file or directory"
		case syscall.ENOTDIR:
			code, message = "ENOTDIR", "not a directory"
		case syscall.EACCES:
			code, message = "EACCES", "permission denied"
		case syscall.EPERM:
			code, message = "EPERM", "operation not permitted"
		case syscall.ELOOP:
			code, message = "ELOOP", "too many symbolic links encountered"
		case syscall.ENAMETOOLONG:
			code, message = "ENAMETOOLONG", "name too long"
		case syscall.EIO:
			code, message = "EIO", "i/o error"
		case syscall.EMFILE:
			code, message = "EMFILE", "too many open files"
		case syscall.ENFILE:
			code, message = "ENFILE", "file table overflow"
		}
	}
	if code != "SCAN_FILE_UNAVAILABLE" {
		message = fmt.Sprintf("%s: %s, %s '%s'", code, message, operation, path)
	}
	return Failure{RelativePath: relative, Code: code, Message: message}
}
