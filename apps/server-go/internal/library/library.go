package library

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"reelshelf/server/internal/oplock"
)

type Service = service

func New(ctx context.Context, db *sql.DB, tmdb bool, notify func(string)) (*Service, error) {
	if _, err := db.Exec(`UPDATE library_scans SET status = 'failed', completed_at = ?,
		error_count = error_count + 1, error_message = 'Сканирование прервано перезапуском сервера.'
		WHERE status = 'running'`, time.Now().UnixMilli()); err != nil {
		return nil, err
	}
	return &service{db: db, ctx: ctx, tmdb: tmdb, events: notify, gate: oplock.New()}, nil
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
		return s.rename(id, movie, true, 0)
	case "rename":
		release, err := s.acquireGuardedOperation()
		if err != nil {
			return nil, err
		}
		defer release()
		return s.withHistory("rename", "Переименование фильма", id, func(operation int64) (any, error) {
			return s.rename(id, movie, false, operation)
		})
	case "trash":
		release, err := s.acquireGuardedOperation()
		if err != nil {
			return nil, err
		}
		defer release()
		return s.withHistory("trash", "Перемещение в корзину", id, func(operation int64) (any, error) {
			return s.moveToTrash(id, operation)
		})
	case "read-trash":
		return s.trashState()
	case "restore":
		release, err := s.acquireGuardedOperation()
		if err != nil {
			return nil, err
		}
		defer release()
		return s.withHistory("restore", "Восстановление фильма", id, func(operation int64) (any, error) {
			return s.restore(id, operation)
		})
	case "delete":
		release, err := s.acquireGuardedOperation()
		if err != nil {
			return nil, err
		}
		defer release()
		return s.withHistory("delete", "Окончательное удаление", id, func(operation int64) (any, error) {
			return s.delete(id, operation)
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

/*
 * WaitForScanLocked выполняет сканирование внутри уже удерживаемой общей
 * блокировки. Он используется импортом загрузки: импорт должен атомарно
 * удерживать блокировку от переноса файла до подтверждения записи в SQLite,
 * а вызов обычного WaitForScan попытался бы повторно захватить ту же
 * блокировку и создал бы взаимную блокировку.
 */
func (s *service) WaitForScanLocked() error {
	if active := s.running(); active != nil {
		<-active.done
	}
	scan, err := s.startLocked("scheduled")
	if err != nil {
		return err
	}
	<-scan.done
	return scan.err
}

// Gate returns the shared filesystem-operation gate. Downloads use the same
// gate so imports, scans and library mutations cannot overlap.
func (s *service) Gate() *oplock.Gate { return s.gate }
