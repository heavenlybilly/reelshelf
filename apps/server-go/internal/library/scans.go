package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"reelshelf/server/internal/mediascan"
	"reelshelf/server/internal/oplock"
	"reelshelf/server/internal/reconciliation"
	"reelshelf/server/internal/storage"
)

type activeScan struct {
	id        int64
	done      chan struct{}
	err       error
	operation int64
	root      string
}

type service struct {
	db          *sql.DB
	ctx         context.Context
	tmdb        bool
	mu          sync.Mutex
	scan        *activeScan
	scanStartMu sync.Mutex
	events      func(string)
	storage     *storage.Guard
	gate        *oplock.Gate
}

func (s *service) SetStorage(guard *storage.Guard) {
	s.storage = guard
}

func mediaStorageError(err error) error {
	if errors.Is(err, storage.ErrPathOutsideMount) {
		return &apiError{"MEDIA_PATH_OUTSIDE_MOUNT", "Каталог медиатеки находится вне обязательной точки монтирования.", 409}
	}
	if errors.Is(err, storage.ErrMountIdentityMismatch) {
		return fmt.Errorf("%w: %w", &apiError{"MEDIA_STORAGE_MISMATCH", "Подключено другое хранилище вместо ожидаемого тома медиатеки.", 503}, err)
	}
	return fmt.Errorf("%w: %w", &apiError{"MEDIA_STORAGE_UNAVAILABLE", "Обязательное хранилище медиатеки недоступно. Проверьте точку монтирования.", 503}, err)
}

func (s *service) checkMediaStorage(path string) error {
	if s.storage == nil {
		return nil
	}
	if err := s.storage.CheckMedia(path); err != nil {
		return mediaStorageError(err)
	}
	return nil
}

func (s *service) checkMediaTree(path string) error {
	if s.storage == nil {
		return nil
	}
	if err := s.storage.CheckMediaTree(path); err != nil {
		return mediaStorageError(err)
	}
	return nil
}

func (s *service) mediaRoot() (string, error) {
	var root sql.NullString
	err := s.db.QueryRow("SELECT media_path FROM app_settings WHERE id = 1").Scan(&root)
	return root.String, err
}

/*
 * Сканирование и любое изменение файлов медиатеки или их записей в SQLite
 * выполняются под одной общей блокировкой. Блокировка удерживается от чтения
 * настроек и обхода каталога до применения результата транзакцией SQLite и
 * завершения операции, поэтому устаревший снимок файловой системы не может
 * быть применён поверх уже выполненного переименования, переноса в корзину,
 * восстановления, удаления или импорта.
 */
func (s *service) acquireOperation() (func(), error) {
	if s.ctx.Err() != nil {
		return nil, &apiError{"SERVER_STOPPING", "Сервер завершает работу.", 503}
	}
	release, err := s.gate.Acquire(s.ctx)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, &apiError{"SERVER_STOPPING", "Сервер завершает работу.", 503}
		}
		return nil, err
	}
	return release, nil
}

