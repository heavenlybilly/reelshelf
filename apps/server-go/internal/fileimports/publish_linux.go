//go:build linux

package fileimports

import "golang.org/x/sys/unix"

func publishCopy(dir int, temporary, target string) error {
	return unix.Renameat2(dir, temporary, dir, target, unix.RENAME_NOREPLACE)
}
