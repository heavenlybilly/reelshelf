//go:build !linux

package storage

func readMountInfo() ([]MountEntry, error) {
	return nil, ErrMountInfoUnavailable
}
