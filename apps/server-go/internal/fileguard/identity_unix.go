//go:build linux || darwin

package fileguard

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// FileIdentity фиксирует устройство, inode, размер и время изменения файла.
// Формат совпадает с идентичностью в журнале библиотечных операций, поэтому
// сохранённые значения можно сравнивать между модулями.
func FileIdentity(info os.FileInfo) (string, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", errors.New("file identity is unavailable")
	}
	return fmt.Sprintf("%d:%d:%d:%d",
		uint64(stat.Dev), uint64(stat.Ino), info.Size(), info.ModTime().UnixNano()), nil
}

// physicalIdentityKey возвращает dev:ino для индексации физических связей
// внутри одного read-only снимка. Он равен критерию os.SameFile на Unix.
func physicalIdentityKey(info os.FileInfo) string {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%d:%d", uint64(stat.Dev), uint64(stat.Ino))
}

// SinglePhysicalLink rejects deletion of files with additional hard links.
func SinglePhysicalLink(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}
