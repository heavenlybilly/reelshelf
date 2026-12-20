//go:build darwin

package downloadedfiles

import (
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

func statInfoFromUnix(stat *unix.Stat_t) statInfo {
	mode := uint32(stat.Mode) & uint32(unix.S_IFMT)
	modified := time.Unix(stat.Mtim.Sec, stat.Mtim.Nsec)
	dev := uint64(stat.Dev)
	ino := uint64(stat.Ino)
	return statInfo{
		identity:   fmt.Sprintf("%d:%d:%d:%d", dev, ino, stat.Size, modified.UnixNano()),
		size:       stat.Size,
		modifiedAt: modified.UnixMilli(),
		dir:        mode == uint32(unix.S_IFDIR),
		regular:    mode == uint32(unix.S_IFREG),
		symlink:    mode == uint32(unix.S_IFLNK),
	}
}
