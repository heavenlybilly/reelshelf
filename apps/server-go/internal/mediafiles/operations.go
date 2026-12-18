// Package mediafiles performs filesystem writes inside the media root.
package mediafiles

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const trashDirectory = ".reelshelf-trash"

// ErrTargetExists сообщает о конфликте целевого пути без перезаписи файла.
var ErrTargetExists = errors.New("target path already exists")

/*
 * Move атомарно перемещает файл внутри медиатеки и никогда не перезаписывает
 * существующий целевой путь. Конкретная реализация зависит от платформы:
 * Linux использует Renameat2 с RENAME_NOREPLACE относительно уже открытого
 * корня, остальные Unix — атомарное создание жёсткой ссылки.
 */
func Move(rootPath, source, target string) error {
	return move(rootPath, source, target)
}

func relativeToRoot(rootName, target string) (string, error) {
	path, err := filepath.Rel(rootName, target)
	if err != nil {
		return "", err
	}
	if !filepath.IsLocal(path) || path == "." {
		return "", errors.New("path is outside the media root")
	}
	return path, nil
}

func linkThenRemove(root *os.Root, from, to string) error {
	if err := root.Link(from, to); err != nil {
		return err
	}
	if err := root.Remove(from); err != nil {
		if rollbackErr := root.Remove(to); rollbackErr != nil {
			return errors.Join(err, fmt.Errorf("rollback target link: %w", rollbackErr))
		}
		return err
	}
	return nil
}

func Delete(rootPath, target string) error {
	return withRoot(rootPath, func(root *os.Root) error {
		path, err := relativePath(root, target)
		if err != nil {
			return err
		}
		if !isInTrash(path) {
			return errors.New("file is outside the trash")
		}
		trash, err := root.OpenRoot(trashDirectory)
		if err != nil {
			return err
		}
		defer trash.Close()

		name := strings.TrimPrefix(path, trashDirectory+string(filepath.Separator))
		info, err := trash.Lstat(name)
		if err != nil {
			return err
		}
		if info.IsDir() {
			return syscall.EISDIR
		}
		return trash.Remove(name)
	})
}

func RemoveEmptyDirectory(rootPath, target string) error {
	return withRoot(rootPath, func(root *os.Root) error {
		path, err := relativePath(root, target)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		info, err := root.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return syscall.ENOTDIR
		}
		err = root.Remove(path)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTEMPTY) {
			return nil
		}
		return err
	})
}

func withRoot(rootPath string, operation func(*os.Root) error) error {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return err
	}
	defer root.Close()
	return operation(root)
}

func relativePath(root *os.Root, target string) (string, error) {
	path, err := relativeToRoot(root.Name(), target)
	if err != nil {
		return "", err
	}
	if isInTrash(path) {
		info, err := root.Lstat(trashDirectory)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// A move into the trash may create it.
		case err != nil:
			return "", err
		case !info.IsDir():
			return "", errors.New("trash is not a directory")
		}
	}
	return path, nil
}

func isInTrash(path string) bool {
	return strings.HasPrefix(path, trashDirectory+string(filepath.Separator))
}
