// Package mediafiles performs filesystem writes inside the media root.
package mediafiles

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const trashDirectory = ".reelshelf-trash"

func Move(rootPath, source, target string) error {
	return withRoot(rootPath, func(root *os.Root) error {
		from, err := relativePath(root, source)
		if err != nil {
			return err
		}
		to, err := relativePath(root, target)
		if err != nil {
			return err
		}
		if err := root.MkdirAll(filepath.Dir(to), 0777); err != nil {
			return err
		}
		return root.Rename(from, to)
	})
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
	path, err := filepath.Rel(root.Name(), target)
	if err != nil {
		return "", err
	}
	if !filepath.IsLocal(path) || path == "." {
		return "", errors.New("path is outside the media root")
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
