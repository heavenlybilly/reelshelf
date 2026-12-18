package library

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type Service = service

func New(ctx context.Context, db *sql.DB, tmdb bool, notify func(string)) (*Service, error) {
	if _, err := db.Exec(`UPDATE library_scans SET status = 'failed', completed_at = ?,
		error_count = error_count + 1, error_message = 'Сканирование прервано перезапуском сервера.'
		WHERE status = 'running'`, time.Now().UnixMilli()); err != nil {
		return nil, err
	}
	return &service{db: db, ctx: ctx, tmdb: tmdb, events: notify}, nil
}

func (s *service) Execute(action string, id int64, movie MovieInput) (any, error) {
	switch action {
	case "read-library":
		return s.state()
	case "start-scan":
		scan, err := s.start("manual")
		if err != nil {
			return nil, err
		}
		return map[string]any{"accepted": true, "scanId": scan.id}, nil
	case "save-movie":
		return s.saveMovie(id, movie)
	case "read-file":
		return s.readFile(id)
	case "preview-rename":
		return s.rename(id, movie, true)
	case "rename":
		return s.withHistory("rename", "Переименование фильма", id, func() (any, error) {
			return s.rename(id, movie, false)
		})
	case "trash":
		return s.withHistory("trash", "Перемещение в корзину", id, func() (any, error) {
			return s.moveToTrash(id)
		})
	case "read-trash":
		return s.trashState()
	case "restore":
		return s.withHistory("restore", "Восстановление фильма", id, func() (any, error) {
			return s.restore(id)
		})
	case "delete":
		return s.withHistory("delete", "Окончательное удаление", id, func() (any, error) {
			return s.delete(id)
		})
	default:
		return nil, errors.New("unknown library action")
	}
}

func (s *service) Schedule(interval time.Duration) { s.schedule(interval) }

func (s *service) Drain() {
	if active := s.running(); active != nil {
		<-active.done
	}
}

func (s *service) WaitForScan() error {
	if active := s.running(); active != nil {
		<-active.done
	}
	scan, err := s.start("scheduled")
	if err != nil {
		return err
	}
	<-scan.done
	// perform записывает итог до закрытия done, поэтому после получения
	// сигнала результат сканирования полностью определён.
	return scan.err
}
