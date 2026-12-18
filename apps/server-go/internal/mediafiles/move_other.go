//go:build !linux

package mediafiles

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

/*
 * На macOS и других Unix без переносимого renameat2 используется атомарное
 * создание жёсткой ссылки через уже открытый os.Root: link(2) завершается
 * EEXIST для занятого пути и никогда не перезаписывает его. После успешной
 * ссылки исходное имя удаляется; при ошибке удаления ссылка откатывается.
 */
func move(rootPath, source, target string) error {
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
		err = linkThenRemove(root, from, to)
		if errors.Is(err, fs.ErrExist) || errors.Is(err, syscall.EEXIST) {
			return ErrTargetExists
		}
		return err
	})
}
