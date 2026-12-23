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

	"reelshelf/server/internal/oplock"
	"reelshelf/server/internal/storage"
)

type Service struct {
	DB            *sql.DB
	Client        *Client
	Scan          func() error
	ScanLocked    func() error
	RecoverLocked func() error
	Storage       *storage.Guard
	Gate          *oplock.Gate

	viewMu     sync.Mutex
	lastView   *State
	staleSince any
	opMu       sync.Mutex
	jobLocks   map[string]*sync.Mutex
}

func (s *Service) acquireGate(ctx context.Context) (func(), error) {
	if s.Gate == nil {
		return func() {}, nil
	}
	release, err := s.Gate.Acquire(ctx)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, &Error{"SERVER_STOPPING", "Сервер завершает работу.", 503}
		}
		return nil, err
	}
	return release, nil
}

func (s *Service) ensureImportDirectoryAvailable(ctx context.Context, name string) error {
	reserved, err := oplock.ImportReserved(ctx, s.DB, oplock.ImportReservation{MediaPath: name, DownloadsPath: name})
	if err != nil {
		return err
	}
	if reserved {
		return &Error{"DOWNLOAD_IMPORT_RESERVED", "Каталог зарезервирован независимым импортом скачанного файла.", 409}
	}
	return nil
}

func (s *Service) scanUnderGate() error {
	if s.ScanLocked != nil {
		return s.ScanLocked()
	}
	if s.Scan == nil {
		return &Error{"DOWNLOAD_SCAN_UNAVAILABLE", "Сканирование медиатеки недоступно.", 503}
	}
	return s.Scan()
}

