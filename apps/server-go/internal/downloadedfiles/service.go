package downloadedfiles

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"reelshelf/server/internal/fileguard"
	"reelshelf/server/internal/oplock"
	"reelshelf/server/internal/storage"
)

type activeScan struct {
	id        int64
	done      chan struct{}
	err       error
	operation int64
	root      string
}

type Service struct {
	DB      *sql.DB
	source  fileguard.TorrentSource
	storage *storage.Guard
	gate    *oplock.Gate
	ctx     context.Context

	mu          sync.Mutex
	scan        *activeScan
	scanStartMu sync.Mutex

	scheduleMu   sync.Mutex
	scheduleWake chan struct{}
	interval     time.Duration

	// Хуки используются тестами для детерминированной проверки отмены,
	// конкурентного запуска и подмены путей; в рабочем режиме всегда nil.
	afterWalk           func(context.Context) error
	beforeOpenDirectory func(relative string)
	beforeVerify        func(relative string)
}

/*
 * New создаёт сервис независимого индекса скачанных файлов. Незавершённые
 * сканирования предыдущего запуска помечаются ошибкой, чтобы не оставаться в
 * состоянии running и не блокировать координацию операций.
 */
func New(ctx context.Context, db *sql.DB, source fileguard.TorrentSource, guard *storage.Guard,
	gate *oplock.Gate) (*Service, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if gate == nil {
		gate = oplock.New()
	}
	now := time.Now().UTC().UnixMilli()
	if _, err := db.Exec(`UPDATE download_scans SET status = 'failed', completed_at = ?,
		error_count = error_count + 1, error_message = 'Сканирование прервано перезапуском сервера.'
		WHERE status = 'running'`, now); err != nil {
		return nil, err
	}
	if _, err := db.Exec(`UPDATE operation_history SET status = 'error', completed_at = ?,
		error_message = 'Операция прервана перезапуском сервера.'
		WHERE type = 'download_scan' AND status = 'running'`, now); err != nil {
		return nil, err
	}
	svc := &Service{
		DB: db, source: source, storage: guard, gate: gate, ctx: ctx,
		scheduleWake: make(chan struct{}, 1),
	}
	if err := svc.RecoverInterrupted(); err != nil {
		return nil, err
	}
	return svc, nil
}

func (s *Service) acquireOperation() (func(), error) {
	if s.ctx.Err() != nil {
		return nil, apiError("SERVER_STOPPING", "Сервер завершает работу.", 503)
	}
	release, err := s.gate.Acquire(s.ctx)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, apiError("SERVER_STOPPING", "Сервер завершает работу.", 503)
		}
		return nil, err
	}
	return release, nil
}

func (s *Service) downloadsRoot(ctx context.Context) (string, error) {
	var root string
	err := s.DB.QueryRowContext(ctx, "SELECT coalesce(downloads_path, '') FROM app_settings WHERE id = 1").Scan(&root)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(root) == "" || !filepath.IsAbs(root) {
		return "", apiError("DOWNLOADS_NOT_CONFIGURED",
			"Каталог загрузок не настроен. Укажите абсолютный путь в настройках.", 409)
	}
	return root, nil
}

func (s *Service) running() *activeScan {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scan
}

func (s *Service) start(trigger string) (*activeScan, error) {
	if active := s.running(); active != nil {
		return active, nil
	}
	release, err := s.acquireOperation()
	if err != nil {
		return nil, err
	}
	if err := s.recoverPendingLocked(true); err != nil {
		release()
		return nil, err
	}
	s.scanStartMu.Lock()
	defer s.scanStartMu.Unlock()
	if active := s.running(); active != nil {
		release()
		return active, nil
	}
	scan, err := s.prepareScan(trigger)
	if err != nil {
		release()
		return nil, err
	}
	go s.perform(scan, scan.operation, scan.root, release)
	return scan, nil
}

func (s *Service) prepareScan(trigger string) (*activeScan, error) {
	if s.ctx.Err() != nil {
		return nil, apiError("SERVER_STOPPING", "Сервер завершает работу.", 503)
	}
	root, err := s.downloadsRoot(s.ctx)
	if err != nil {
		return nil, err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := time.Now().UTC().UnixMilli()
	result, err := tx.Exec(`INSERT INTO download_scans
		(status, trigger, started_at, discovered_files, added_files, changed_files, missing_files, error_count)
		VALUES ('running', ?, ?, 0, 0, 0, 0, 0)`, trigger, now)
	if err != nil {
		return nil, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}
	title := "Сканирование скачанных файлов"
	if trigger == "scheduled" {
		title = "Фоновое сканирование скачанных файлов"
	}
	row, err := tx.Exec(`INSERT INTO operation_history (type, title, target, status, created_at)
		VALUES ('download_scan', ?, NULL, 'running', ?)`, title, now)
	if err != nil {
		return nil, err
	}
	operation, err := row.LastInsertId()
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	scan := &activeScan{id: id, done: make(chan struct{}), operation: operation, root: root}
	s.mu.Lock()
	s.scan = scan
	s.mu.Unlock()
	return scan, nil
}

// StartScan запускает ручное или периодическое сканирование и возвращает ID
// записи истории. Если обход уже выполняется, возвращается его ID.
func (s *Service) StartScan(trigger string) (int64, error) {
	if trigger != "manual" && trigger != "scheduled" {
		return 0, apiError("VALIDATION_ERROR", "Неизвестный триггер сканирования.", 400)
	}
	scan, err := s.start(trigger)
	if err != nil {
		return 0, err
	}
	return scan.id, nil
}

// WaitForScan дожидается текущего обхода (если он есть) и выполняет новый.
func (s *Service) WaitForScan(trigger string) error {
	if trigger != "manual" && trigger != "scheduled" {
		return apiError("VALIDATION_ERROR", "Неизвестный триггер сканирования.", 400)
	}
	if active := s.running(); active != nil {
		<-active.done
	}
	scan, err := s.start(trigger)
	if err != nil {
		return err
	}
	<-scan.done
	return scan.err
}

func (s *Service) Drain() {
	if active := s.running(); active != nil {
		<-active.done
	}
}
