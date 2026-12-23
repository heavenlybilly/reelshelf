package downloads

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf16"
)

var recoveredTitle = regexp.MustCompile(`^(.+?) \(([0-9]{4})\)(\.[^.]+)?$`)

type AddDownload struct {
	Hash, Title string
	Year, Index int
	TMDB        *int64
	Torrent     []byte
}

func (s *Service) Add(ctx context.Context, input AddDownload) (_ Object, err error) {
	defer func() { err = mapFileError(err) }()
	preview, err := ParseTorrent(input.Torrent)
	if err != nil {
		return nil, err
	}
	if !safeTitle(input.Title) {
		return nil, &Error{"MOVIE_TITLE_INVALID", "Укажите корректное оригинальное название фильма.", 400}
	}
	if input.Year < 1888 || input.Year > 3000 {
		return nil, &Error{"MOVIE_YEAR_INVALID", "Укажите корректный год выпуска фильма.", 400}
	}
	if preview.Hash != input.Hash {
		return nil, &Error{"TORRENT_PREVIEW_MISMATCH", "Torrent-файл изменился после предварительного просмотра.", 400}
	}
	if input.Index < 0 || input.Index >= len(preview.Files) || !preview.Files[input.Index].Video {
		return nil, &Error{"TORRENT_FILE_SELECTION_INVALID", "Выберите видеофайл из содержимого торрента.", 400}
	}
	if input.TMDB != nil && *input.TMDB < 1 {
		return nil, &Error{"TMDB_ID_INVALID", "Укажите корректный TMDB ID.", 400}
	}
	unlock := s.lockJob(input.Hash)
	defer unlock()
	release, gateErr := s.acquireGate(ctx)
	if gateErr != nil {
		return nil, gateErr
	}
	defer release()
	paths, err := s.paths()
	if err != nil {
		return nil, err
	}
	if paths.downloads == "" {
		return nil, &Error{"DOWNLOADS_NOT_CONFIGURED", "Каталог загрузок не настроен. Укажите абсолютный путь в настройках.", 409}
	}
	name := fmt.Sprintf("%s (%d)", input.Title, input.Year)
	if !localFileName(name) {
		return nil, &Error{"DOWNLOAD_DIRECTORY_UNSAFE", "Каталог загрузки не прошёл проверку безопасности.", 409}
	}
	if err := s.ensureImportDirectoryAvailable(ctx, name); err != nil {
		return nil, err
	}
	if err := s.checkDownloadsStorage(paths.downloads); err != nil {
		return nil, err
	}
	if err := s.rejectIndependentTask(input.Hash); err != nil {
		return nil, err
	}
	status, pending, exists, err := s.jobState(input.Hash)
	if err != nil {
		return nil, err
	}
	if exists {
		if pending {
			return s.resumeAddLocked(ctx, input.Hash, input.Torrent)
		}
		_ = status
		return nil, &Error{"TORRENT_DUPLICATE", "Этот торрент уже добавлен.", 409}
	}
	/*
	 * Сначала резервируем каталог и записываем в него hash торрента. Затем
	 * read-only проверяем Transmission и до первого изменяющего RPC сохраняем
	 * задачу, выбранный файл, список файлов и TMDB ID. После потери ответа
	 * torrent-add повторный Add с тем же hash продолжит операцию по
	 * сохранённому состоянию.
	 */
	if err := s.checkDownloadsTree(filepath.Join(paths.downloads, name)); err != nil {
		return nil, err
	}
	reservation, err := reserveOwnedDirectory(paths.downloads, name, input.Hash)
	if err != nil {
		return nil, err
	}
	existing, err := s.Client.inspectTorrent(ctx, input.Hash)
	if err != nil {
		if cleanupErr := reservation.rollback(); cleanupErr != nil {
			return nil, errors.Join(err, fmt.Errorf("reservation rollback: %w", cleanupErr))
		}
		return nil, err
	}
	if existing != nil {
		if cleanupErr := reservation.rollback(); cleanupErr != nil {
			return nil, errors.Join(&Error{"TORRENT_DUPLICATE", "Этот торрент уже добавлен.", 409}, fmt.Errorf("reservation rollback: %w", cleanupErr))
		}
		return nil, &Error{"TORRENT_DUPLICATE", "Этот торрент уже добавлен.", 409}
	}
	if err := s.saveJob(input.Hash, input, preview.Files, "downloading", true); err != nil {
		if cleanupErr := reservation.rollback(); cleanupErr != nil {
			return nil, errors.Join(err, fmt.Errorf("reservation rollback: %w", cleanupErr))
		}
		return nil, err
	}
	return s.resumeAddLocked(ctx, input.Hash, input.Torrent)
}

