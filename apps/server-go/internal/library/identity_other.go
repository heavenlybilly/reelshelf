//go:build !linux && !darwin

package library

import (
	"fmt"
	"os"
)

// На платформах без Stat_t используется комбинация размера и времени
// изменения; она не заменяет устройство+inode, но сохраняет строгую проверку
// относительно прежней логики только по размеру.
func identifyFile(info os.FileInfo) (string, error) {
	return fmt.Sprintf("fallback:%d:%d", info.Size(), info.ModTime().UnixNano()), nil
}
