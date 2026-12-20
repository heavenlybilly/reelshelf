//go:build !linux && !darwin

package downloadedfiles

import (
	"context"
	"os"
)

/*
 * На платформах вне целевых Linux и macOS новый scanner не поддерживается.
 * Явный отказ не выполняет обход, не читает файлы и не изменяет индекс.
 * Платформенные заглушки нужны только для сборки общего кода пакета.
 */
func scanningSupported() bool { return false }

func openRootDirectory(string) (*os.File, error) {
	return nil, errScanUnsupported
}

func verifyRootPath(string, string, os.FileInfo) error {
	return errScanUnsupported
}

func verifyFileWithinRoot(*os.File, verifyTarget) error {
	return errScanUnsupported
}

func walkDownloads(context.Context, string, walkOptions) (walkResult, error) {
	return walkResult{}, errScanUnsupported
}