func (s *Service) lockJob(hash string) func() {
	s.opMu.Lock()
	if s.jobLocks == nil {
		s.jobLocks = make(map[string]*sync.Mutex)
	}
	lock := s.jobLocks[hash]
	if lock == nil {
		lock = &sync.Mutex{}
		s.jobLocks[hash] = lock
	}
	s.opMu.Unlock()
	lock.Lock()
	return lock.Unlock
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

func (s *Service) guardError(media bool, err error) error {
	prefix := "DOWNLOADS"
	pathLabel := "Каталог загрузок"
	if media {
		prefix = "MEDIA"
		pathLabel = "Каталог медиатеки"
	}
	if errors.Is(err, storage.ErrPathOutsideMount) {
		return &Error{prefix + "_PATH_OUTSIDE_MOUNT", pathLabel + " находится вне обязательной точки монтирования.", 409}
	}
	if errors.Is(err, storage.ErrMountIdentityMismatch) {
		return fmt.Errorf("%w: %w", &Error{prefix + "_STORAGE_MISMATCH", "Подключено другое хранилище вместо ожидаемого тома " + map[bool]string{true: "медиатеки", false: "загрузок"}[media] + ".", 503}, err)
	}
	return fmt.Errorf("%w: %w", &Error{prefix + "_STORAGE_UNAVAILABLE", "Обязательное хранилище " + map[bool]string{true: "медиатеки", false: "загрузок"}[media] + " недоступно. Проверьте точку монтирования.", 503}, err)
}

func (s *Service) checkDownloadsStorage(path string) error {
	if s.Storage == nil {
		return nil
	}
	if err := s.Storage.CheckDownloads(path); err != nil {
		return s.guardError(false, err)
	}
	return nil
}

func (s *Service) checkMediaStorage(path string) error {
	if s.Storage == nil {
		return nil
	}
	if err := s.Storage.CheckMedia(path); err != nil {
		return s.guardError(true, err)
	}
	return nil
}

func (s *Service) checkDownloadsTree(path string) error {
	if s.Storage == nil {
		return nil
	}
	if err := s.Storage.CheckDownloadsTree(path); err != nil {
		return s.guardError(false, err)
	}
	return nil
}

func (s *Service) checkMediaTree(path string) error {
	if s.Storage == nil {
		return nil
	}
	if err := s.Storage.CheckMediaTree(path); err != nil {
		return s.guardError(true, err)
	}
	return nil
}

type job struct {
	hash        string
	status      string
	title       string
	year        int
	index       int
	name        string
	size        int64
	mediaFileID sql.NullInt64
}

func (s *Service) loadJob(hash string) (job, error) {
	var value job
	err := s.DB.QueryRow(`SELECT j.hash, j.status, j.original_title, j.release_year,
		j.selected_file_index, j.selected_file_name, f.size_bytes, j.media_file_id FROM download_jobs j
		JOIN download_job_files f ON j.hash = f.download_hash AND j.selected_file_index = f.file_index
		WHERE j.hash = ?`, hash).Scan(&value.hash, &value.status, &value.title, &value.year,
		&value.index, &value.name, &value.size, &value.mediaFileID)
	return value, err
}

func (s *Service) Import(ctx context.Context, hash string, seed bool) (err error) {
	defer func() { err = mapFileError(err) }()
	/*
	 * Весь импорт удерживает общую блокировку файловых операций: от проверки
	 * целевого пути до подтверждения записи в SQLite, сканирования и очистки
	 * исходного каталога. Вложенное сканирование выполняется через
	 * ScanLocked, поэтому не пытается повторно захватить ту же блокировку.
	 */
	release, gateErr := s.acquireGate(ctx)
	if gateErr != nil {
		return gateErr
	}
	defer release()
	if s.RecoverLocked != nil {
		if err := s.RecoverLocked(); err != nil {
			return err
		}
	}
	job, err := s.loadJob(hash)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && job.status != "ready" && job.status != "error" && job.status != "seeding") {
		return notReady()
	}
	if err != nil {
		return err
	}
	if err = s.ensureImportDirectoryAvailable(ctx, fmt.Sprintf("%s (%d)", job.title, job.year)); err != nil {
		return err
	}
	paths, err := s.paths()
	if err != nil {
		return err
	}
	if paths.media == "" || paths.downloads == "" {
		return &Error{"DOWNLOAD_PATHS_NOT_CONFIGURED", "Каталоги загрузок и медиатеки должны быть настроены.", 409}
	}
	if err := s.checkDownloadsStorage(paths.downloads); err != nil {
		return err
	}
	if err := s.checkMediaStorage(paths.media); err != nil {
		return err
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
		/*
		 * При потере HTTP-ответа torrent-remove Transmission мог уже удалить
		 * задачу. Если импорт ранее был подтверждён (сохранён media_file_id),
		 * это незавершённое завершение выполненного импорта, а не перенос:
		 * проверяем файл медиатеки и безопасно доводим очистку staging и
		 * обновление SQLite. Для действительно незавершённого переноса
		 * media_file_id отсутствует, и возвращается TORRENT_NOT_FOUND.
		 */
		if job.status == "error" && job.mediaFileID.Valid {
			return s.completeImportWithoutTorrent(ctx, job, paths, seed)
		}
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
	importError := mapFileError(s.runImport(ctx, job, paths, name, relative, moved, seed))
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
	if err := s.checkDownloadsStorage(paths.downloads); err != nil {
		return err
	}
	if err := s.checkMediaStorage(paths.media); err != nil {
		return err
	}
	if err := s.checkDownloadsTree(filepath.Join(paths.downloads, name)); err != nil {
		return err
	}
	if err := s.checkMediaTree(filepath.Join(paths.media, name)); err != nil {
		return err
	}
	if err := s.checkMediaTree(filepath.Join(paths.media, stagingDirectory, job.hash)); err != nil {
		return err
	}
	if err := s.Client.Action(ctx, "stop", job.hash, false); err != nil {
		return err
	}
	if !moved {
		if _, err := s.Client.Move(ctx, MoveInput{name, job.hash, paths.media, job.index, job.name}); err != nil {
			return err
		}
	}
	if err := s.scanUnderGate(); err != nil {
		return err
	}
	// Длительный перенос и сканирование могли пережить отключение тома:
	// повторно проверяем хранилища до подтверждения и необратимой очистки.
	if err := s.checkDownloadsStorage(paths.downloads); err != nil {
		return err
	}
	if err := s.checkMediaStorage(paths.media); err != nil {
		return err
	}
	if err := s.checkDownloadsTree(filepath.Join(paths.downloads, name)); err != nil {
		return err
	}
	if err := s.checkMediaTree(filepath.Join(paths.media, name)); err != nil {
		return err
	}
	/*
	 * Сканирование могло завершиться частично или файл мог не попасть в
	 * индекс. До необратимой очистки каталога загрузки подтверждаем и
	 * физический файл по ожидаемому пути, и запись media_files в SQLite.
	 * При ошибке задача остаётся в состоянии ошибки и допускает повтор.
	 */
	fileID, err := s.confirmImportedFile(paths.media, relative, job)
	if err != nil {
		return err
	}
	if err := s.checkDownloadsStorage(paths.downloads); err != nil {
		return err
	}
	if err := s.checkMediaStorage(paths.media); err != nil {
		return err
	}
	if err := s.checkDownloadsTree(filepath.Join(paths.downloads, name)); err != nil {
		return err
	}
	if err := removeOwnedDirectory(paths.downloads, name, job.hash); err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	// Связываем медиафайл с задачей до внешних операций завершения, чтобы
	// ошибка RPC или отключение хранилища оставляли его под защитой.
	if _, err := s.DB.Exec(`UPDATE download_jobs SET media_file_id = ?, updated_at = ?
		WHERE hash = ? AND status = 'importing'`, fileID, now, job.hash); err != nil {
		return err
	}
	if seed {
		if err := s.checkMediaStorage(paths.media); err != nil {
			return err
		}
		if err := s.Client.Action(ctx, "start", job.hash, false); err != nil {
			return err
		}
		now = time.Now().UnixMilli()
		_, err := s.DB.Exec(`UPDATE download_jobs SET completed_at = ?, error_message = NULL,
			media_file_id = ?, status = 'seeding_library', updated_at = ? WHERE hash = ? AND status = 'importing'`,
			now, fileID, now, job.hash)
		return err
	}
	/*
	 * Обычный импорт завершается только после подтверждённого удаления задачи
	 * из Transmission и очистки служебной жёсткой ссылки. Пока торрент может
	 * использовать staging-ссылку, статус остаётся незавершённым и файл
	 * защищён от операций библиотеки.
	 */
	if err := s.checkMediaStorage(paths.media); err != nil {
		return err
	}
	if err := s.checkMediaTree(filepath.Join(paths.media, stagingDirectory, job.hash)); err != nil {
		return err
	}
	row, err := s.Client.inspectTorrent(ctx, job.hash)
	if err != nil {
		return err
	}
	if row != nil {
		if err := s.Client.Action(ctx, "remove", job.hash, false); err != nil {
			return err
		}
	}
	if err := s.checkMediaStorage(paths.media); err != nil {
		return err
	}
	if err := s.checkMediaTree(filepath.Join(paths.media, stagingDirectory, job.hash)); err != nil {
		return err
	}
	if err := removeStage(paths.media, job.hash); err != nil {
		return err
	}
	now = time.Now().UnixMilli()
	_, err = s.DB.Exec(`UPDATE download_jobs SET completed_at = ?, error_message = NULL,
		media_file_id = ?, status = 'completed', updated_at = ? WHERE hash = ? AND status = 'importing'`,
		now, fileID, now, job.hash)
	return err
}

func (s *Service) completeImportWithoutTorrent(ctx context.Context, job job, paths directories, seed bool) error {
	paths, err := canonicalDirectories(paths)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("%s (%d)", job.title, job.year)
	if !localFileName(name) {
		return &Error{"DOWNLOAD_TARGET_UNSAFE", "Некорректный путь к фильму.", 409}
	}
	_, fileID, err := s.confirmSavedImportedFile(paths.media, job)
	if err != nil {
		return err
	}
	// Перед очисткой убеждаемся, что торрент действительно отсутствует и в
	// прямом запросе по hash, а не только в отфильтрованном списке состояния.
	row, err := s.Client.inspectTorrent(ctx, job.hash)
	if err != nil {
		return err
	}
	if row != nil {
		return &Error{"DOWNLOAD_CLEANUP_BLOCKED", "Торрент ещё присутствует в Transmission; очистка невозможна.", 409}
	}
	operation, err := s.beginImport(job, name, seed)
	if err != nil {
		return err
	}
	importError := mapFileError(s.finishConfirmedImport(job, paths, name, fileID))
	return s.recordImportResult(job.hash, operation, importError)
}

func (s *Service) confirmSavedImportedFile(mediaRoot string, job job) (string, int64, error) {
	unconfirmed := func(cause error) error {
		err := &Error{"DOWNLOAD_IMPORT_UNCONFIRMED", "Импортированный файл не подтверждён в медиатеке; загрузка сохранена для ручной проверки или повторного импорта.", 503}
		if cause != nil {
			return fmt.Errorf("%w: %v", err, cause)
		}
		return err
	}
	if !job.mediaFileID.Valid {
		return "", 0, unconfirmed(nil)
	}
	if err := s.checkMediaStorage(mediaRoot); err != nil {
		return "", 0, err
	}
	var relative string
	var size int64
	var trashedAt sql.NullInt64
	err := s.DB.QueryRow(`SELECT relative_path, size_bytes, trashed_at FROM media_files WHERE id = ?`,
		job.mediaFileID.Int64).Scan(&relative, &size, &trashedAt)
	if err != nil {
		return "", 0, unconfirmed(err)
	}
	if trashedAt.Valid || size != job.size {
		return "", 0, unconfirmed(nil)
	}
	name := filepath.FromSlash(relative)
	if relative == "" || filepath.IsAbs(name) || !filepath.IsLocal(name) || name == "." {
		return "", 0, unconfirmed(nil)
	}
	target := filepath.Join(mediaRoot, name)
	if err := s.checkMediaTree(target); err != nil {
		return "", 0, err
	}
	info, err := os.Lstat(target)
	if err != nil {
		return "", 0, unconfirmed(err)
	}
	if !info.Mode().IsRegular() || info.Size() != job.size {
		return "", 0, unconfirmed(nil)
	}
	canonical, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", 0, unconfirmed(err)
	}
	if canonical != target {
		return "", 0, unconfirmed(nil)
	}
	return filepath.ToSlash(relative), job.mediaFileID.Int64, nil
}

