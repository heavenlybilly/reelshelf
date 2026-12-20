// Package fileguard содержит общие проверки безопасности для торрент-задач,
// скачанных файлов, медиатеки и операций с ними: принадлежность пути корню,
// использование файла задачами, полнота, незавершённые операции и состояние
// хранилища. Пакет не изменяет файлы и не выполняет пользовательские операции.
package fileguard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"reelshelf/server/internal/storage"
)

type RootKind string

const (
	RootDownloads RootKind = "downloads"
	RootMedia     RootKind = "media"
)

var (
	// ErrInvalidRelativePath означает пустой, абсолютный или выходящий за
	// пределы корня относительный путь, включая сегменты "." и "..".
	ErrInvalidRelativePath = errors.New("invalid relative path")
	// ErrPathOutsideRoot означает путь вне разрешённого корня, в том числе
	// после разрешения символических ссылок.
	ErrPathOutsideRoot = errors.New("path is outside configured root")
	// ErrRootNotConfigured означает отсутствие настроенного абсолютного корня.
	ErrRootNotConfigured = errors.New("root is not configured")
)

type Roots struct {
	Downloads string
	Media     string
}

func (r Roots) Path(kind RootKind) string {
	switch kind {
	case RootDownloads:
		return r.Downloads
	case RootMedia:
		return r.Media
	default:
		return ""
	}
}

func (k RootKind) Valid() bool {
	return k == RootDownloads || k == RootMedia
}

// ValidateRelativePath проверяет сохранённый путь как относительный внутри
// корня. Формат путей в SQLite — slash-separated без ведущего слеша; пустые
// сегменты, обратные слеши, NUL, "." и ".." отклоняются до любых обращений к
// файловой системе.
func ValidateRelativePath(value string) (string, error) {
	if value == "" || strings.IndexByte(value, 0) >= 0 || strings.Contains(value, "\\") {
		return "", ErrInvalidRelativePath
	}
	if filepath.IsAbs(value) || strings.HasPrefix(value, "/") {
		return "", ErrInvalidRelativePath
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return "", ErrInvalidRelativePath
		}
	}
	if !filepath.IsLocal(filepath.FromSlash(value)) {
		return "", ErrInvalidRelativePath
	}
	return value, nil
}

func canonicalRootDir(root string) (string, error) {
	if strings.TrimSpace(root) == "" || !filepath.IsAbs(root) {
		return "", ErrRootNotConfigured
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: %s is not a directory", ErrRootNotConfigured, root)
	}
	return resolved, nil
}

/*
 * ensureNoSymlink проверяет все существующие компоненты пути ниже
 * канонического корня. Отсутствующие компоненты допустимы для будущего
 * целевого файла, но существующий предок не должен быть символической
 * ссылкой: иначе проверка принадлежности корню могла бы быть обойдена
 * подменой каталога между проверкой и операцией.
 */
func ensureNoSymlink(canonicalRoot, target string) error {
	current := target
	for {
		info, err := os.Lstat(current)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return ErrPathOutsideRoot
			}
			resolved, resolveErr := filepath.EvalSymlinks(current)
			if resolveErr != nil {
				return resolveErr
			}
			if resolved != current {
				return ErrPathOutsideRoot
			}
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if current == canonicalRoot {
			return nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			return ErrPathOutsideRoot
		}
		current = parent
	}
}

// ResolvePath возвращает абсолютный путь внутри настроенного корня без
// символических ссылок. Для ещё не существующего целевого файла проверяется
// ближайший существующий предок.
func ResolvePath(root, relative string) (string, error) {
	clean, err := ValidateRelativePath(relative)
	if err != nil {
		return "", err
	}
	canonicalRoot, err := canonicalRootDir(root)
	if err != nil {
		return "", err
	}
	target := filepath.Join(canonicalRoot, filepath.FromSlash(clean))
	if !pathInside(canonicalRoot, target) {
		return "", ErrPathOutsideRoot
	}
	if err := ensureNoSymlink(canonicalRoot, target); err != nil {
		return "", err
	}
	return target, nil
}

// PathBelongsToRoot сообщает, принадлежит ли абсолютный путь корню с учётом
// нормализации и символических ссылок. Сам корень не считается файлом внутри
// корня.
func PathBelongsToRoot(root, target string) (bool, error) {
	if target == "" || !filepath.IsAbs(target) {
		return false, nil
	}
	canonicalRoot, err := canonicalRootDir(root)
	if err != nil {
		return false, err
	}
	clean := filepath.Clean(target)
	relative, err := filepath.Rel(canonicalRoot, clean)
	if err != nil || relative == "." || !filepath.IsLocal(relative) {
		return false, nil
	}
	if err := ensureNoSymlink(canonicalRoot, clean); err != nil {
		if errors.Is(err, ErrPathOutsideRoot) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func pathInside(root, target string) bool {
	relative, err := filepath.Rel(root, target)
	return err == nil && relative != "." && filepath.IsLocal(relative)
}

// CheckStorage проверяет доступность обязательного хранилища и его
// сохранённую идентичность через общий storage.Guard. Ошибка сохраняет
// исходный sentinel storage.Err* в цепочке для единой классификации.
func CheckStorage(guard *storage.Guard, kind RootKind, path string) error {
	if !kind.Valid() {
		return fmt.Errorf("%w: unknown root %q", ErrRootNotConfigured, kind)
	}
	if strings.TrimSpace(path) == "" {
		return ErrRootNotConfigured
	}
	if guard == nil {
		return nil
	}
	var err error
	if kind == RootMedia {
		err = guard.CheckMedia(path)
	} else {
		err = guard.CheckDownloads(path)
	}
	if err == nil {
		return nil
	}
	return &StorageCheckError{Root: kind, Cause: err}
}

// CheckStorageTree дополнительно отклоняет вложенные монтирования внутри
// проверяемого пути.
func CheckStorageTree(guard *storage.Guard, kind RootKind, path string) error {
	if !kind.Valid() {
		return fmt.Errorf("%w: unknown root %q", ErrRootNotConfigured, kind)
	}
	if strings.TrimSpace(path) == "" {
		return ErrRootNotConfigured
	}
	if guard == nil {
		return nil
	}
	var err error
	if kind == RootMedia {
		err = guard.CheckMediaTree(path)
	} else {
		err = guard.CheckDownloadsTree(path)
	}
	if err == nil {
		return nil
	}
	return &StorageCheckError{Root: kind, Cause: err}
}

type StorageCheckError struct {
	Root  RootKind
	Cause error
}

func (e *StorageCheckError) Error() string {
	return fmt.Sprintf("%s storage check failed: %v", e.Root, e.Cause)
}

func (e *StorageCheckError) Unwrap() error {
	return e.Cause
}

// StorageIdentity возвращает подтверждённую идентичность тома из storage.Guard.
func StorageIdentity(guard *storage.Guard, kind RootKind) string {
	if guard == nil {
		return ""
	}
	if kind == RootMedia {
		return guard.MediaIdentity()
	}
	if kind == RootDownloads {
		return guard.DownloadsIdentity()
	}
	return ""
}
