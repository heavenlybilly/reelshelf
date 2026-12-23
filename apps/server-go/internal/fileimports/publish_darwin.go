//go:build darwin

package fileimports

import "golang.org/x/sys/unix"

func publishCopy(dir int, temporary, target string) error {
	return unix.RenameatxNp(dir, temporary, dir, target, unix.RENAME_EXCL)
}
