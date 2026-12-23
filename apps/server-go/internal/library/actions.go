package library

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"reelshelf/server/internal/mediafiles"
	"reelshelf/server/internal/oplock"
)

type APIError = apiError

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"status"`
}

func (e *apiError) Error() string { return e.Message }

func fileNotFound() error {
	return &apiError{"MEDIA_FILE_NOT_FOUND", "Файл не найден.", 404}
}

func trashNotFound() error {
	return &apiError{"TRASH_ITEM_NOT_FOUND", "Файл не найден в корзине.", 404}
}

type MovieInput struct {
	Title  string  `json:"originalTitle"`
	Year   int     `json:"releaseYear"`
	TMDBID *int64  `json:"tmdbId"`
	IMDbID *string `json:"imdbId"`
}

func (in *MovieInput) Normalize() error {
	in.Title = strings.TrimFunc(in.Title, func(r rune) bool {
		return r != '\u0085' && (unicode.IsSpace(r) || r == '\uFEFF')
	})
	if in.Title == "" || in.Title == "." || in.Title == ".." ||
		strings.IndexFunc(in.Title, func(r rune) bool {
			return r < 32 || r == 127 || r == '/' || r == '\\'
		}) >= 0 {
		return &apiError{"MOVIE_TITLE_INVALID", "Укажите допустимое оригинальное название фильма.", 400}
	}
	maximum := time.Now().UTC().Year() + 1
	if in.Year < 1888 || in.Year > maximum {
		return &apiError{"MOVIE_YEAR_INVALID", fmt.Sprintf("Год выпуска должен быть от 1888 до %d.", maximum), 400}
	}
	return nil
}

func (s *service) saveMovie(id int64, input MovieInput) (any, error) {
	if err := input.Normalize(); err != nil {
		return nil, err
	}
	release, err := s.acquireGuardedOperation()
	if err != nil {
		return nil, err
	}
	defer release()
	var path string
	var selectedMovie sql.NullInt64
	if err = s.db.QueryRow(`SELECT relative_path,movie_id FROM media_files WHERE id=?`, id).Scan(&path, &selectedMovie); errors.Is(err, sql.ErrNoRows) {
		return nil, fileNotFound()
	} else if err != nil {
		return nil, err
	}
	if err = s.ensureImportAvailable(path, selectedMovie.Int64); err != nil {
		return nil, err
	}
	err = s.transaction(func(tx *sql.Tx) error {
		var movie sql.NullInt64
		err := tx.QueryRow("SELECT movie_id FROM media_files WHERE id = ?", id).Scan(&movie)
		if errors.Is(err, sql.ErrNoRows) {
			return fileNotFound()
		}
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		if !movie.Valid {
			err = tx.QueryRow(`SELECT id FROM movies WHERE original_title = ? COLLATE NOCASE
				AND release_year = ?`, input.Title, input.Year).Scan(&movie.Int64)
			if errors.Is(err, sql.ErrNoRows) {
				row, err := tx.Exec(`INSERT INTO movies
					(original_title, release_year, tmdb_id, imdb_id, created_at, updated_at)
					VALUES (?, ?, ?, ?, ?, ?)`, input.Title, input.Year, input.TMDBID, input.IMDbID, now, now)
				if err != nil {
					return err
				}
				movie.Int64, err = row.LastInsertId()
				if err != nil {
					return err
				}
			} else if err != nil {
				return err
			}
		}
		status, locked := "not_requested", false
		var checked any
		if input.TMDBID != nil || input.IMDbID != nil {
			status, locked, checked = "matched", true, now
		}
		_, err = tx.Exec(`UPDATE movies SET original_title = ?, release_year = ?, tmdb_id = ?, imdb_id = ?,
			metadata_match_status = ?, metadata_match_locked = ?, metadata_checked_at = ?,
			metadata_error = NULL, updated_at = ? WHERE id = ?`,
			input.Title, input.Year, input.TMDBID, input.IMDbID, status, locked, checked, now, movie.Int64)
		if err != nil {
			return err
		}
		_, err = tx.Exec("UPDATE media_files SET movie_id = ? WHERE id = ?", movie.Int64, id)
		return err
	})
	if err != nil {
		var known *apiError
		if errors.As(err, &known) {
			return nil, err
		}
		return nil, &apiError{"MOVIE_CONFLICT", "Фильм с такими названием, годом или внешним идентификатором уже существует.", 409}
	}
	return s.readFile(id)
}

func (s *service) ensureImportAvailable(path string, movieID int64) error {
	reserved, err := oplock.ImportReserved(s.ctx, s.db, oplock.ImportReservation{MediaPath: path, MovieID: movieID})
	if err != nil {
		return err
	}
	if reserved {
		return &apiError{"MEDIA_IMPORT_INCOMPLETE", "Файл или карточка зарезервированы незавершённым импортом.", 409}
	}
	return nil
}

func (s *service) transaction(run func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := run(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type operationFile struct {
	path, original, trash, extension string
	size                             int64
	movieID                          sql.NullInt64
}

func (s *service) operationFile(id int64, trashed bool) (operationFile, error) {
	var file operationFile
	err := s.db.QueryRow(`SELECT relative_path, coalesce(original_relative_path, relative_path),
		coalesce(trash_relative_path, ''), extension, size_bytes, movie_id
		FROM media_files WHERE id = ? AND (trashed_at IS NOT NULL) = ?`, id, trashed).
		Scan(&file.path, &file.original, &file.trash, &file.extension, &file.size, &file.movieID)
	if errors.Is(err, sql.ErrNoRows) {
		if trashed {
			return file, trashNotFound()
		}
		return file, fileNotFound()
	}
	return file, err
}

func (s *service) canonicalRoot() (string, error) {
	root, err := s.mediaRoot()
	if err != nil {
		return "", err
	}
	if root == "" {
		return "", &apiError{"MEDIA_NOT_CONFIGURED", "Каталог медиатеки не настроен. Укажите путь в настройках.", 409}
	}
	if err := s.checkMediaStorage(root); err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", mapFileError(err)
	}
	return resolved, nil
}

/*
 * Ошибки файловой системы из-за нехватки места и прав должны доходить до
 * пользователя понятным кодом и сообщением, а не превращаться в общий
 * INTERNAL_ERROR. Исходная ошибка сохраняется в цепочке для журнала.
 */
func mapFileError(err error) error {
	if err == nil {
		return nil
	}
	var known *apiError
	if errors.As(err, &known) {
		return err
	}
	switch {
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return fmt.Errorf("%w: %v", &apiError{
			"MEDIA_NO_SPACE",
			"На диске медиатеки недостаточно свободного места. Освободите место и повторите операцию.",
			507,
		}, err)
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
		return fmt.Errorf("%w: %v", &apiError{
			"MEDIA_ACCESS_DENIED",
			"Недостаточно прав для изменения файлов медиатеки. Проверьте владельца, права каталога и общую группу ReelShelf и Transmission.",
			403,
		}, err)
	default:
		return err
	}
}

func inside(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	return err == nil && rel != "." && filepath.IsLocal(rel)
}

// Resolve stored paths relative to root while retaining the existing absolute path behavior.
func absolute(root, path string) string {
	name := filepath.FromSlash(path)
	if filepath.IsAbs(name) {
		return filepath.Clean(name)
	}
	return filepath.Join(root, name)
}

func inspect(root string, file operationFile) (string, os.FileInfo, error) {
	path, err := filepath.EvalSymlinks(absolute(root, file.path))
	if err != nil {
		return "", nil, mapFileError(err)
	}
	if !inside(root, path) {
		return "", nil, &apiError{"PATH_OUTSIDE_MEDIA_ROOT", "Операция выходит за пределы медиатеки.", 400}
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", nil, mapFileError(err)
	}
	if !info.Mode().IsRegular() || info.Size() != file.size {
		return "", nil, &apiError{"MEDIA_FILE_CHANGED", "Файл изменился после сканирования. Запустите сканирование повторно.", 409}
	}
	return path, info, nil
}

func exists(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, mapFileError(err)
}

type renamePreview struct {
	Conflict bool   `json:"conflict"`
	Current  string `json:"currentPath"`
	Target   string `json:"targetPath"`
}

func preview(root string, file operationFile, input MovieInput) (renamePreview, error) {
	name := fmt.Sprintf("%s (%d)", input.Title, input.Year)
	target := name + "/" + name + file.extension
	result := renamePreview{Current: file.path, Target: target}
	if file.path == target {
		return result, nil
	}
	conflict, err := exists(absolute(root, target))
	result.Conflict = conflict
	return result, err
}

func (s *service) rename(id int64, input MovieInput, previewOnly bool, operation int64) (any, error) {
	if err := input.Normalize(); err != nil {
		return nil, err
	}
	file, err := s.operationFile(id, false)
	if err != nil {
		return nil, err
	}
	root, err := s.canonicalRoot()
	if err != nil {
		return nil, err
	}
	if err := s.checkMediaStorage(root); err != nil {
		return nil, err
	}
	p, err := preview(root, file, input)
	if err != nil {
		return p, err
	}
	if err = s.ensureImportAvailable(p.Target, file.movieID.Int64); err != nil {
		var linked *apiError
		if previewOnly && errors.As(err, &linked) && linked.Code == "MEDIA_IMPORT_INCOMPLETE" {
			p.Conflict = true
			return p, nil
		}
		return nil, err
	}
	if err = s.ensureImportAvailable(file.path, 0); err != nil {
		var linked *apiError
		if previewOnly && errors.As(err, &linked) && linked.Code == "MEDIA_IMPORT_INCOMPLETE" {
			p.Conflict = true
			return p, nil
		}
		return nil, err
	}
	if previewOnly {
		return p, nil
	}
	if p.Conflict {
		return nil, &apiError{"MEDIA_FILE_CONFLICT", "Файл или каталог с итоговым именем уже существует.", 409}
	}
	source, info, err := inspect(root, file)
	if err != nil {
		return nil, err
	}
	target := absolute(root, p.Target)
	moved := p.Target != file.path
	if moved {
		if err := s.ensureMediaFileNotLinked(root, id, file, source, info); err != nil {
			return nil, err
		}
		if err := s.checkMediaStorage(source); err != nil {
			return nil, err
		}
		if err := s.checkMediaStorage(target); err != nil {
			return nil, err
		}
	}
	identity, err := identifyFile(info)
	if err != nil {
		return nil, err
	}
	if err := s.prepareFileOperation(operation, id, file.path, p.Target, identity); err != nil {
		return nil, err
	}
	if moved {
		if err := mediafiles.Move(root, source, target); err != nil {
			return nil, mapFileError(moveConflict(err))
		}
	}
	err = s.transaction(func(tx *sql.Tx) error {
		if !file.movieID.Valid {
			return &apiError{"MOVIE_NOT_FOUND", "Сначала создайте карточку фильма.", 409}
		}
		now := time.Now().UnixMilli()
		if _, err := tx.Exec(`UPDATE movies SET original_title = ?, release_year = ?, updated_at = ?
			WHERE id = ?`, input.Title, input.Year, now, file.movieID.Int64); err != nil {
			return err
		}
		mtime := info.ModTime()
		if _, err := tx.Exec(`UPDATE media_files SET relative_path = ?, display_name = ?, original_file_name = ?,
			structure_status = 'valid', modified_at = ?, last_seen_at = ? WHERE id = ? AND trashed_at IS NULL`,
			p.Target, fmt.Sprintf("%s (%d)", input.Title, input.Year), filepath.Base(target),
			float64(mtime.Unix()*1000)+float64(mtime.Nanosecond())/1e6, now, id); err != nil {
			return err
		}
		return markOperationApplied(tx, operation)
	})
	if err != nil {
		if moved {
			if storageErr := s.checkMediaStorage(target); storageErr != nil {
				return nil, partial("Файл переименован на диске, но хранилище стало недоступно и автоматический откат не выполнен. Запустите сканирование после восстановления доступа.")
			}
			if storageErr := s.checkMediaStorage(source); storageErr != nil {
				return nil, partial("Файл переименован на диске, но хранилище стало недоступно и автоматический откат не выполнен. Запустите сканирование после восстановления доступа.")
			}
			if mediafiles.Move(root, target, source) != nil {
				return nil, partial("Файл переименован на диске, но база не обновлена и автоматический откат не удался. Запустите сканирование.")
			}
		}
		var expected *apiError
		if errors.As(err, &expected) {
			return nil, err
		}
		return nil, &apiError{"MEDIA_FILE_CONFLICT", "Не удалось сохранить новое имя: фильм с такими данными уже существует.", 409}
	}
	if moved {
		if err := s.cleanParent(root, root, source); err != nil {
			return nil, mapFileError(err)
		}
	}
	return s.readFile(id)
}

func (s *service) moveToTrash(id int64, operation int64) (any, error) {
	file, err := s.operationFile(id, false)
	if err != nil {
		return nil, err
	}
	root, err := s.canonicalRoot()
	if err != nil {
		return nil, err
	}
	if err := s.checkMediaStorage(root); err != nil {
		return nil, err
	}
	source, info, err := inspect(root, file)
	if err != nil {
		return nil, err
	}
	if err := s.ensureMediaFileNotLinked(root, id, file, source, info); err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	relative := fmt.Sprintf(".reelshelf-trash/%d-%d/%s", id, now, filepath.Base(file.path))
	target := absolute(root, relative)
	if err := s.checkMediaStorage(source); err != nil {
		return nil, err
	}
	if err := s.checkMediaStorage(target); err != nil {
		return nil, err
	}
	identity, err := identifyFile(info)
	if err != nil {
		return nil, err
	}
	if err := s.prepareFileOperation(operation, id, file.path, relative, identity); err != nil {
		return nil, err
	}
	if err := mediafiles.Move(root, source, target); err != nil {
		return nil, mapFileError(moveConflict(err))
	}
	err = s.transaction(func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE media_files SET original_relative_path = relative_path,
			relative_path = ?, trash_relative_path = ?, trashed_at = ? WHERE id = ? AND trashed_at IS NULL`,
			relative, relative, now, id)
		if err != nil {
			return err
		}
		return markOperationApplied(tx, operation)
	})
	if err != nil {
		if storageErr := s.checkMediaStorage(target); storageErr != nil {
			return nil, partial("Файл перемещён в служебную корзину, но хранилище стало недоступно и автоматический откат не выполнен. Требуется ручная проверка.")
		}
		if storageErr := s.checkMediaStorage(source); storageErr != nil {
			return nil, partial("Файл перемещён в служебную корзину, но хранилище стало недоступно и автоматический откат не выполнен. Требуется ручная проверка.")
		}
		if mediafiles.Move(root, target, source) != nil {
			return nil, partial("Файл перемещён в служебную корзину, но база не обновлена. Требуется ручная проверка.")
		}
		return nil, err
	}
	if err := s.cleanParent(root, root, source); err != nil {
		return nil, mapFileError(err)
	}
	return s.trashState()
}

