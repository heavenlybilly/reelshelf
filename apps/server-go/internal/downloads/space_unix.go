//go:build linux || darwin

package downloads

import (
	"math"
	"syscall"
)

/*
 * Свободное место читается с фактической файловой системы каталога загрузок,
 * а не из приблизительной оценки Transmission. На Linux и macOS используется
 * statfs; значение Bavail учитывает доступное непривилегированному процессу
 * место.
 */
func filesystemFreeSpace(path string) (int64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, err
	}
	blockSize := uint64(stat.Bsize)
	if blockSize == 0 {
		return 0, nil
	}
	bytes := uint64(stat.Bavail) * blockSize
	if bytes > math.MaxInt64 {
		return math.MaxInt64, nil
	}
	return int64(bytes), nil
}
