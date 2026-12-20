package fileguard

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const OwnerMarker = ".reelshelf-download"

/*
 * ReadOwnerMarker читает маркер владения каталогом загрузки. Он не создаёт и
 * не изменяет маркер, не объявляет каталог своим и проверяет путь через
 * ResolvePath, чтобы символическая ссылка не перенаправила чтение за корень.
 */
func ReadOwnerMarker(downloadsRoot, relativeDir string) (string, bool, error) {
	if relativeDir == "" || relativeDir == "." {
		return "", false, nil
	}
	clean, err := ValidateRelativePath(relativeDir)
	if err != nil {
		return "", false, err
	}
	directory, err := ResolvePath(downloadsRoot, clean)
	if err != nil {
		return "", false, err
	}
	marker := filepath.Join(directory, OwnerMarker)
	info, err := os.Lstat(marker)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", false, os.ErrInvalid
	}
	data, err := os.ReadFile(marker)
	if err != nil {
		return "", false, err
	}
	hash := strings.TrimSpace(string(data))
	if hash == "" {
		return "", false, os.ErrInvalid
	}
	return hash, true, nil
}