func (s *service) restore(id int64, operation int64) (any, error) {
	file, err := s.operationFile(id, true)
	if err != nil {
		return nil, err
	}
	if file.trash == "" {
		return nil, trashNotFound()
	}
	root, err := s.canonicalRoot()
	if err != nil {
		return nil, err
	}
	if err := s.checkMediaStorage(root); err != nil {
		return nil, err
	}
	source, target := absolute(root, file.trash), absolute(root, file.original)
	occupied, err := exists(target)
	if err != nil {
		return nil, err
	}
	if occupied {
		return nil, &apiError{"MEDIA_FILE_CONFLICT", "Исходный путь уже занят. Освободите его перед восстановлением.", 409}
	}
	if err := s.checkMediaStorage(source); err != nil {
		return nil, err
	}
	if err := s.checkMediaStorage(target); err != nil {
		return nil, err
	}
	sourceInfo, err := os.Stat(source)
	if err != nil {
		return nil, mapFileError(err)
	}
	if err := s.ensureMediaFileNotLinked(root, id, file, source, sourceInfo); err != nil {
		return nil, err
	}
	identity, err := identifyFile(sourceInfo)
	if err != nil {
		return nil, err
	}
	if err := s.prepareFileOperation(operation, id, file.trash, file.original, identity); err != nil {
		return nil, err
	}
	if err := mediafiles.Move(root, source, target); err != nil {
		return nil, mapFileError(moveConflict(err))
	}
	err = s.transaction(func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE media_files SET relative_path = original_relative_path,
			original_relative_path = NULL, trash_relative_path = NULL, trashed_at = NULL, last_seen_at = ?
			WHERE id = ? AND trashed_at IS NOT NULL`, time.Now().UnixMilli(), id)
		if err != nil {
			return err
		}
		return markOperationApplied(tx, operation)
	})
	if err != nil {
		if storageErr := s.checkMediaStorage(target); storageErr != nil {
			return nil, partial("Файл восстановлен на диске, но хранилище стало недоступно и автоматический откат не выполнен. Запустите сканирование после восстановления доступа.")
		}
		if storageErr := s.checkMediaStorage(source); storageErr != nil {
			return nil, partial("Файл восстановлен на диске, но хранилище стало недоступно и автоматический откат не выполнен. Запустите сканирование после восстановления доступа.")
		}
		if mediafiles.Move(root, target, source) != nil {
			return nil, partial("Файл восстановлен на диске, но база не обновлена. Запустите сканирование.")
		}
		return nil, err
	}
	if err := s.cleanParent(root, root, source); err != nil {
		return nil, mapFileError(err)
	}
	return s.readFile(id)
}

func (s *service) delete(id int64, operation int64) (any, error) {
	file, err := s.operationFile(id, true)
	if err != nil {
		return nil, err
	}
	if file.trash == "" {
		return nil, trashNotFound()
	}
	root, err := s.canonicalRoot()
	if err != nil {
		return nil, err
	}
	if err := s.checkMediaStorage(root); err != nil {
		return nil, err
	}
	target, boundary := absolute(root, file.trash), filepath.Join(root, ".reelshelf-trash")
	if !inside(boundary, target) {
		return nil, &apiError{"PATH_OUTSIDE_TRASH", "Удаляемый файл находится за пределами корзины.", 400}
	}
	if err := s.checkMediaStorage(target); err != nil {
		return nil, err
	}
	targetInfo, err := os.Stat(target)
	if err != nil {
		return nil, mapFileError(err)
	}
	if err := s.ensureMediaFileNotLinked(root, id, file, target, targetInfo); err != nil {
		return nil, err
	}
	identity, err := identifyFile(targetInfo)
	if err != nil {
		return nil, err
	}
	if err := s.prepareFileOperation(operation, id, file.trash, "", identity); err != nil {
		return nil, err
	}
	if err := mediafiles.Delete(root, target); err != nil {
		return nil, mapFileError(err)
	}
	err = s.transaction(func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM media_files WHERE id = ?", id); err != nil {
			return err
		}
		return markOperationApplied(tx, operation)
	})
	if err != nil {
		return nil, partial("Файл удалён с диска, но запись осталась в базе. Запустите сканирование.")
	}
	if err := s.cleanParent(root, boundary, target); err != nil {
		return nil, mapFileError(err)
	}
	return map[string]bool{"deleted": true}, nil
}

func (s *service) prepareFileOperation(operation, mediaID int64, source, target, identity string) error {
	if operation <= 0 {
		return nil
	}
	_, err := s.db.Exec(`UPDATE operation_history SET media_file_id = ?, source_path = ?,
		target_path = ?, file_identity = ?, phase = 'prepared' WHERE id = ?`,
		mediaID, filepath.ToSlash(source), filepath.ToSlash(target), identity, operation)
	return err
}

func markOperationApplied(tx *sql.Tx, operation int64) error {
	if operation <= 0 {
		return nil
	}
	_, err := tx.Exec("UPDATE operation_history SET phase = 'db_applied' WHERE id = ?", operation)
	return err
}

func (s *service) cleanParent(root, boundary, file string) error {
	parent := filepath.Dir(file)
	if inside(boundary, parent) {
		if err := s.checkMediaStorage(parent); err != nil {
			return err
		}
		return mapFileError(mediafiles.RemoveEmptyDirectory(root, parent))
	}
	return nil
}

func moveConflict(err error) error {
	if errors.Is(err, mediafiles.ErrTargetExists) {
		return &apiError{"MEDIA_FILE_CONFLICT", "Файл или каталог с итоговым именем уже существует.", 409}
	}
	return err
}

func partial(message string) error {
	return &apiError{"OPERATION_PARTIAL", message, 500}
}

func (s *service) withHistory(kind, title string, id int64, run func(operation int64) (any, error)) (any, error) {
	operation, err := beginOperation(s.db, kind, title, strconv.FormatInt(id, 10))
	if err != nil {
		return nil, err
	}
	result, err := run(operation)
	var expected *apiError
	switch {
	case err == nil:
		s.finishOperation(operation, "completed", nil)
	case errors.As(err, &expected) && expected.Code == "OPERATION_PARTIAL":
		s.finishOperation(operation, "partial", expected.Message)
	case expected != nil:
		s.finishOperation(operation, "error", expected.Message)
	default:
		s.finishOperation(operation, "error", "Операция не выполнена.")
	}
	return result, err
}
