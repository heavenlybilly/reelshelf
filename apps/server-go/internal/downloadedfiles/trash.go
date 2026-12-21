package downloadedfiles

import (
	"context"
	"database/sql"
	"os"
	"path"
	"path/filepath"
	"strings"

	"reelshelf/server/internal/fileguard"
)

/*
 * Trash возвращает записи корзины скачанных файлов. Содержимое корзины не
 * смешивается с основной выдачей: сканер пропускает служебный каталог, а
 * trashed-записи сохраняются с исходным и текущим путём.
 */
func (s *Service) Trash(ctx context.Context) (TrashState, error) {
	roots, err := fileguard.LoadRoots(ctx, s.DB)
	if err != nil {
		return TrashState{}, err
	}
	root := strings.TrimSpace(roots.Downloads)
	storageOK := root != "" && s.storageAvailable(root)
	canonical := ""
	if storageOK {
		resolved, resolveErr := filepath.EvalSymlinks(root)
		if resolveErr != nil {
			storageOK = false
		} else {
			canonical = resolved
		}
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, relative_path,
		coalesce(original_relative_path, relative_path), coalesce(trash_relative_path, relative_path),
		file_type, size_bytes, download_comment, completeness_state, trashed_at, version
		FROM downloaded_files WHERE trashed_at IS NOT NULL
		ORDER BY trashed_at DESC, id DESC`)
	if err != nil {
		return TrashState{}, err
	}
	defer rows.Close()
	files := []TrashEntryView{}
	for rows.Next() {
		var entry TrashEntryView
		var currentPath string
		var comment sql.NullString
		var trashedAt int64
		if err := rows.Scan(&entry.ID, &currentPath, &entry.OriginalRelativePath,
			&entry.TrashRelativePath, &entry.FileType, &entry.SizeBytes, &comment,
			&entry.Completeness, &trashedAt, &entry.Version); err != nil {
			return TrashState{}, err
		}
		entry.Name = path.Base(entry.OriginalRelativePath)
		entry.Extension = fileExtension(entry.Name)
		if comment.Valid {
			value := comment.String
			entry.Comment = &value
		}
		entry.TrashedAt = formatMillis(trashedAt)
		switch {
		case !storageOK:
			entry.Availability = "storage_unavailable"
		case trashFilePresent(canonical, entry.TrashRelativePath):
			entry.Availability = "trashed"
		default:
			entry.Availability = "missing"
		}
		files = append(files, entry)
	}
	return TrashState{Files: files}, rows.Err()
}

func trashFilePresent(root, relative string) bool {
	if !insideTrashDirectory(relative) {
		return false
	}
	clean, err := fileguard.ValidateRelativePath(relative)
	if err != nil {
		return false
	}
	absolute, err := fileguard.ResolvePath(root, clean)
	if err != nil {
		return false
	}
	info, err := os.Lstat(absolute)
	return err == nil && info.Mode()&os.ModeSymlink == 0 && info.Mode().IsRegular()
}
