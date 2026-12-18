package downloads

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Service struct {
	DB     *sql.DB
	Client *Client
	Scan   func() error

	viewMu     sync.Mutex
	lastView   *State
	staleSince any
}

type directories struct {
	downloads string
	media     string
}

func (s *Service) paths() (directories, error) {
	var downloads, media sql.NullString
	err := s.DB.QueryRow("SELECT downloads_path, media_path FROM app_settings WHERE id = 1").Scan(&downloads, &media)
	return directories{downloads.String, media.String}, err
}

type job struct {
	hash   string
	status string
	title  string
	year   int
	index  int
	name   string
	size   int64
}

func (s *Service) loadJob(hash string) (job, error) {
	var value job
	err := s.DB.QueryRow(`SELECT j.hash, j.status, j.original_title, j.release_year,
		j.selected_file_index, j.selected_file_name, f.size_bytes FROM download_jobs j
		JOIN download_job_files f ON j.hash = f.download_hash AND j.selected_file_index = f.file_index
		WHERE j.hash = ?`, hash).Scan(&value.hash, &value.status, &value.title, &value.year, &value.index, &value.name, &value.size)
	return value, err
}

func (s *Service) Import(ctx context.Context, hash string, seed bool) error {
	job, err := s.loadJob(hash)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && job.status != "ready" && job.status != "error" && job.status != "seeding") {
		return notReady()
	}
	if err != nil {
		return err
	}
	paths, err := s.paths()
	if err != nil {
		return err
	}
	if paths.media == "" || paths.downloads == "" {
		return &Error{"DOWNLOAD_PATHS_NOT_CONFIGURED", "Каталоги загрузок и медиатеки должны быть настроены.", 409}
	}
	state, err := s.Client.ReadState(ctx, paths.downloads, true)
	if err != nil {
		return err
	}
	var torrent Object
	for _, row := range state.Torrents {
		if text(row, "hash") == hash {
			torrent = row
			break
		}
	}
	if torrent == nil {
		return &Error{"TORRENT_NOT_FOUND", "Задача не найдена в Transmission.", 404}
	}
	files, err := s.Client.ReadFiles(ctx, hash)
	if err != nil {
		return err
	}
	file, found := selectedFile(files, job.index)
	if !found || file.Size != job.size || !completeFile(file) || count(torrent, "leftUntilDoneBytes") > 0 {
		return fileUnavailable()
	}
	paths, err = canonicalDirectories(paths)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("%s (%d)", job.title, job.year)
	if !localFileName(name) {
		return &Error{"DOWNLOAD_TARGET_UNSAFE", "Некорректный путь к фильму.", 409}
	}
	relative := filepath.Join(name, name+fileExtension(file.Name))
	moved, err := checkImportTarget(paths.media, relative, job, file, text(torrent, "savePath"))
	if err != nil {
		return err
	}
	operation, err := s.beginImport(job, name, seed)
	if err != nil {
		return err
	}
	importError := s.runImport(ctx, job, paths, name, relative, moved, seed)
	return s.recordImportResult(hash, operation, importError)
}

func canonicalDirectories(paths directories) (directories, error) {
	var err error
	paths.downloads, err = filepath.EvalSymlinks(paths.downloads)
	if err != nil {
		return directories{}, err
	}
	paths.media, err = filepath.EvalSymlinks(paths.media)
	if err != nil {
		return directories{}, err
	}
	if intersects(paths.downloads, paths.media) {
		return directories{}, &Error{"DOWNLOAD_PATHS_OVERLAP", "Для импорта каталоги загрузок и медиатеки должны быть раздельными.", 409}
	}
	return paths, nil
}

func checkImportTarget(mediaRoot, relative string, job job, file File, savePath string) (bool, error) {
	target := filepath.Join(mediaRoot, relative)
	entry, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if job.status != "error" {
		return false, targetConflict()
	}
	if nestedFile(file, job.name) {
		root, err := os.OpenRoot(mediaRoot)
		if err != nil {
			return false, err
		}
		defer root.Close()
		stage, err := stagePath(root, job.hash, false)
		if err != nil {
			return false, err
		}
		if stage != "" && filepath.Join(mediaRoot, stage) == savePath {
			return false, nil
		}
	}
	if entry.Mode().IsRegular() && !nestedFile(file, job.name) && entry.Size() == job.size &&
		filepath.IsLocal(filepath.FromSlash(file.Name)) && filepath.Join(savePath, filepath.FromSlash(file.Name)) == target {
		canonical, err := filepath.EvalSymlinks(target)
		if err != nil {
			return false, err
		}
		if canonical == target {
			return true, nil
		}
	}
	return false, targetConflict()
}