func (s *Service) jobState(hash string) (string, bool, bool, error) {
	var status string
	var pending int
	err := s.DB.QueryRow("SELECT status, add_pending FROM download_jobs WHERE hash = ?", hash).Scan(&status, &pending)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, false, nil
	}
	if err != nil {
		return "", false, false, err
	}
	return status, pending != 0, true, nil
}

type pendingAdd struct {
	title         string
	year          int
	selectedIndex int
	selectedName  string
}

func (s *Service) loadPendingAdd(hash string) (pendingAdd, error) {
	var job pendingAdd
	err := s.DB.QueryRow(`SELECT original_title, release_year, selected_file_index, selected_file_name
		FROM download_jobs WHERE hash = ? AND add_pending <> 0`, hash).
		Scan(&job.title, &job.year, &job.selectedIndex, &job.selectedName)
	return job, err
}

/*
 * resumeAdd продолжает добавление по сохранённой задаче. Перед каждым
 * изменяющим RPC проверяется фактическое состояние Transmission: наличие
 * торрента, его savePath, применённые files-wanted/метки и переименование.
 * При неопределённом результате задача, файлы и маркер владения сохраняются.
 */
func (s *Service) resumeAdd(ctx context.Context, hash string, torrent []byte) (_ Object, err error) {
	defer func() { err = mapFileError(err) }()
	unlock := s.lockJob(hash)
	defer unlock()
	release, err := s.acquireGate(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return s.resumeAddLocked(ctx, hash, torrent)
}

func (s *Service) resumeAddLocked(ctx context.Context, hash string, torrent []byte) (Object, error) {
	job, err := s.loadPendingAdd(hash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &Error{"TORRENT_DUPLICATE", "Этот торрент уже добавлен.", 409}
	}
	if err != nil {
		return nil, err
	}
	paths, err := s.paths()
	if err != nil {
		return nil, err
	}
	if paths.downloads == "" {
		return nil, &Error{"DOWNLOADS_NOT_CONFIGURED", "Каталог загрузок не настроен. Укажите абсолютный путь в настройках.", 409}
	}
	name := fmt.Sprintf("%s (%d)", job.title, job.year)
	if !localFileName(name) {
		return nil, &Error{"DOWNLOAD_DIRECTORY_UNSAFE", "Каталог загрузки не прошёл проверку безопасности.", 409}
	}
	if err := s.ensureImportDirectoryAvailable(ctx, name); err != nil {
		return nil, err
	}
	if err := s.checkDownloadsStorage(paths.downloads); err != nil {
		return nil, err
	}
	if err := s.checkDownloadsTree(filepath.Join(paths.downloads, name)); err != nil {
		return nil, err
	}
	if _, err := reserveOwnedDirectory(paths.downloads, name, hash); err != nil {
		return nil, err
	}
	row, err := s.Client.inspectTorrent(ctx, hash)
	if err != nil {
		return nil, err
	}
	if row == nil {
		if len(torrent) == 0 {
			return nil, &Error{"DOWNLOAD_ADD_INCOMPLETE", "Добавление торрента не завершено. Повторите загрузку torrent-файла.", 409}
		}
		if err := s.checkDownloadsStorage(paths.downloads); err != nil {
			return nil, err
		}
		result, addErr := s.Client.addPaused(ctx, paths.downloads, AddInput{
			OriginalTitle: job.title, ReleaseYear: job.year, SelectedIndex: job.selectedIndex,
			Metainfo: base64.StdEncoding.EncodeToString(torrent),
		})
		if addErr != nil {
			var public *Error
			if !errors.As(addErr, &public) || public.Code != "TORRENT_DUPLICATE" {
				return nil, addErr
			}
		} else if text(result, "hash") != hash {
			return nil, &Error{"TORRENT_ADD_FAILED", "Transmission не подтвердил добавление торрента.", 503}
		}
		row, err = s.Client.inspectTorrent(ctx, hash)
		if err != nil {
			return nil, err
		}
		if row == nil {
			return nil, &Error{"TORRENT_NOT_FOUND", "Задача не найдена в Transmission.", 404}
		}
	}
	savePath := text(row, "download_dir", "downloadDir")
	if err := verifyPendingAddPath(paths.downloads, name, savePath); err != nil {
		return nil, err
	}
	if err := s.checkDownloadsStorage(paths.downloads); err != nil {
		return nil, err
	}
	if err := s.Client.configureTorrent(ctx, hash, name, job.selectedIndex); err != nil {
		return nil, err
	}
	row, err = s.Client.inspectTorrent(ctx, hash)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, &Error{"TORRENT_NOT_FOUND", "Задача не найдена в Transmission.", 404}
	}
	if !torrentStarted(row) {
		if err := s.checkDownloadsStorage(paths.downloads); err != nil {
			return nil, err
		}
		if err := s.Client.Action(ctx, "start", hash, false); err != nil {
			return nil, err
		}
	}
	if _, err := s.DB.Exec(`UPDATE download_jobs SET add_pending = 0, status = 'downloading',
		error_message = NULL, next_attempt_at = NULL, updated_at = ? WHERE hash = ? AND add_pending <> 0`,
		time.Now().UnixMilli(), hash); err != nil {
		return nil, err
	}
	return Object{"hash": hash, "name": name}, nil
}