// acquireGuardedOperation захватывает общую блокировку и до начала новой
// операции завершает отложенное восстановление, чтобы сканирование или
// изменение файлов не увидели промежуточное состояние прерванной операции.
func (s *service) acquireGuardedOperation() (func(), error) {
	release, err := s.acquireOperation()
	if err != nil {
		return nil, err
	}
	if err := s.recoverPendingLocked(true); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func (s *service) start(trigger string) (*activeScan, error) {
	if active := s.running(); active != nil {
		return active, nil
	}
	// Не удерживаем scanStartMu во время ожидания общей блокировки:
	// импорт, уже удерживающий её, вызывает WaitForScanLocked, которому нужен
	// тот же scanStartMu. Иначе ожидание образовало бы взаимную блокировку.
	release, err := s.acquireGuardedOperation()
	if err != nil {
		return nil, err
	}
	s.scanStartMu.Lock()
	defer s.scanStartMu.Unlock()
	if active := s.running(); active != nil {
		release()
		return active, nil
	}
	scan, err := s.prepareScan(trigger, release)
	if err != nil {
		release()
		return nil, err
	}
	go s.perform(scan, scan.operation, scan.root, release)
	return scan, nil
}

func (s *service) startLocked(trigger string) (*activeScan, error) {
	if err := s.recoverPendingLocked(true); err != nil {
		return nil, err
	}
	s.scanStartMu.Lock()
	defer s.scanStartMu.Unlock()
	if active := s.running(); active != nil {
		return active, nil
	}
	if s.ctx.Err() != nil {
		return nil, &apiError{"SERVER_STOPPING", "Сервер завершает работу.", 503}
	}
	scan, err := s.prepareScan(trigger, nil)
	if err != nil {
		return nil, err
	}
	go s.perform(scan, scan.operation, scan.root, nil)
	return scan, nil
}

func (s *service) prepareScan(trigger string, release func()) (*activeScan, error) {
	if s.ctx.Err() != nil {
		return nil, &apiError{"SERVER_STOPPING", "Сервер завершает работу.", 503}
	}
	root, err := s.mediaRoot()
	if err != nil {
		return nil, err
	}
	if root == "" {
		return nil, &apiError{"MEDIA_NOT_CONFIGURED", "Каталог медиатеки не настроен. Укажите путь в настройках.", 409}
	}
	if err := s.checkMediaTree(root); err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	row, err := tx.Exec(`INSERT INTO library_scans
		(status, trigger, started_at, added_files, changed_files, removed_files, discovered_files, error_count)
		VALUES ('running', ?, ?, 0, 0, 0, 0, 0)`, trigger, now)
	if err != nil {
		return nil, err
	}
	id, err := row.LastInsertId()
	if err != nil {
		return nil, err
	}
	title := "Сканирование медиатеки"
	if trigger == "scheduled" {
		title = "Фоновое сканирование"
	}
	operation, err := beginOperation(tx, "scan", title, nil)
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

func (s *service) running() *activeScan {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scan
}

func (s *service) perform(scan *activeScan, operation int64, root string, release func()) {
	if release != nil {
		defer release()
	}
	var result mediascan.Result
	var err error
	code := "SCAN_FILE_UNAVAILABLE"
	if storageErr := s.checkMediaTree(root); storageErr != nil {
		err = storageErr
		code = "MEDIA_STORAGE_UNAVAILABLE"
	} else {
		result, err = scanFiles(s.ctx, root)
	}
	// Publish the terminal status before accepting another scan.
	s.mu.Lock()
	defer s.mu.Unlock()
	defer func() {
		s.scan = nil
		close(scan.done)
	}()
	if err == nil {
		err = s.ctx.Err()
	}
	if err == nil {
		// Хранилище могло отключиться или получить вложенное монтирование во
		// время обхода: результат нельзя применять до повторной проверки дерева
		// и каждого фактически найденного пути.
		if storageErr := s.checkMediaTree(root); storageErr != nil {
			err = storageErr
			code = "MEDIA_STORAGE_UNAVAILABLE"
		} else {
			for path := range result.Discovered {
				if storageErr := s.checkMediaStorage(filepath.Join(root, filepath.FromSlash(path))); storageErr != nil {
					err = storageErr
					code = "MEDIA_STORAGE_UNAVAILABLE"
					break
				}
			}
		}
	}
	if err == nil {
		files := make([]mediascan.File, 0, len(result.Discovered))
		for _, path := range slices.Sorted(maps.Keys(result.Discovered)) {
			files = append(files, result.Discovered[path])
		}
		err = reconciliation.ApplyDB(s.db, reconciliation.Input{ScanID: scan.id, Files: files, Errors: result.Failures})
		code = "MEDIA_RECONCILIATION_FAILED"
	}
	if err != nil {
		scan.err = err
		s.failScan(scan.id, operation, code, err)
		return
	}
	if len(result.Failures) != 0 {
		message := fmt.Sprintf("Сканирование завершено, но не удалось обработать объектов: %d.", len(result.Failures))
		// Частичный обход не подтверждает полноту библиотеки: вызывающая
		// сторона должна увидеть ошибку и не удалять исходные данные.
		scan.err = fmt.Errorf("scan completed with %d file errors", len(result.Failures))
		s.finishOperation(operation, "partial", message)
	} else {
		s.finishOperation(operation, "completed", nil)
	}
	if s.tmdb && s.ctx.Err() == nil {
		s.events("matchPending")
	}
}

func scanFiles(ctx context.Context, root string) (mediascan.Result, error) {
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return mediascan.Result{}, err
	}
	return mediascan.Scan(ctx, canonical)
}

func (s *service) failScan(id, operation int64, code string, cause error) {
	message := "Каталог медиатеки недоступен. Существующие записи сохранены."
	stopping := errors.Is(cause, context.Canceled)
	if stopping {
		message = "Сканирование остановлено вместе с сервером."
	}
	tx, err := s.db.Begin()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	defer tx.Rollback()
	_, err = tx.Exec(`UPDATE library_scans SET status = 'failed', completed_at = ?, error_count = 1,
		error_message = ? WHERE id = ?`, time.Now().UnixMilli(), message, id)
	if err == nil && !stopping {
		var pathErr *os.PathError
		if errors.As(cause, &pathErr) && errors.Is(pathErr, os.ErrNotExist) {
			code = "ENOENT"
		}
		_, err = tx.Exec(`INSERT INTO library_scan_errors (scan_id, relative_path, code, message)
			VALUES (?, '.', ?, ?)`, id, code, message)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	s.finishOperation(operation, "error", "Операция не выполнена.")
}

func (s *service) schedule(interval time.Duration) {
	if interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			if s.running() == nil {
				_, err := s.start("scheduled")
				var expected *apiError
				if err != nil && !errors.As(err, &expected) {
					fmt.Fprintln(os.Stderr, err)
				}
			}
		}
	}
}

type executor interface {
	Exec(string, ...any) (sql.Result, error)
}

func beginOperation(db executor, kind, title string, target any) (int64, error) {
	row, err := db.Exec(`INSERT INTO operation_history (type, title, target, status, created_at)
		VALUES (?, ?, ?, 'running', ?)`, kind, title, target, time.Now().UnixMilli())
	if err != nil {
		return 0, err
	}
	return row.LastInsertId()
}

func (s *service) finishOperation(id int64, status string, message any) {
	_, err := s.db.Exec(`UPDATE operation_history SET status = ?, completed_at = ?,
		error_message = ? WHERE id = ?`, status, time.Now().UnixMilli(), message, id)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}