func (s *Service) finishConfirmedImport(job job, paths directories, name string, fileID int64) error {
	if err := s.checkDownloadsStorage(paths.downloads); err != nil {
		return err
	}
	if err := s.checkMediaStorage(paths.media); err != nil {
		return err
	}
	if err := s.checkDownloadsTree(filepath.Join(paths.downloads, name)); err != nil {
		return err
	}
	if err := removeOwnedDirectory(paths.downloads, name, job.hash); err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	if _, err := s.DB.Exec(`UPDATE download_jobs SET media_file_id = ?, updated_at = ?
		WHERE hash = ? AND status = 'importing'`, fileID, now, job.hash); err != nil {
		return err
	}
	// Торрент уже подтверждён отсутствующим выше; только после проверки
	// хранилища очищаем служебную staging-ссылку и фиксируем завершение.
	if err := s.checkMediaStorage(paths.media); err != nil {
		return err
	}
	if err := s.checkMediaTree(filepath.Join(paths.media, stagingDirectory, job.hash)); err != nil {
		return err
	}
	if err := removeStage(paths.media, job.hash); err != nil {
		return err
	}
	now = time.Now().UnixMilli()
	_, err := s.DB.Exec(`UPDATE download_jobs SET completed_at = ?, error_message = NULL,
		media_file_id = ?, status = 'completed', updated_at = ? WHERE hash = ? AND status = 'importing'`,
		now, fileID, now, job.hash)
	return err
}

