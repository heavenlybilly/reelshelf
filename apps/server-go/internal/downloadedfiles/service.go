package downloadedfiles

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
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
	return &Service{
		DB: db, source: source, storage: guard, gate: gate, ctx: ctx,
		scheduleWake: make(chan struct{}, 1),
	}, nil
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

func downloadsStorageCode(err error) string {
	if errors.Is(err, storage.ErrPathOutsideMount) {
		return "DOWNLOADS_PATH_OUTSIDE_MOUNT"
	}
	if errors.Is(err, storage.ErrMountIdentityMismatch) {
		return "DOWNLOADS_STORAGE_MISMATCH"
	}
	return "DOWNLOADS_STORAGE_UNAVAILABLE"
}

func downloadsStorageMessage(err error) string {
	switch {
	case errors.Is(err, storage.ErrPathOutsideMount):
		return "Каталог загрузок находится вне обязательной точки монтирования. Существующие записи сохранены."
	case errors.Is(err, storage.ErrMountIdentityMismatch):
		return "Подключено другое хранилище вместо ожидаемого тома загрузок. Существующие записи сохранены."
	default:
		return "Каталог загрузок недоступен. Существующие записи сохранены."
	}
}

func (s *Service) perform(scan *activeScan, operation int64, root string, release func()) {
	if release != nil {
		defer release()
	}
	code := "DOWNLOADS_SCAN_FAILED"
	message := "Не удалось выполнить сканирование каталога загрузок. Существующие записи сохранены."
	stopping := false
	storageFailure := false
	result, scanErr := s.scanFiles(s.ctx, root)
	if scanErr != nil {
		stopping = errors.Is(scanErr, context.Canceled) || errors.Is(scanErr, context.DeadlineExceeded)
		var storageErr *storageUnavailableError
		if errors.As(scanErr, &storageErr) || fileguard.IsStorageError(scanErr) {
			storageFailure = true
			code = downloadsStorageCode(scanErr)
			message = downloadsStorageMessage(scanErr)
		}
		if errors.Is(scanErr, errScanUnsupported) {
			code = "DOWNLOADS_SCAN_UNSUPPORTED"
			message = "Сканирование каталога загрузок не поддерживается на этой платформе. Существующие записи сохранены."
		}
		if stopping {
			code = "SCAN_CANCELLED"
			message = "Сканирование остановлено вместе с сервером."
		}
	} else if s.afterWalk != nil {
		if hookErr := s.afterWalk(s.ctx); hookErr != nil {
			scanErr = hookErr
			stopping = errors.Is(scanErr, context.Canceled) || errors.Is(scanErr, context.DeadlineExceeded)
			if stopping {
				code = "SCAN_CANCELLED"
				message = "Сканирование остановлено вместе с сервером."
			}
		}
	}
	if scanErr == nil {
		if ctxErr := s.ctx.Err(); ctxErr != nil {
			scanErr = ctxErr
			stopping = true
			code = "SCAN_CANCELLED"
			message = "Сканирование остановлено вместе с сервером."
		}
	}
	if scanErr == nil {
		applyErr := Apply(s.DB, applyInput{
			ScanID: scan.id, RootIdentity: result.RootIdentity, Files: result.Files,
			Failures: result.Failures, SnapshotReconciled: result.SnapshotReconciled,
		})
		if applyErr != nil {
			scanErr = applyErr
			code = "DOWNLOAD_RECONCILIATION_FAILED"
			message = "Не удалось применить результаты сканирования. Существующие записи сохранены."
		}
	}

	if scanErr != nil {
		s.failScan(scan.id, operation, code, scanErr, message, storageFailure && !stopping, stopping)
		scan.err = scanErr
	} else if len(result.Failures) != 0 {
		text := fmt.Sprintf("Сканирование завершено, но не удалось обработать объектов: %d.", len(result.Failures))
		s.finishOperation(operation, "partial", text)
		scan.err = fmt.Errorf("scan completed with %d file errors", len(result.Failures))
	} else {
		s.finishOperation(operation, "completed", nil)
	}

	s.mu.Lock()
	s.scan = nil
	close(scan.done)
	s.mu.Unlock()
}

func (s *Service) failScan(scanID, operation int64, code string, _ error, message string,
	markStorage, stopping bool) {
	tx, err := s.DB.Begin()
	if err != nil {
		fmt.Fprintln(os.Stderr, "downloads scan failure:", err)
		s.finishOperation(operation, "error", "Операция не выполнена.")
		return
	}
	defer tx.Rollback()
	now := time.Now().UTC().UnixMilli()
	if markStorage && !stopping {
		_, err = tx.Exec(`UPDATE downloaded_files SET availability_state = 'storage_unavailable',
			updated_at = ? WHERE trashed_at IS NULL AND availability_state <> 'storage_unavailable'`, now)
	}
	if err == nil {
		_, err = tx.Exec(`UPDATE download_scans SET status = 'failed', completed_at = ?,
			error_count = 1, error_message = ? WHERE id = ? AND status = 'running'`, now, message, scanID)
	}
	if err == nil && !stopping {
		_, err = tx.Exec(`INSERT INTO download_scan_errors (scan_id, relative_path, code, message)
			VALUES (?, '.', ?, ?)`, scanID, code, message)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "downloads scan failure:", err)
	}
	s.finishOperation(operation, "error", "Операция не выполнена.")
}

func (s *Service) finishOperation(id int64, status string, message any) {
	_, err := s.DB.Exec(`UPDATE operation_history SET status = ?, completed_at = ?,
		error_message = ? WHERE id = ?`, status, time.Now().UTC().UnixMilli(), message, id)
	if err != nil {
		fmt.Fprintln(os.Stderr, "downloads scan operation:", err)
	}
}

func (s *Service) setScheduleInterval(interval time.Duration) {
	if interval < 0 {
		interval = 0
	}
	s.scheduleMu.Lock()
	s.interval = interval
	s.scheduleMu.Unlock()
}

// UpdateSchedule изменяет интервал фонового сканирования без перезапуска сервера.
// Нулевой интервал отключает автоматические обходы.
func (s *Service) UpdateSchedule(interval time.Duration) {
	s.setScheduleInterval(interval)
	select {
	case s.scheduleWake <- struct{}{}:
	default:
	}
}

func (s *Service) scheduleDuration() time.Duration {
	s.scheduleMu.Lock()
	defer s.scheduleMu.Unlock()
	return s.interval
}

// Schedule запускает фоновый планировщик до отмены контекста сервиса.
func (s *Service) Schedule(interval time.Duration) {
	s.setScheduleInterval(interval)
	select {
	case <-s.scheduleWake:
	default:
	}
	for {
		delay := s.scheduleDuration()
		var timer *time.Timer
		var tick <-chan time.Time
		if delay > 0 {
			timer = time.NewTimer(delay)
			tick = timer.C
		}
		select {
		case <-s.ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		case <-s.scheduleWake:
			if timer != nil {
				timer.Stop()
			}
		case <-tick:
			if timer != nil {
				timer.Stop()
			}
			if s.ctx.Err() != nil {
				return
			}
			if s.running() == nil {
				if _, err := s.start("scheduled"); err != nil {
					var public *Error
					if !errors.As(err, &public) {
						fmt.Fprintln(os.Stderr, "downloads scan schedule:", err)
					}
				}
			}
		}
	}
}
