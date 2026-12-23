package fileguard

import (
	"context"
	"database/sql"
	"errors"

	"reelshelf/server/internal/storage"
)

// LoadRoots читает настроенные корни загрузок и медиатеки из app_settings.
func LoadRoots(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (Roots, error) {
	var downloads, media sql.NullString
	err := db.QueryRowContext(ctx,
		"SELECT downloads_path, media_path FROM app_settings WHERE id = 1").
		Scan(&downloads, &media)
	return Roots{Downloads: downloads.String, Media: media.String}, err
}

// ResolveConfiguredPath проверяет, что относительный путь принадлежит
// настроенному корню и не выходит за него через ".." или символическую
// ссылку. Возвращает абсолютный путь внутри канонического корня.
func ResolveConfiguredPath(ctx context.Context, db *sql.DB, kind RootKind, relative string) (string, error) {
	roots, err := LoadRoots(ctx, db)
	if err != nil {
		return "", err
	}
	root := roots.Path(kind)
	if root == "" {
		return "", ErrRootNotConfigured
	}
	return ResolvePath(root, relative)
}

// CheckConfiguredStorage проверяет настроенный корень через storage.Guard,
// включая обязательную точку монтирования и сохранённую идентичность тома.
func CheckConfiguredStorage(ctx context.Context, db *sql.DB, guard *storage.Guard, kind RootKind) (string, error) {
	roots, err := LoadRoots(ctx, db)
	if err != nil {
		return "", err
	}
	root := roots.Path(kind)
	if root == "" {
		return "", ErrRootNotConfigured
	}
	if err := CheckStorage(guard, kind, root); err != nil {
		return "", err
	}
	return root, nil
}

// IsStorageError помогает классифицировать ошибку доступности или подмены
// тома без привязки вызывающего кода к внутренней структуре storage.Guard.
func IsStorageError(err error) bool {
	return errors.Is(err, storage.ErrPathOutsideMount) ||
		errors.Is(err, storage.ErrMountIdentityMismatch) ||
		errors.Is(err, storage.ErrNotMounted) ||
		errors.Is(err, storage.ErrMountInfoUnavailable)
}
