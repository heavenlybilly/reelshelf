//go:build !linux && !darwin

package fileguard

import (
	"fmt"
	"os"
)

// FileIdentity на платформах без Stat_t использует размер и время изменения.
func FileIdentity(info os.FileInfo) (string, error) {
	return fmt.Sprintf("fallback:%d:%d", info.Size(), info.ModTime().UnixNano()), nil
}
