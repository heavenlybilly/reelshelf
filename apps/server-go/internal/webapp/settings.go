package webapp

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type Settings struct {
	MediaPath           *string `json:"mediaPath"`
	DownloadsPath       *string `json:"downloadsPath"`
	SchemaVersion       int     `json:"schemaVersion"`
	Revision            int     `json:"revision"`
	ScanIntervalSeconds int     `json:"scanIntervalSeconds"`
}

func (s *Server) readSettings() (Settings, error) {
	var settings Settings
	err := s.db.QueryRow(`SELECT media_path, downloads_path, schema_version, revision, scan_interval_seconds
		FROM app_settings WHERE id = 1`).Scan(&settings.MediaPath, &settings.DownloadsPath,
		&settings.SchemaVersion, &settings.Revision, &settings.ScanIntervalSeconds)
	if err != nil {
		return Settings{}, err
	}
	if settings.SchemaVersion != 1 {
		return Settings{}, &HTTPError{"SETTINGS_VERSION_UNSUPPORTED", "Версия настроек не поддерживается этим приложением.", 500}
	}
	if settings.Revision < 1 || settings.ScanIntervalSeconds < 0 || settings.ScanIntervalSeconds > 86400 {
		return Settings{}, &HTTPError{"SETTINGS_INVALID", "Сохранённые настройки повреждены.", 500}
	}
	return settings, nil
}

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
		resolved, err := resolveDirectory(target, media)
		if err != nil {
			return nil, err
		}
		row, err := s.db.Exec("UPDATE app_settings SET "+column+" = ?, revision = revision + 1 WHERE id = 1 AND revision = ? AND schema_version = 1", resolved, body.Revision)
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
		return s.readSettings()
	}
}

func directoryError(path string, media bool) *HTTPError {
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

func resolveDirectory(path string, media bool) (string, error) {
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
	if err := directoryError(path, media); err != nil {
		return "", err
	}
	return path, nil
}

func (s *Server) readiness(w http.ResponseWriter, _ *http.Request) {
	settings, err := s.readSettings()
	database := "ok"
	if err != nil {
		database = "error"
	}
	media := &HTTPError{"MEDIA_NOT_CONFIGURED", "Каталог медиатеки не настроен. Укажите путь в настройках.", 400}
	if settings.MediaPath != nil {
		media = directoryError(*settings.MediaPath, true)
	}
	check := object{"status": "ok", "code": "MEDIA_AVAILABLE", "message": "Каталог медиатеки доступен."}
	if media != nil {
		check = object{"status": "error", "code": media.Code, "message": media.Message}
	}
	stopping := s.ctx.Err() != nil
	status, code := "not_ready", 503
	if database == "ok" && media == nil && !stopping {
		status, code = "ready", 200
	}
	writeJSON(w, code, object{"status": status, "database": database, "media": check, "shuttingDown": stopping})
}