func (s *Service) checkTorrentStartStorage(ctx context.Context, hash, status string) error {
	row, err := s.Client.inspectTorrent(ctx, hash)
	if err != nil {
		return err
	}
	if row == nil {
		return &Error{"TORRENT_NOT_FOUND", "Задача не найдена в Transmission.", 404}
	}
	paths, err := s.paths()
	if err != nil {
		return err
	}
	savePath := text(row, "download_dir", "downloadDir")
	if savePath == "" {
		return &Error{"DOWNLOAD_START_UNSAFE", "Расположение данных загрузки не подтверждено.", 409}
	}
	if status == "seeding_library" {
		if paths.media == "" {
			return &Error{"MEDIA_NOT_CONFIGURED", "Каталог медиатеки не настроен. Укажите путь в настройках.", 409}
		}
		if !pathInsideRoot(paths.media, savePath) {
			return &Error{"DOWNLOAD_START_UNSAFE", "Расположение данных загрузки не подтверждено.", 409}
		}
		return s.checkMediaTree(savePath)
	}
	if paths.downloads != "" && pathInsideRoot(paths.downloads, savePath) {
		return s.checkDownloadsTree(savePath)
	}
	if paths.media != "" && pathInsideRoot(paths.media, savePath) {
		return s.checkMediaTree(savePath)
	}
	return &Error{"DOWNLOAD_START_UNSAFE", "Расположение данных загрузки не подтверждено.", 409}
}

func pathInsideRoot(root, target string) bool {
	canonicalRoot := containmentPath(root)
	canonicalTarget := containmentPath(target)
	rel, err := filepath.Rel(canonicalRoot, canonicalTarget)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func containmentPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	if parent, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		return filepath.Join(parent, filepath.Base(path))
	}
	return filepath.Clean(path)
}

func verifyPendingAddPath(rootPath, name, savePath string) error {
	unsafe := &Error{"DOWNLOAD_TARGET_UNSAFE", "Торрент находится вне зарезервированного каталога загрузки.", 409}
	if !localFileName(name) || savePath == "" {
		return unsafe
	}
	canonicalRoot, err := canonicalDownloadsRoot(rootPath)
	if err != nil {
		return err
	}
	actual, err := filepath.EvalSymlinks(savePath)
	if errors.Is(err, os.ErrNotExist) {
		parent, parentErr := filepath.EvalSymlinks(filepath.Dir(savePath))
		if parentErr != nil {
			if errors.Is(parentErr, os.ErrNotExist) {
				return unsafe
			}
			return parentErr
		}
		actual = filepath.Join(parent, filepath.Base(savePath))
	} else if err != nil {
		return unsafe
	}
	if actual != filepath.Join(canonicalRoot, name) {
		return unsafe
	}
	return nil
}

func safeTitle(title string) bool {
	return title != "" && len(utf16.Encode([]rune(title))) <= 200 &&
		strings.IndexFunc(title, func(r rune) bool { return r < 32 || r == 127 || r == '/' || r == '\\' }) < 0
}

