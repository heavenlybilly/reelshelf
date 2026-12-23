// Package fileimports prepares independent imports from the downloaded-file
// index. Physical transfer and durable execution are separate stages.
package fileimports

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"reelshelf/server/internal/downloadedfiles"
	"reelshelf/server/internal/fileguard"
	"reelshelf/server/internal/oplock"
	"reelshelf/server/internal/storage"
)

type Error struct {
	Code    string
	Message string
	Status  int
}

func (e *Error) Error() string                        { return e.Message }
func apiError(code, message string, status int) error { return &Error{code, message, status} }

type Source interface {
	CleanupImportedParents(downloadedfiles.ImportSource, int64) error
	InspectImportSourceForOperation(context.Context, int64, int64, int64) (downloadedfiles.ImportSource, error)
}
type Service struct {
	DB      *sql.DB
	Source  Source
	RPC     fileguard.TorrentSource
	Storage *storage.Guard
	Gate    *oplock.Gate
	TMDB    func(context.Context, int64) (Movie, error)
}

type Preview struct {
	Source                           downloadedfiles.ImportSource `json:"source"`
	Movie                            Movie                        `json:"movie"`
	MovieAction                      string                       `json:"movieAction"`
	SelectedTMDB                     *Movie                       `json:"selectedTmdb"`
	TargetPath                       string                       `json:"targetPath"`
	TargetRootIdentity               string                       `json:"targetRootIdentity"`
	RequiresCompletenessConfirmation bool                         `json:"requiresCompletenessConfirmation"`
	Token                            string                       `json:"token"`
}

// Preview is read-only. The gate covers the final local checks, but no gate
// is held during external metadata fetches. No movie or import row is created.
func (s *Service) Preview(ctx context.Context, id int64, choice MovieSelection) (Preview, error) {
	proposed, err := s.candidateMovie(ctx, choice)
	if err != nil {
		return Preview{}, err
	}
	release, err := s.Gate.Acquire(ctx)
	if err != nil {
		return Preview{}, err
	}
	defer release()
	return s.prepareLocked(ctx, id, choice, proposed)
}

func (s *Service) prepareLocked(ctx context.Context, id int64, choice MovieSelection, proposed Movie) (Preview, error) {
	return s.prepareIntentLocked(ctx, id, choice, proposed, 0, 0)
}

func (s *Service) prepareIntentLocked(ctx context.Context, id int64, choice MovieSelection, proposed Movie, importID, historyID int64) (Preview, error) {
	if s.Source == nil {
		return Preview{}, apiError("IMPORT_UNAVAILABLE", "Индекс скачанных файлов недоступен.", 503)
	}
	source, err := s.Source.InspectImportSourceForOperation(ctx, id, importID, historyID)
	if err != nil {
		return Preview{}, err
	}
	movie, err := s.resolveMovie(ctx, choice, proposed)
	if err != nil {
		return Preview{}, err
	}
	media, identity, err := s.mediaRoot(source.Roots.Media)
	if err != nil {
		return Preview{}, err
	}
	if pathsOverlap(source.RootPath, media) {
		return Preview{}, apiError("STORAGE_PATHS_OVERLAP", "Каталоги загрузок и медиатеки должны быть раздельными.", 409)
	}
	relative, err := canonicalTarget(movie, source.RelativePath)
	if err != nil {
		return Preview{}, err
	}
	if err = s.checkTarget(ctx, source.Roots, media, relative, importID, historyID); err != nil {
		return Preview{}, err
	}
	action := "create"
	if movie.ID != nil {
		action = "link"
	}
	view := Preview{Source: source, Movie: movie, MovieAction: action, TargetPath: relative, TargetRootIdentity: identity, RequiresCompletenessConfirmation: source.Completeness != "confirmed_complete"}
	if choice.Mode == "tmdb" {
		view.SelectedTMDB = &proposed
	}
	// The token binds the verified source version/identity, card snapshot and
	// destination. It is not an authorization credential: execution must repeat
	// the same checks and compare the resulting preview before any mutation.
	raw, err := json.Marshal(view)
	if err != nil {
		return Preview{}, err
	}
	sum := sha256.Sum256(raw)
	view.Token = hex.EncodeToString(sum[:])
	return view, nil
}

func pathsOverlap(a, b string) bool {
	contains := func(root, target string) bool {
		relative, err := filepath.Rel(root, target)
		return err == nil && (relative == "." || filepath.IsLocal(relative))
	}
	return contains(a, b) || contains(b, a)
}

