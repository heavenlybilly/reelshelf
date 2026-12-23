package downloadedfiles

import (
	"context"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	"reelshelf/server/internal/fileguard"
	"reelshelf/server/internal/mediascan"
)

// ImportSource is a verified, read-only snapshot of a downloaded video. The
// importer must acquire the common gate and repeat this check before moving it.
type ImportSource struct {
	ID           int64           `json:"id"`
	RelativePath string          `json:"relativePath"`
	SizeBytes    int64           `json:"sizeBytes"`
	Version      int             `json:"version"`
	FileIdentity string          `json:"fileIdentity"`
	RootIdentity string          `json:"rootIdentity"`
	Completeness string          `json:"completeness"`
	Comment      *string         `json:"comment"`
	RootPath     string          `json:"-"`
	Roots        fileguard.Roots `json:"-"`
}

// InspectImportSource deliberately uses the same physical and ownership checks
// as the downloaded-file operations, with stricter video/completeness rules.
func (s *Service) InspectImportSource(ctx context.Context, id int64) (ImportSource, error) {
	return s.InspectImportSourceForOperation(ctx, id, 0, 0)
}

func (s *Service) InspectImportSourceForOperation(ctx context.Context, id, importID, historyID int64) (ImportSource, error) {
	row, err := s.loadOperationFile(ctx, id)
	if err != nil {
		return ImportSource{}, err
	}
	if row.trashed() {
		return ImportSource{}, apiError("DOWNLOADED_FILE_TRASHED", "Файл находится в корзине.", 409)
	}
	if row.availability != "present" {
		return ImportSource{}, availabilityOperationError(row.availability)
	}
	relative, err := validateDownloadedUserPath(row.relativePath)
	if err != nil {
		return ImportSource{}, err
	}
	if row.completeness == "known_partial" || strings.HasSuffix(strings.ToLower(relative), ".part") {
		return ImportSource{}, apiError("DOWNLOADED_FILE_INCOMPLETE", "Неполный файл нельзя импортировать.", 409)
	}
	if row.fileType != "video" || !mediascan.IsVideoFile(path.Base(relative)) || row.sizeBytes <= 0 {
		return ImportSource{}, apiError("IMPORT_VIDEO_REQUIRED", "Для импорта выберите непустой видеофайл.", 409)
	}
	if row.completeness != "confirmed_complete" && row.completeness != "unverified" {
		return ImportSource{}, apiError("DOWNLOADED_FILE_INCOMPLETE", "Полнота файла неизвестна.", 409)
	}
	op, err := s.operationContext(ctx)
	if err != nil {
		return ImportSource{}, err
	}
	if row.rootIdentity != "" && row.rootIdentity != op.indexRootIdentity && row.rootIdentity != op.rootIdentity {
		return ImportSource{}, apiError("DOWNLOADS_STORAGE_MISMATCH", "Корень загрузок изменился.", 503)
	}
	absolute, _, identity, err := s.inspectOperationSource(op.canonicalRoot, relative, row)
	if err != nil {
		return ImportSource{}, err
	}
	if syscall.Access(absolute, 4) != nil || syscall.Access(filepath.Dir(absolute), 3) != nil {
		return ImportSource{}, apiError("IMPORT_SOURCE_ACCESS_DENIED", "Недостаточно прав для чтения и переноса исходного файла.", 403)
	}
	reader := fileguard.NewUsageReader(ctx, s.DB, s.source, op.roots)
	reader.ExcludeImportIntent(importID, historyID)
	if err = s.checkOperationUsage(reader, row, relative, identity, false, 0); err != nil {
		return ImportSource{}, err
	}
	result := ImportSource{ID: row.id, RelativePath: relative, SizeBytes: row.sizeBytes, Version: row.version, FileIdentity: identity, RootIdentity: op.rootIdentity, Completeness: row.completeness, RootPath: op.canonicalRoot, Roots: op.roots}
	if row.comment.Valid {
		value := row.comment.String
		result.Comment = &value
	}
	return result, nil
}