func (s *Service) saveJob(hash string, input AddDownload, files []PreviewFile, status string, addPending bool) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	var selected string
	for _, file := range files {
		if file.Index == input.Index {
			selected = file.Name
			break
		}
	}
	if selected == "" {
		return invalidTorrent()
	}
	_, err = tx.Exec(`INSERT INTO download_jobs
		(hash,original_title,release_year,selected_file_index,selected_file_name,status,tmdb_id,created_at,updated_at,add_pending)
		VALUES (?,?,?,?,?,?,?,?,?,?)`, hash, input.Title, input.Year, input.Index, selected, status, input.TMDB, now, now, addPending)
	if err != nil {
		return err
	}
	for _, file := range files {
		_, err = tx.Exec(`INSERT INTO download_job_files (download_hash,file_index,name,size_bytes,wanted)
			VALUES (?,?,?,?,?)`, hash, file.Index, file.Name, file.Size, file.Index == input.Index)
		if err != nil {
			return err
		}
	}
	if input.TMDB != nil {
		var id int64
		err := tx.QueryRow("SELECT id FROM movies WHERE original_title = ? COLLATE NOCASE AND release_year = ?", input.Title, input.Year).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			_, err = tx.Exec(`INSERT INTO movies (original_title, release_year, tmdb_id, metadata_match_status,
				metadata_match_locked, created_at, updated_at) VALUES (?,?,?,'matched',1,?,?)`, input.Title, input.Year, input.TMDB, now, now)
		} else if err == nil {
			_, err = tx.Exec(`UPDATE movies SET tmdb_id=?, metadata_match_status='matched',
				metadata_match_locked=1, updated_at=? WHERE id=?`, input.TMDB, now, id)
		}
		if err != nil {
			return &Error{"MOVIE_CONFLICT", "Этот фильм или TMDB ID уже связан с другой карточкой.", 409}
		}
	}
	return tx.Commit()
}

