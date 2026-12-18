//go:build !linux && !darwin

package downloads

import "errors"

func filesystemFreeSpace(string) (int64, error) {
	return 0, errors.New("filesystem free space is not supported on this platform")
}