func (s *Service) confirmImportedFile(mediaRoot, relative string, job job) (int64, error) {
	if err := s.checkMediaStorage(mediaRoot); err != nil {
		return 0, err
	}
	unconfirmed := func(cause error) error {
		err := &Error{"DOWNLOAD_IMPORT_UNCONFIRMED", "Импортированный файл не подтверждён по ожидаемому пути и не зарегистрирован в медиатеке. Загрузка сохранена для повторной попытки.", 503}
		if cause != nil {
			return fmt.Errorf("%w: %v", err, cause)
		}
		return err
	}
	target := filepath.Join(mediaRoot, filepath.FromSlash(relative))
	if err := s.checkMediaTree(target); err != nil {
		return 0, err
	}
	info, err := os.Lstat(target)
	if err != nil {
		return 0, unconfirmed(err)
	}
	if !info.Mode().IsRegular() || info.Size() != job.size {
		return 0, unconfirmed(nil)
	}
	canonical, err := filepath.EvalSymlinks(target)
	if err != nil {
		return 0, unconfirmed(err)
	}
	if canonical != target {
		return 0, unconfirmed(nil)
	}
	var fileID int64
	err = s.DB.QueryRow(`SELECT id FROM media_files WHERE relative_path = ? AND trashed_at IS NULL`,
		filepath.ToSlash(relative)).Scan(&fileID)
	if err != nil {
		return 0, unconfirmed(err)
	}
	return fileID, nil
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