func (s *Service) mediaRoot(configured string) (string, string, error) {
	if strings.TrimSpace(configured) == "" || !filepath.IsAbs(configured) {
		return "", "", apiError("MEDIA_NOT_CONFIGURED", "Каталог медиатеки не настроен.", 409)
	}
	if err := fileguard.CheckStorageTree(s.Storage, fileguard.RootMedia, configured); err != nil {
		return "", "", mediaStorageError(err)
	}
	root, err := filepath.EvalSymlinks(configured)
	if err != nil {
		return "", "", mediaStorageError(err)
	}
	if filepath.Dir(root) == root {
		return "", "", apiError("MEDIA_PATH_UNSAFE", "Корень файловой системы нельзя использовать как медиатеку.", 409)
	}
	identity, err := fileguard.RootIdentity(s.Storage, fileguard.RootMedia, root)
	if err != nil {
		return "", "", mediaStorageError(err)
	}
	return root, identity, nil
}

func mediaStorageError(err error) error {
	if errors.Is(err, storage.ErrMountIdentityMismatch) {
		return apiError("MEDIA_STORAGE_MISMATCH", "Подключено другое хранилище медиатеки.", 503)
	}
	if errors.Is(err, storage.ErrPathOutsideMount) {
		return apiError("MEDIA_PATH_OUTSIDE_MOUNT", "Каталог медиатеки расположен вне обязательной точки монтирования.", 409)
	}
	return apiError("MEDIA_STORAGE_UNAVAILABLE", "Хранилище медиатеки недоступно.", 503)
}

func canonicalTarget(movie Movie, source string) (string, error) {
	name := fmt.Sprintf("%s (%d)", movie.OriginalTitle, movie.ReleaseYear)
	extension := strings.ToLower(filepath.Ext(source))
	fileName := name + extension
	if len(name) > 255 || len(fileName) > 255 || extension == "" {
		return "", apiError("IMPORT_TARGET_INVALID", "Каноническое имя фильма слишком длинное или не имеет расширения.", 400)
	}
	relative := filepath.ToSlash(filepath.Join(name, fileName))
	if _, err := fileguard.ValidateRelativePath(relative); err != nil {
		return "", apiError("IMPORT_TARGET_INVALID", "Некорректный путь назначения.", 400)
	}
	return relative, nil
}

func (s *Service) checkTarget(ctx context.Context, roots fileguard.Roots, media, relative string, importID, historyID int64) error {
	target, err := fileguard.ResolvePath(media, relative)
	if err != nil {
		return apiError("IMPORT_TARGET_UNSAFE", "Целевой путь выходит за пределы медиатеки или проходит через символическую ссылку.", 409)
	}
	if _, err = os.Lstat(target); err == nil {
		return apiError("IMPORT_TARGET_CONFLICT", "Файл или каталог назначения уже существует.", 409)
	} else if !errors.Is(err, os.ErrNotExist) {
		return apiError("IMPORT_TARGET_UNAVAILABLE", "Не удалось проверить целевой путь.", 409)
	}
	var existing int64
	err = s.DB.QueryRowContext(ctx, `SELECT id FROM media_files WHERE relative_path=? COLLATE NOCASE OR (trashed_at IS NOT NULL AND original_relative_path=? COLLATE NOCASE) LIMIT 1`, relative, relative).Scan(&existing)
	if err == nil {
		return apiError("IMPORT_TARGET_CONFLICT", "Целевой путь уже связан с файлом медиатеки или корзины.", 409)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	err = s.DB.QueryRowContext(ctx, `SELECT id FROM file_imports WHERE id<>? AND target_relative_path=? COLLATE NOCASE AND state IN ('queued','running','partial','recovery_required') LIMIT 1`, importID, relative).Scan(&existing)
	if err == nil {
		return apiError("IMPORT_TARGET_RESERVED", "Целевой путь зарезервирован другим импортом.", 409)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	// Validate the nearest existing parent without creating a test file.
	parent := filepath.Dir(target)
	info, err := os.Lstat(parent)
	if errors.Is(err, os.ErrNotExist) {
		parent = media
		info, err = os.Lstat(parent)
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return apiError("IMPORT_TARGET_CONFLICT", "Родительский каталог назначения недоступен.", 409)
	}
	if err = fileguard.CheckStorage(s.Storage, fileguard.RootMedia, parent); err != nil {
		return mediaStorageError(err)
	}
	if err = syscall.Access(parent, 3); err != nil {
		return apiError("MEDIA_ACCESS_DENIED", "Недостаточно прав для записи в каталог назначения.", 403)
	}
	if s.RPC == nil {
		return apiError("IMPORT_USAGE_UNKNOWN", "Не удалось подтвердить независимость назначения от торрент-задач.", 409)
	}
	reader := fileguard.NewUsageReader(ctx, s.DB, s.RPC, roots)
	reader.ExcludeImportIntent(importID, historyID)
	usage, err := reader.InspectOperationPath(fileguard.Target{Root: fileguard.RootMedia, RelativePath: relative}, true, 0)
	if err != nil {
		return apiError("IMPORT_TARGET_UNAVAILABLE", "Не удалось проверить использование назначения.", 409)
	}
	if !usage.Free() {
		return apiError("IMPORT_TARGET_RESERVED", "Целевой путь используется другой задачей или операцией либо его доступность не подтверждена.", 409)
	}
	return nil
}
