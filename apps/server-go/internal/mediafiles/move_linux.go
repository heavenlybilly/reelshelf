//go:build linux

package mediafiles

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

/*
 * Корень медиатеки открывается ровно один раз. Все последующие операции
 * выполняются относительно его дескриптора через openat с O_NOFOLLOW, поэтому
 * подмена корня или промежуточного каталога символической ссылкой невозможна.
 * Renameat2 с RENAME_NOREPLACE атомарно запрещает перезапись target.
 */
func move(rootPath, source, target string) error {
	rootFD, err := unix.Open(rootPath, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return &os.PathError{Op: "open", Path: rootPath, Err: err}
	}
	defer unix.Close(rootFD)
	from, err := relativeToRoot(rootPath, source)
	if err != nil {
		return err
	}
	to, err := relativeToRoot(rootPath, target)
	if err != nil {
		return err
	}
	if err := validateTrashAt(rootFD, from); err != nil {
		return err
	}
	if err := validateTrashAt(rootFD, to); err != nil {
		return err
	}
	if err := mkdirAllAt(rootFD, filepath.Dir(to)); err != nil {
		return err
	}
	err = renameNoReplaceAt(rootFD, from, to)
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOTSUP) {
		// Файловая система не поддерживает RENAME_NOREPLACE: link(2) также
		// атомарно отказывает при существующем target и не перезаписывает его.
		err = linkThenRemoveAt(rootFD, from, to)
	}
	if errors.Is(err, fs.ErrExist) || errors.Is(err, syscall.EEXIST) {
		return ErrTargetExists
	}
	return err
}

func validateTrashAt(rootFD int, path string) error {
	if !isInTrash(path) {
		return nil
	}
	fd, err := unix.Openat(rootFD, trashDirectory, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	switch {
	case err == nil:
		unix.Close(fd)
		return nil
	case errors.Is(err, unix.ENOENT):
		return nil
	default:
		return fmt.Errorf("trash is not a directory: %w", err)
	}
}

func mkdirAllAt(rootFD int, rel string) error {
	if rel == "." || rel == "" {
		return nil
	}
	current, err := unix.Dup(rootFD)
	if err != nil {
		return &os.PathError{Op: "dup", Path: ".", Err: err}
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		if err := unix.Mkdirat(current, part, 0777); err != nil && !errors.Is(err, unix.EEXIST) {
			unix.Close(current)
			return &os.PathError{Op: "mkdir", Path: part, Err: err}
		}
		next, err := unix.Openat(current, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		unix.Close(current)
		if err != nil {
			return &os.PathError{Op: "open", Path: part, Err: err}
		}
		current = next
	}
	unix.Close(current)
	return nil
}

func openParentAt(rootFD int, rel string) (int, string, error) {
	dir := filepath.Dir(rel)
	base := filepath.Base(rel)
	current, err := unix.Dup(rootFD)
	if err != nil {
		return -1, "", &os.PathError{Op: "dup", Path: ".", Err: err}
	}
	if dir == "." || dir == "" {
		return current, base, nil
	}
	for _, part := range strings.Split(dir, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		next, err := unix.Openat(current, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		unix.Close(current)
		if err != nil {
			return -1, "", &os.PathError{Op: "open", Path: part, Err: err}
		}
		current = next
	}
	return current, base, nil
}

func renameNoReplaceAt(rootFD int, from, to string) error {
	fromDir, fromBase, err := openParentAt(rootFD, from)
	if err != nil {
		return err
	}
	defer unix.Close(fromDir)
	toDir, toBase, err := openParentAt(rootFD, to)
	if err != nil {
		return err
	}
	defer unix.Close(toDir)
	if err := unix.Renameat2(fromDir, fromBase, toDir, toBase, unix.RENAME_NOREPLACE); err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}

func linkThenRemoveAt(rootFD int, from, to string) error {
	fromDir, fromBase, err := openParentAt(rootFD, from)
	if err != nil {
		return err
	}
	defer unix.Close(fromDir)
	toDir, toBase, err := openParentAt(rootFD, to)
	if err != nil {
		return err
	}
	defer unix.Close(toDir)
	if err := unix.Linkat(fromDir, fromBase, toDir, toBase, 0); err != nil {
		return &os.LinkError{Op: "link", Old: from, New: to, Err: err}
	}
	if err := unix.Unlinkat(fromDir, fromBase, 0); err != nil {
		if rollbackErr := unix.Unlinkat(toDir, toBase, 0); rollbackErr != nil {
			return errors.Join(
				&os.LinkError{Op: "unlink", Old: from, Err: err},
				fmt.Errorf("rollback target link: %w", &os.LinkError{Op: "unlink", Old: to, Err: rollbackErr}),
			)
		}
		return &os.LinkError{Op: "unlink", Old: from, Err: err}
	}
	return nil
}
