package webapp

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"reelshelf/server/internal/fileguard"
	"reelshelf/server/internal/storage"
)

type StorageStatus struct {
	Status  string `json:"status"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type Settings struct {
	MediaPath                    *string        `json:"mediaPath"`
	DownloadsPath                *string        `json:"downloadsPath"`
	SchemaVersion                int            `json:"schemaVersion"`
	Revision                     int            `json:"revision"`
	ScanIntervalSeconds          int            `json:"scanIntervalSeconds"`
	DownloadsScanIntervalSeconds int            `json:"downloadsScanIntervalSeconds"`
	MediaStorage                 *StorageStatus `json:"mediaStorage,omitempty"`
	DownloadsStorage             *StorageStatus `json:"downloadsStorage,omitempty"`
}

func (s *Server) readSettings() (Settings, error) {
	var settings Settings
	err := s.db.QueryRow(`SELECT media_path, downloads_path, schema_version, revision,
		scan_interval_seconds, downloads_scan_interval_seconds
		FROM app_settings WHERE id = 1`).Scan(&settings.MediaPath, &settings.DownloadsPath,
		&settings.SchemaVersion, &settings.Revision, &settings.ScanIntervalSeconds,
		&settings.DownloadsScanIntervalSeconds)
	if err != nil {
		return Settings{}, err
	}
	if settings.SchemaVersion != 1 {
		return Settings{}, &HTTPError{"SETTINGS_VERSION_UNSUPPORTED", "Версия настроек не поддерживается этим приложением.", 500}
	}
	if settings.Revision < 1 || settings.ScanIntervalSeconds < 0 || settings.ScanIntervalSeconds > 86400 ||
		settings.DownloadsScanIntervalSeconds < 0 || settings.DownloadsScanIntervalSeconds > 86400 {
		return Settings{}, &HTTPError{"SETTINGS_INVALID", "Сохранённые настройки повреждены.", 500}
	}
	settings.MediaStorage = s.storageState(settings.MediaPath, true)
	settings.DownloadsStorage = s.storageState(settings.DownloadsPath, false)
	return settings, nil
}

func (s *Server) storageState(path *string, media bool) *StorageStatus {
	prefix := "DOWNLOADS"
	if media {
		prefix = "MEDIA"
	}
	if path == nil || *path == "" {
		return &StorageStatus{Status: "not_configured", Code: prefix + "_NOT_CONFIGURED", Message: "Каталог не настроен."}
	}
	var err error
	if media {
		err = s.storage.CheckMedia(*path)
	} else {
		err = s.storage.CheckDownloads(*path)
	}
	if err != nil {
		if errors.Is(err, storage.ErrPathOutsideMount) {
			return &StorageStatus{Status: "error", Code: prefix + "_PATH_OUTSIDE_MOUNT", Message: "Каталог находится вне обязательной точки монтирования."}
		}
		if errors.Is(err, storage.ErrMountIdentityMismatch) {
			return &StorageStatus{Status: "error", Code: prefix + "_STORAGE_MISMATCH", Message: "Подключено другое хранилище вместо ожидаемого тома."}
		}
		return &StorageStatus{Status: "error", Code: prefix + "_STORAGE_UNAVAILABLE", Message: "Обязательное хранилище недоступно. Проверьте точку монтирования."}
	}
	return &StorageStatus{Status: "ok", Code: prefix + "_AVAILABLE", Message: "Хранилище доступно."}
}

/*
 * Смена корня медиатеки или загрузок запрещена, пока выполняются сканирование,
 * импорт или файловая операция, а также пока существуют записи медиатеки,
 * корзины либо незавершённые задачи Transmission. Относительные пути
 * медиафайлов хранятся относительно старого корня, поэтому их нельзя
 * молча переинтерпретировать внутри нового каталога. Для пустой библиотеки и
 * первоначальной настройки смена пути разрешена.
 */
func (s *Server) changePath(media bool) endpoint {
	return func(w http.ResponseWriter, r *http.Request) (any, error) {
		var body struct {
			MediaPath     string `json:"mediaPath"`
			DownloadsPath string `json:"downloadsPath"`
			Revision      int    `json:"revision"`
		}
		if err := decode(w, r, &body); err != nil {
			return nil, err
		}
		target, column := body.DownloadsPath, "downloads_path"
		if media {
			target, column = body.MediaPath, "media_path"
		}
		if len(target) == 0 || len(target) > 4096 || body.Revision < 1 {
			return nil, invalidRequest()
		}
		if _, err := s.readSettings(); err != nil {
			return nil, err
		}
		resolved, err := s.resolveDirectory(target, media)
		if err != nil {
			return nil, err
		}
		release, ok := s.library.Gate().TryAcquire()
		if !ok {
			return nil, pathChangeInProgress()
		}
		defer release()
		if running, err := s.runningLibraryOperation(); err != nil {
			return nil, err
		} else if running {
			return nil, pathChangeInProgress()
		}
		tx, err := s.db.Begin()
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		var mediaPath, downloadsPath sql.NullString
		var revision, schemaVersion int
		if err := tx.QueryRow(`SELECT media_path, downloads_path, revision, schema_version
			FROM app_settings WHERE id = 1`).Scan(&mediaPath, &downloadsPath, &revision, &schemaVersion); err != nil {
			return nil, err
		}
		if schemaVersion != 1 || revision < 1 {
			return nil, &HTTPError{"SETTINGS_VERSION_UNSUPPORTED", "Версия настроек не поддерживается этим приложением.", 500}
		}
		if revision != body.Revision {
			return nil, &HTTPError{"SETTINGS_CONFLICT", "Настройки уже изменены. Обновите данные.", 409}
		}
		other := downloadsPath
		current := mediaPath
		if !media {
			other = mediaPath
			current = downloadsPath
		}
		if other.Valid && strings.TrimSpace(other.String) != "" {
			if pathsOverlap(resolved, canonicalComparisonPath(other.String)) {
				return nil, &HTTPError{
					"STORAGE_PATHS_OVERLAP",
					"Каталоги медиатеки и загрузок не должны совпадать или вкладываться друг в друга.",
					409,
				}
			}
		}
		if !current.Valid || canonicalComparisonPath(current.String) != resolved {
			if err := s.validatePathChangeData(tx, media); err != nil {
				return nil, err
			}
			if err := s.checkTransmissionRootChange(r.Context(), current.String, resolved); err != nil {
				return nil, err
			}
		}
		row, err := tx.Exec("UPDATE app_settings SET "+column+" = ?, revision = revision + 1 WHERE id = 1 AND revision = ? AND schema_version = 1", resolved, body.Revision)
		if err != nil {
			return nil, err
		}
		count, err := row.RowsAffected()
		if err != nil {
			return nil, err
		}
		if count != 1 {
			return nil, &HTTPError{"SETTINGS_CONFLICT", "Настройки уже изменены. Обновите данные.", 409}
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return s.readSettings()
	}
}

func pathChangeInProgress() error {
	return &HTTPError{
		"OPERATION_IN_PROGRESS",
		"Дождитесь завершения сканирования, импорта или файловой операции и повторите изменение пути.",
		409,
	}
}

func (s *Server) runningLibraryOperation() (bool, error) {
	var kind string
	err := s.db.QueryRow(`SELECT type FROM operation_history
		WHERE status = 'running'
			OR (status = 'partial' AND phase IN ('prepared', 'db_applied', 'ambiguous'))
		LIMIT 1`).Scan(&kind)
	if err == nil {
		return kind != "", nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	var scanID int64
	err = s.db.QueryRow("SELECT id FROM library_scans WHERE status = 'running' LIMIT 1").Scan(&scanID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

/*
 * Смена корня проверяет только данные и связи соответствующего домена.
 * Обычные файлы медиатеки не блокируют независимую смену корня загрузок, и
 * наоборот, если относящиеся к изменяемому корню проверки пройдены. Активные
 * legacy-задачи и незавершённые импорты сохраняют прежние ограничения, а
 * записи индекса/корзины и ссылки загрузок не удаляются ради смены пути.
 */
func (s *Server) validatePathChangeData(tx *sql.Tx, media bool) error {
	var activeJobs int
	if err := tx.QueryRow(`SELECT count(*) FROM legacy_download_jobs WHERE status<>'completed' OR add_pending<>0`).
		Scan(&activeJobs); err != nil {
		return err
	}
	var activeImports int
	if err := tx.QueryRow(`SELECT count(*) FROM file_imports
		WHERE state IN ('queued', 'running', 'partial', 'recovery_required')`).
		Scan(&activeImports); err != nil {
		return err
	}
	if media {
		var files, mediaLinks int
		if err := tx.QueryRow("SELECT count(*) FROM media_files").Scan(&files); err != nil {
			return err
		}
		if err := countUnreleasedRootLinks(tx, "media", &mediaLinks); err != nil {
			return err
		}
		if files > 0 || mediaLinks > 0 {
			return &HTTPError{
				"MEDIA_PATH_NOT_EMPTY",
				"Нельзя изменить корень хранилища: в медиатеке или корзине есть записи о файлах. Очистите корзину и удалите фильмы либо сохраните прежний путь.",
				409,
			}
		}
		if activeJobs > 0 || activeImports > 0 {
			return &HTTPError{
				"MEDIA_PATH_IN_USE",
				"Нельзя изменить каталог медиатеки, пока есть активные загрузки, импорт или задачи Transmission. Завершите текущие операции или проверьте прежние загрузки в истории.",
				409,
			}
		}
		return nil
	}
	var activeTasks int
	if err := tx.QueryRow(`SELECT count(*) FROM torrent_tasks
		WHERE removed_at IS NULL AND operation_state <> 'removed'`).Scan(&activeTasks); err != nil {
		return err
	}
	if activeJobs+activeTasks+activeImports > 0 {
		return &HTTPError{
			"DOWNLOADS_PATH_IN_USE",
			"Нельзя изменить каталог загрузок, пока есть активные или незавершённые задачи загрузок и Transmission. Завершите текущие операции или проверьте прежние загрузки в истории.",
			409,
		}
	}
	var downloadedFiles, downloadLinks int
	if err := tx.QueryRow("SELECT count(*) FROM downloaded_files").Scan(&downloadedFiles); err != nil {
		return err
	}
	if err := countUnreleasedRootLinks(tx, "downloads", &downloadLinks); err != nil {
		return err
	}
	if downloadedFiles > 0 || downloadLinks > 0 {
		return &HTTPError{
			"DOWNLOADS_PATH_NOT_EMPTY",
			"Нельзя изменить корень загрузок: индекс скачанных файлов или корзина содержит записи о файлах или ссылках. Сохраните прежний путь или очистите индекс.",
			409,
		}
	}
	return nil
}

// Confirmed historical links attached to a removed task remain in the journal
// but do not reserve a root. Unattached and live links stay conservative.
func countUnreleasedRootLinks(tx *sql.Tx, kind string, count *int) error {
	return tx.QueryRow(`SELECT count(*) FROM torrent_file_links l LEFT JOIN torrent_tasks t ON t.id=l.task_id WHERE l.root_kind=? AND (t.id IS NULL OR (t.removed_at IS NULL AND t.operation_state<>'removed'))`, kind).Scan(count)
}

// A root change must preserve external torrent references, even if they have
// never been recorded in the local database.
func (s *Server) checkTransmissionRootChange(ctx context.Context, current, target string) error {
	if s.transmission == nil {
		return nil
	}
	snapshot, err := s.transmission.ReadSafetySnapshot(ctx)
	blocked := func() error {
		return &HTTPError{"STORAGE_PATH_IN_USE", "Не удалось подтвердить независимость каталога от задач Transmission.", 409}
	}
	if err != nil || !snapshot.IncompleteDirKnown {
		return blocked()
	}
	overlaps := func(candidate string) bool {
		if !filepath.IsAbs(candidate) {
			return true
		}
		resolved := canonicalComparisonPath(candidate)
		return pathsOverlap(resolved, target) || (current != "" && pathsOverlap(resolved, canonicalComparisonPath(current)))
	}
	if snapshot.IncompleteDirEnabled && overlaps(snapshot.IncompleteDir) {
		return blocked()
	}
	for _, torrent := range snapshot.Torrents {
		if !filepath.IsAbs(torrent.DownloadDir) {
			return blocked()
		}
		if len(torrent.Files) == 0 && overlaps(torrent.DownloadDir) {
			return blocked()
		}
		for _, file := range torrent.Files {
			if _, err := fileguard.ValidateRelativePath(file.Name); err != nil {
				return blocked()
			}
			if overlaps(filepath.Join(torrent.DownloadDir, filepath.FromSlash(file.Name))) {
				return blocked()
			}
		}
	}
	return nil
}

func canonicalComparisonPath(path string) string {
	path = filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	if parent, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		return filepath.Join(parent, filepath.Base(path))
	}
	return path
}

func pathsOverlap(a, b string) bool {
	return a == b || pathInsideDir(a, b) || pathInsideDir(b, a)
}

func pathInsideDir(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	return err == nil && rel != "." && filepath.IsLocal(rel)
}

func (s *Server) directoryError(path string, media bool) *HTTPError {
	var storageErr error
	if media {
		storageErr = s.storage.CheckMedia(path)
	} else {
		storageErr = s.storage.CheckDownloads(path)
	}
	if storageErr != nil {
		prefix := "DOWNLOADS"
		if media {
			prefix = "MEDIA"
		}
		if errors.Is(storageErr, storage.ErrPathOutsideMount) {
			return &HTTPError{prefix + "_PATH_OUTSIDE_MOUNT", "Выбранный путь находится вне обязательной точки монтирования.", 409}
		}
		if errors.Is(storageErr, storage.ErrMountIdentityMismatch) {
			return &HTTPError{prefix + "_STORAGE_MISMATCH", "Подключено другое хранилище вместо ожидаемого тома.", 503}
		}
		return &HTTPError{prefix + "_STORAGE_UNAVAILABLE", "Обязательное хранилище недоступно. Проверьте точку монтирования.", 503}
	}
	info, err := os.Stat(path)
	if err == nil && !info.IsDir() {
		code := "DOWNLOADS_NOT_DIRECTORY"
		if media {
			code = "MEDIA_NOT_DIRECTORY"
		}
		return &HTTPError{code, "Выбранный путь должен указывать на каталог.", 400}
	}
	if err == nil {
		err = syscall.Access(path, 7)
	}
	if err == nil {
		return nil
	}
	if !media {
		return &HTTPError{"DOWNLOADS_UNAVAILABLE", "Каталог загрузок не найден или недоступен для чтения и записи.", 400}
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		return &HTTPError{"MEDIA_NOT_FOUND", "Каталог медиатеки не найден.", 400}
	case errors.Is(err, os.ErrPermission):
		return &HTTPError{"MEDIA_ACCESS_DENIED", "Недостаточно прав доступа к каталогу медиатеки.", 400}
	default:
		return &HTTPError{"MEDIA_UNAVAILABLE", "Каталог медиатеки недоступен.", 400}
	}
}

func (s *Server) resolveDirectory(path string, media bool) (string, error) {
	path = strings.TrimSpace(path)
	if !filepath.IsAbs(path) {
		if media {
			return "", &HTTPError{"MEDIA_PATH_NOT_ABSOLUTE", "Укажите абсолютный путь к каталогу медиатеки.", 400}
		}
		return "", &HTTPError{"DOWNLOADS_PATH_NOT_ABSOLUTE", "Укажите абсолютный путь к каталогу загрузок.", 400}
	}
	if canonical, err := filepath.EvalSymlinks(path); err == nil {
		path = canonical
	}
	if filepath.Dir(path) == path {
		if media {
			return "", &HTTPError{"MEDIA_PATH_UNSAFE", "Корень файловой системы нельзя использовать как медиатеку.", 400}
		}
		return "", &HTTPError{"DOWNLOADS_PATH_UNSAFE", "Корень файловой системы нельзя использовать как каталог загрузок.", 400}
	}
	if err := s.directoryError(path, media); err != nil {
		return "", err
	}
	if err := checkDirectoryCapabilities(path, media); err != nil {
		return "", err
	}
	return path, nil
}

/*
 * Проверка записи и создания жёсткой ссылки выполняется временными файлами в
 * самом проверяемом каталоге и сразу их удаляет. Права и содержимое
 * существующих пользовательских файлов не изменяются.
 */
func checkDirectoryCapabilities(path string, media bool) error {
	prefix := "DOWNLOADS"
	if media {
		prefix = "MEDIA"
	}
	fail := func(err error) error {
		switch {
		case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
			return &HTTPError{prefix + "_NO_SPACE", "На выбранном диске недостаточно свободного места.", 507}
		case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
			return &HTTPError{prefix + "_ACCESS_DENIED", "Недостаточно прав для записи и создания жёстких ссылок в выбранном каталоге. Проверьте права, UMask и общую группу ReelShelf и Transmission.", 403}
		case errors.Is(err, syscall.EOPNOTSUPP), errors.Is(err, syscall.EXDEV):
			return &HTTPError{prefix + "_HARDLINK_UNSUPPORTED", "Файловая система выбранного каталога не поддерживает создание жёстких ссылок.", 409}
		default:
			return &HTTPError{prefix + "_UNAVAILABLE", "Не удалось проверить запись и создание жёстких ссылок в выбранном каталоге.", 400}
		}
	}
	file, err := os.CreateTemp(path, ".reelshelf-access-*")
	if err != nil {
		return fail(err)
	}
	name := file.Name()
	closeErr := file.Close()
	if closeErr != nil {
		_ = os.Remove(name)
		return fail(closeErr)
	}
	defer os.Remove(name)
	link := name + ".link"
	if err := os.Link(name, link); err != nil {
		return fail(err)
	}
	_ = os.Remove(link)
	if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail(err)
	}
	return nil
}

func (s *Server) readiness(w http.ResponseWriter, _ *http.Request) {
	settings, err := s.readSettings()
	database := "ok"
	if err != nil {
		database = "error"
	}
	media := &HTTPError{"MEDIA_NOT_CONFIGURED", "Каталог медиатеки не настроен. Укажите путь в настройках.", 400}
	if settings.MediaPath != nil {
		media = s.directoryError(*settings.MediaPath, true)
	}
	check := object{"status": "ok", "code": "MEDIA_AVAILABLE", "message": "Каталог медиатеки доступен."}
	if media != nil {
		check = object{"status": "error", "code": media.Code, "message": media.Message}
	}
	downloadsCheck := object{"status": "not_configured", "code": "DOWNLOADS_NOT_CONFIGURED", "message": "Каталог загрузок не настроен."}
	var downloadsErr *HTTPError
	if settings.DownloadsPath != nil {
		downloadsErr = s.directoryError(*settings.DownloadsPath, false)
		if downloadsErr != nil {
			downloadsCheck = object{"status": "error", "code": downloadsErr.Code, "message": downloadsErr.Message}
		} else {
			downloadsCheck = object{"status": "ok", "code": "DOWNLOADS_AVAILABLE", "message": "Каталог загрузок доступен."}
		}
	}
	stopping := s.ctx.Err() != nil
	status, code := "not_ready", 503
	if database == "ok" && media == nil && downloadsErr == nil && !stopping {
		status, code = "ready", 200
	}
	writeJSON(w, code, object{"status": status, "database": database, "media": check, "downloads": downloadsCheck, "shuttingDown": stopping})
}

func (s *Server) changeDownloadsScanInterval(w http.ResponseWriter, r *http.Request) (any, error) {
	var body struct {
		IntervalSeconds int `json:"intervalSeconds"`
		Revision        int `json:"revision"`
	}
	if err := decode(w, r, &body); err != nil {
		return nil, err
	}
	if body.IntervalSeconds < 0 || body.IntervalSeconds > 86400 || body.Revision < 1 {
		return nil, invalidRequest()
	}
	if _, err := s.readSettings(); err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var revision, schemaVersion int
	if err := tx.QueryRow(`SELECT revision, schema_version FROM app_settings WHERE id = 1`).
		Scan(&revision, &schemaVersion); err != nil {
		return nil, err
	}
	if schemaVersion != 1 || revision < 1 {
		return nil, &HTTPError{"SETTINGS_VERSION_UNSUPPORTED", "Версия настроек не поддерживается этим приложением.", 500}
	}
	if revision != body.Revision {
		return nil, &HTTPError{"SETTINGS_CONFLICT", "Настройки уже изменены. Обновите данные.", 409}
	}
	row, err := tx.Exec(`UPDATE app_settings
		SET downloads_scan_interval_seconds = ?, revision = revision + 1
		WHERE id = 1 AND revision = ? AND schema_version = 1`, body.IntervalSeconds, body.Revision)
	if err != nil {
		return nil, err
	}
	count, err := row.RowsAffected()
	if err != nil {
		return nil, err
	}
	if count != 1 {
		return nil, &HTTPError{"SETTINGS_CONFLICT", "Настройки уже изменены. Обновите данные.", 409}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if s.downloaded != nil {
		s.downloaded.UpdateSchedule(time.Duration(body.IntervalSeconds) * time.Second)
	}
	return s.readSettings()
}