func (s *Service) Prepare() error {
	if _, err := s.DB.Exec(`UPDATE download_jobs SET status='error', next_attempt_at=NULL,
		error_message=coalesce(error_message,'Импорт был прерван перезапуском. Проверьте состояние и повторите действие.'), updated_at=?
		WHERE status='importing'`, time.Now().UnixMilli()); err != nil {
		return err
	}
	paths, err := s.paths()
	if err != nil || paths.downloads == "" {
		return err
	}
	if err := s.checkDownloadsStorage(paths.downloads); err != nil {
		fmt.Fprintln(os.Stderr, "downloads prepare:", err)
		return nil
	}
	// Проверяем доступность корня без создания каталога. При временном
	// отключении хранилища сервер должен запускаться, а задачи и файлы
	// остаются нетронутыми до восстановления точки монтирования.
	if root, err := os.OpenRoot(paths.downloads); err != nil {
		fmt.Fprintln(os.Stderr, "downloads prepare: root unavailable:", err)
		return nil
	} else {
		root.Close()
	}
	rows, err := s.DB.Query(`SELECT hash,original_title,release_year FROM download_jobs
		WHERE status NOT IN ('completed','seeding_library')`)
	if err != nil {
		return err
	}
	type preparedJob struct {
		hash, title string
		year        int
	}
	var jobs []preparedJob
	for rows.Next() {
		var job preparedJob
		if err := rows.Scan(&job.hash, &job.title, &job.year); err != nil {
			rows.Close()
			return err
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, job := range jobs {
		name := fmt.Sprintf("%s (%d)", job.title, job.year)
		if !localFileName(name) {
			continue
		}
		/*
		 * Prepare не должен присваивать существующий каталог: маркер
		 * создаётся только вместе с новым каталогом в Add. Здесь лишь
		 * проверяем уже подтверждённое владение; конфликт переводит задачу
		 * в ошибку, чтобы она не могла удалить чужие файлы.
		 */
		if _, err := verifyOwnedDirectory(paths.downloads, name, job.hash); err != nil {
			var public *Error
			if errors.As(err, &public) && public.Code == "DOWNLOADS_UNAVAILABLE" {
				fmt.Fprintln(os.Stderr, "downloads prepare:", public.Message)
				return nil
			}
			if !errors.As(err, &public) {
				// Ошибка файловой системы из-за пропавшего хранилища не должна
				// блокировать остальные разделы приложения и менять задачи.
				fmt.Fprintln(os.Stderr, "downloads prepare:", err)
				return nil
			}
			if _, updateErr := s.DB.Exec(`UPDATE download_jobs SET status='error',
				error_message=coalesce(error_message, ?), next_attempt_at=NULL,
				updated_at=? WHERE hash=? AND status NOT IN ('completed','seeding_library')`,
				public.Message, time.Now().UnixMilli(), job.hash); updateErr != nil {
				return updateErr
			}
		}
	}
	return nil
}

func (s *Service) Control(ctx context.Context, action, hash string) (err error) {
	defer func() { err = mapFileError(err) }()
	unlock := s.lockJob(hash)
	defer unlock()
	if err := s.rejectIndependentTask(hash); err != nil {
		return err
	}
	switch action {
	case "start":
		var status string
		var pending int
		err := s.DB.QueryRow("SELECT status, add_pending FROM download_jobs WHERE hash = ?", hash).Scan(&status, &pending)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if pending != 0 {
			release, err := s.acquireGate(ctx)
			if err != nil {
				return err
			}
			defer release()
			_, err = s.resumeAddLocked(ctx, hash, nil)
			return err
		}
		release, err := s.acquireGate(ctx)
		if err != nil {
			return err
		}
		defer release()
		if err = s.rejectIndependentTask(hash); err != nil {
			return err
		}
		if err := s.checkTorrentStartStorage(ctx, hash, status); err != nil {
			return err
		}
		return s.Client.Action(ctx, action, hash, false)
	case "stop", "verify", "reannounce", "remove":
		release, err := s.acquireGate(ctx)
		if err != nil {
			return err
		}
		defer release()
		if err = s.rejectIndependentTask(hash); err != nil {
			return err
		}
		return s.Client.Action(ctx, action, hash, false)
	case "move-and-seed":
		return s.Import(ctx, hash, true)
	case "retry-import":
		var seed, pending int
		err := s.DB.QueryRow(`SELECT import_keep_seeding, add_pending FROM download_jobs
			WHERE hash=? AND (status='error' OR add_pending <> 0)`, hash).Scan(&seed, &pending)
		if errors.Is(err, sql.ErrNoRows) {
			return &Error{"DOWNLOAD_RETRY_UNAVAILABLE", "Загрузка не найдена или не ожидает повторного импорта.", 404}
		}
		if err != nil {
			return err
		}
		if pending != 0 {
			release, err := s.acquireGate(ctx)
			if err != nil {
				return err
			}
			defer release()
			_, err = s.resumeAddLocked(ctx, hash, nil)
			return err
		}
		return s.Import(ctx, hash, seed != 0)
	case "finish", "keep-seeding":
		return s.seedingAction(ctx, action, hash)
	case "delete-download", "delete-orphan", "dismiss-missing", "recover-orphan":
		return s.manageJob(ctx, action, hash)
	default:
		return &Error{"NOT_FOUND", "Ресурс не найден.", 404}
	}
}

func (s *Service) seedingAction(ctx context.Context, action, hash string) error {
	var status string
	err := s.DB.QueryRow("SELECT status FROM download_jobs WHERE hash=?", hash).Scan(&status)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if action == "keep-seeding" {
		if status != "ready" {
			return &Error{"DOWNLOAD_NOT_READY", "Фильм ещё не готов.", 409}
		}
		release, err := s.acquireGate(ctx)
		if err != nil {
			return err
		}
		defer release()
		if err := s.checkTorrentStartStorage(ctx, hash, status); err != nil {
			return err
		}
		if err := s.Client.Action(ctx, "start", hash, false); err != nil {
			return err
		}
		_, err = s.DB.Exec(`UPDATE download_jobs SET status='seeding',error_message=NULL,next_attempt_at=NULL,updated_at=?
			WHERE hash=? AND status='ready'`, time.Now().UnixMilli(), hash)
		return err
	}
	if status != "seeding_library" {
		return s.Import(ctx, hash, false)
	}
	release, err := s.acquireGate(ctx)
	if err != nil {
		return err
	}
	defer release()
	paths, err := s.paths()
	if err != nil {
		return err
	}
	/*
	 * Завершение раздачи: сначала подтверждаем остановку и удаление задачи из
	 * Transmission, и только затем очищаем staging-жёсткую ссылку и меняем
	 * статус на completed. При ошибке remove или недоступном хранилище статус
	 * seeding_library и ссылки сохраняются, поэтому библиотека продолжает
	 * защищать файл, а повторный finish сначала проверит фактическое наличие
	 * торрента в Transmission.
	 */
	torrent, err := s.actualTorrentState(ctx, hash)
	if err != nil {
		return err
	}
	if torrent != nil {
		// Остановка должна быть доступна и при отключённом хранилище: сначала
		// останавливаем раздачу, затем проверяем том перед удалением задачи.
		if err := s.Client.Action(ctx, "stop", hash, false); err != nil {
			return err
		}
		if err := s.checkMediaStorage(paths.media); err != nil {
			return err
		}
		if err := s.Client.Action(ctx, "remove", hash, false); err != nil {
			return err
		}
	} else if err := s.checkMediaStorage(paths.media); err != nil {
		return err
	}
	if err := s.checkMediaStorage(paths.media); err != nil {
		return err
	}
	if err := s.checkMediaTree(filepath.Join(paths.media, stagingDirectory, hash)); err != nil {
		return err
	}
	if err := removeStage(paths.media, hash); err != nil {
		return err
	}
	_, err = s.DB.Exec(`UPDATE download_jobs SET status='completed', updated_at=?
		WHERE hash=? AND status='seeding_library'`, time.Now().UnixMilli(), hash)
	return err
}

func (s *Service) manageJob(ctx context.Context, action, hash string) error {
	release, gateErr := s.acquireGate(ctx)
	if gateErr != nil {
		return gateErr
	}
	defer release()
	var status, title string
	var attempts, year, addPending int
	var mediaFileID sql.NullInt64
	err := s.DB.QueryRow(`SELECT status, attempt_count, original_title, release_year, media_file_id, add_pending
		FROM download_jobs WHERE hash=?`, hash).
		Scan(&status, &attempts, &title, &year, &mediaFileID, &addPending)
	tracked := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if (action == "recover-orphan" || action == "delete-orphan") && tracked {
		if action == "recover-orphan" {
			return &Error{"DOWNLOAD_ALREADY_TRACKED", "Загрузка уже связана с ReelShelf.", 409}
		}
		return &Error{"DOWNLOAD_ALREADY_TRACKED", "Загрузка связана с ReelShelf и должна удаляться штатным действием.", 409}
	}
	if action == "delete-download" && (!tracked || status == "seeding_library" || status == "completed" || attempts > 0) {
		return &Error{"DOWNLOAD_DELETE_UNAVAILABLE", "Эту загрузку нельзя удалить вместе с данными.", 409}
	}
	if action == "dismiss-missing" {
		// Проверяем торрент непосредственно по hash: отфильтрованный по метке
		// список может не содержать незавершённое добавление до назначения метки.
		row, err := s.Client.inspectTorrent(ctx, hash)
		if err != nil {
			return err
		}
		if row != nil {
			return &Error{"DOWNLOAD_STILL_PRESENT", "Задача по-прежнему присутствует в Transmission.", 409}
		}
		if tracked {
			paths, err := s.paths()
			if err != nil {
				return err
			}
			if addPending != 0 && status == "downloading" && !mediaFileID.Valid {
				// Незавершённое добавление, которого нет в Transmission:
				// освобождаем только подтверждённую пустую резервацию задачи.
				if err := s.cancelPendingAdd(paths, hash, title, year); err != nil {
					return err
				}
			} else {
				needsCleanup, err := s.jobNeedsCleanup(paths, hash, title, year, status, mediaFileID)
				if err != nil {
					return err
				}
				if needsCleanup {
					return &Error{
						"DOWNLOAD_CLEANUP_REQUIRED",
						"Задача ещё управляет служебными ссылками или каталогом импорта. Повторите импорт или завершите очистку, чтобы удалить запись задачи.",
						409,
					}
				}
			}
		}
		_, err = s.DB.Exec("DELETE FROM download_jobs WHERE hash=?", hash)
		return err
	}
	paths, err := s.paths()
	if err != nil {
		return err
	}
	if action == "delete-download" && paths.downloads == "" {
		return &Error{"DOWNLOADS_NOT_CONFIGURED", "Каталог загрузок не настроен.", 409}
	}
	if action != "dismiss-missing" && paths.downloads != "" {
		if err := s.checkDownloadsStorage(paths.downloads); err != nil {
			return err
		}
	}
	state, err := s.Client.ReadState(ctx, paths.downloads, true)
	if err != nil {
		return err
	}
	var torrent Object
	for _, t := range state.Torrents {
		if text(t, "hash") == hash {
			torrent = t
			break
		}
	}
	switch action {
	case "recover-orphan":
		return s.recover(ctx, hash, torrent, paths.downloads)
	default:
		name := ""
		if action == "delete-download" {
			name = fmt.Sprintf("%s (%d)", title, year)
		}
		if err := s.checkDownloadsStorage(paths.downloads); err != nil {
			return err
		}
		savePath := text(torrent, "savePath")
		if err := verifyDelete(paths, savePath, name, hash); err != nil {
			return err
		}
		// Transmission удаляет данные непосредственно из savePath, поэтому
		// проверяем фактический каталог и его дерево до необратимого RPC.
		if err := s.checkDownloadsTree(savePath); err != nil {
			return err
		}
		if err := s.Client.Action(ctx, "remove", hash, true); err != nil {
			return err
		}
		if action == "delete-orphan" {
			return nil
		}
		if err := s.checkDownloadsStorage(paths.downloads); err != nil {
			return err
		}
		if err := s.checkDownloadsTree(filepath.Join(paths.downloads, name)); err != nil {
			return err
		}
		if err := removeOwnedDirectory(paths.downloads, name, hash); err != nil {
			return err
		}
	}
	_, err = s.DB.Exec("DELETE FROM download_jobs WHERE hash=?", hash)
	return err
}

func (s *Service) cancelPendingAdd(paths directories, hash, title string, year int) error {
	if !torrentHash.MatchString(hash) {
		return &Error{"TORRENT_HASH_INVALID", "Некорректный хеш торрента.", 400}
	}
	if paths.downloads == "" {
		return &Error{"DOWNLOADS_NOT_CONFIGURED", "Каталог загрузок не настроен. Укажите абсолютный путь в настройках.", 409}
	}
	if paths.media != "" {
		if err := s.checkMediaStorage(paths.media); err != nil {
			return err
		}
		if _, err := os.Stat(paths.media); err != nil {
			return err
		}
		stage := filepath.Join(paths.media, stagingDirectory, hash)
		if _, err := os.Lstat(stage); err == nil {
			return &Error{
				"DOWNLOAD_CLEANUP_REQUIRED",
				"Для незавершённого добавления обнаружен служебный каталог staging; удаление записи отложено.",
				409,
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := s.checkDownloadsStorage(paths.downloads); err != nil {
		return err
	}
	name := fmt.Sprintf("%s (%d)", title, year)
	if err := validateOwnershipInput(name, hash); err != nil {
		return err
	}
	if err := s.checkDownloadsTree(filepath.Join(paths.downloads, name)); err != nil {
		return err
	}
	return releaseOwnedReservation(paths.downloads, name, hash)
}

func (s *Service) jobNeedsCleanup(paths directories, hash, title string, year int, status string, mediaFileID sql.NullInt64) (bool, error) {
	if mediaFileID.Valid && status != "completed" {
		return true, nil
	}
	if torrentHash.MatchString(hash) && paths.media != "" {
		if err := s.checkMediaStorage(paths.media); err != nil {
			return false, err
		}
		if _, err := os.Stat(paths.media); err != nil {
			return false, err
		}
		stage := filepath.Join(paths.media, stagingDirectory, hash)
		if _, err := os.Lstat(stage); err == nil {
			return true, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	if paths.downloads != "" {
		if err := s.checkDownloadsStorage(paths.downloads); err != nil {
			return false, err
		}
		name := fmt.Sprintf("%s (%d)", title, year)
		if localFileName(name) {
			present, err := ownedDirectoryPresent(paths.downloads, name, hash)
			if err != nil {
				return false, err
			}
			if present {
				return true, nil
			}
		}
	}
	return false, nil
}

func verifyDelete(paths directories, savePath, name, hash string) error {
	unsafe := &Error{"DOWNLOAD_DELETE_UNSAFE", "Удаление заблокировано: расположение данных загрузки не подтверждено.", 409}
	if paths.downloads == "" || savePath == "" {
		return unsafe
	}
	root, err := canonicalDownloadsRoot(paths.downloads)
	if err != nil {
		return err
	}
	actual, err := filepath.EvalSymlinks(savePath)
	if err != nil || !inside(root, actual) {
		return unsafe
	}
	if paths.media != "" {
		media, err := filepath.EvalSymlinks(paths.media)
		if err != nil {
			return err
		}
		if intersects(media, actual) {
			return unsafe
		}
	}
	if name != "" {
		if !localFileName(name) || actual != filepath.Join(root, name) {
			return unsafe
		}
		marker, err := os.Lstat(filepath.Join(actual, ownerMarker))
		if err != nil || !marker.Mode().IsRegular() {
			return unsafe
		}
		data, err := os.ReadFile(filepath.Join(actual, ownerMarker))
		if err != nil || strings.TrimSpace(string(data)) != hash {
			return unsafe
		}
	}
	return nil
}

func (s *Service) recover(ctx context.Context, hash string, torrent Object, root string) error {
	parts := recoveredTitle.FindStringSubmatch(text(torrent, "name"))
	if len(parts) == 0 || !safeTitle(parts[1]) {
		return &Error{"DOWNLOAD_RECOVERY_UNAVAILABLE", "Название осиротевшей задачи не соответствует формату Title (Year).", 409}
	}
	var year int
	fmt.Sscan(parts[2], &year)
	name := fmt.Sprintf("%s (%d)", parts[1], year)
	if root == "" {
		return &Error{"DOWNLOADS_NOT_CONFIGURED", "Каталог загрузок не настроен. Укажите абсолютный путь в настройках.", 409}
	}
	if err := s.checkDownloadsStorage(root); err != nil {
		return err
	}
	if err := verifyRecoveryPath(root, name, text(torrent, "savePath")); err != nil {
		return err
	}
	if err := s.checkDownloadsTree(filepath.Join(root, name)); err != nil {
		return err
	}
	files, err := s.Client.ReadFiles(ctx, hash)
	if err != nil {
		return err
	}
	var candidates []File
	preview := make([]PreviewFile, 0, len(files))
	for _, file := range files {
		video := isVideo(file.Name)
		if video {
			candidates = append(candidates, file)
		}
		preview = append(preview, PreviewFile{file.Index, video, file.Name, file.Size})
	}
	if len(candidates) != 1 {
		return &Error{"DOWNLOAD_RECOVERY_AMBIGUOUS", "Для восстановления требуется ровно один видеофайл.", 409}
	}
	selected := candidates[0]
	value, err := reserveOwnedDirectory(root, name, hash)
	if err != nil {
		return err
	}
	reservation := &value
	status := "downloading"
	if completeFile(selected) && count(torrent, "leftUntilDoneBytes") == 0 {
		status = "ready"
	}
	if err := s.saveJob(hash, AddDownload{Title: parts[1], Year: year, Index: selected.Index}, preview, status, false); err != nil {
		if cleanupErr := reservation.rollback(); cleanupErr != nil {
			return errors.Join(err, fmt.Errorf("reservation rollback: %w", cleanupErr))
		}
		return err
	}
	return nil
}

func verifyRecoveryPath(rootPath, name, savePath string) error {
	unsafe := &Error{"DOWNLOAD_RECOVERY_UNSAFE", "Восстановление заблокировано: расположение данных загрузки не подтверждено.", 409}
	if !localFileName(name) || savePath == "" {
		return unsafe
	}
	canonicalRoot, err := canonicalDownloadsRoot(rootPath)
	if err != nil {
		return err
	}
	actual, err := filepath.EvalSymlinks(savePath)
	if errors.Is(err, os.ErrNotExist) {
		parent, parentErr := filepath.EvalSymlinks(filepath.Dir(savePath))
		if parentErr != nil {
			if errors.Is(parentErr, os.ErrNotExist) {
				return unsafe
			}
			return parentErr
		}
		actual = filepath.Join(parent, filepath.Base(savePath))
	} else if err != nil {
		return unsafe
	}
	if actual != filepath.Join(canonicalRoot, name) {
		return unsafe
	}
	return nil
}