func (s *Service) beginImport(job job, name string, seed bool) (int64, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	result, err := tx.Exec(`UPDATE download_jobs SET attempt_count = attempt_count + 1,
		error_message = NULL, next_attempt_at = NULL, status = 'importing', import_keep_seeding = ?, updated_at = ?
		WHERE hash = ? AND status = ?`, seed, now, job.hash, job.status)
	if err != nil {
		return 0, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if changed != 1 {
		return 0, notReady()
	}
	var id int64
	err = tx.QueryRow(`SELECT id FROM operation_history WHERE type = 'import' AND target = ?
		AND status IN ('error', 'partial') ORDER BY id DESC LIMIT 1`, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		result, err = tx.Exec(`INSERT INTO operation_history (type, title, target, status, created_at)
			VALUES ('import', 'Импорт фильма в медиатеку', ?, 'running', ?)`, name, now)
		if err == nil {
			id, err = result.LastInsertId()
		}
	} else if err == nil {
		_, err = tx.Exec(`UPDATE operation_history SET title = 'Импорт фильма в медиатеку',
			status = 'running', completed_at = NULL, error_message = NULL WHERE id = ?`, id)
	}
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func (s *Service) runImport(ctx context.Context, job job, paths directories, name, relative string, moved, seed bool) error {
	if err := s.Client.Action(ctx, "stop", job.hash, false); err != nil {
		return err
	}
	if !moved {
		if _, err := s.Client.Move(ctx, MoveInput{name, job.hash, paths.media, job.index, job.name}); err != nil {
			return err
		}
	}
	if err := s.Scan(); err != nil {
		return err
	}
	if err := removeOwnedDirectory(paths.downloads, name, job.hash); err != nil {
		return err
	}
	status := "completed"
	if seed {
		if err := s.Client.Action(ctx, "start", job.hash, false); err != nil {
			return err
		}
		status = "seeding_library"
	}
	var fileID int64
	err := s.DB.QueryRow(`SELECT id FROM media_files WHERE relative_path = ? AND trashed_at IS NULL`,
		filepath.ToSlash(relative)).Scan(&fileID)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	if _, err := s.DB.Exec(`UPDATE download_jobs SET completed_at = ?, error_message = NULL,
		media_file_id = ?, status = ?, updated_at = ? WHERE hash = ?`, now, fileID, status, now, job.hash); err != nil {
		return err
	}
	if !seed {
		if err := removeStage(paths.media, job.hash); err != nil {
			return err
		}
		return s.Client.Action(ctx, "remove", job.hash, false)
	}
	return nil
}

func (s *Service) recordImportResult(hash string, operation int64, cause error) error {
	status := "completed"
	var message any
	now := time.Now().UnixMilli()
	if cause != nil {
		status, message = "error", "Операция не выполнена."
		jobError := any("Не удалось завершить импорт.")
		var public *Error
		if errors.As(cause, &public) {
			message, jobError = public.Message, public.Message
		}
		if _, err := s.DB.Exec(`UPDATE download_jobs SET status = 'error', error_message = ?,
			next_attempt_at = NULL, updated_at = ? WHERE hash = ? AND status = 'importing'`, jobError, now, hash); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	_, err := s.DB.Exec(`UPDATE operation_history SET status = ?, completed_at = ?, error_message = ? WHERE id = ?`,
		status, now, message, operation)
	if cause != nil {
		return cause
	}
	return err
}

func completeFile(file File) bool {
	return file.Size > 0 && file.Downloaded >= file.Size && file.Progress >= 1
}

func notReady() error {
	return &Error{"DOWNLOAD_NOT_READY", "Фильм ещё не готов к переносу в медиатеку.", 409}
}
