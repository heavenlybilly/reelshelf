//go:build linux || darwin

package library

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

/*
 * Идентичность файла для журнала операций основана на паре устройство+inode,
 * которая сохраняется при rename/link и доступна после перезапуска процесса
 * на Linux и macOS. Размер и время изменения дополнительно фиксируют
 * подмену содержимого по тому же inode.
 */
func identifyFile(info os.FileInfo) (string, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", errors.New("file identity is unavailable")
	}
	return fmt.Sprintf("%d:%d:%d:%d",
		uint64(stat.Dev), uint64(stat.Ino), info.Size(), info.ModTime().UnixNano()), nil
}
