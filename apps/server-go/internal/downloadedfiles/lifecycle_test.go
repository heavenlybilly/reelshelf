package downloadedfiles

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConcurrentScanStartSerializesAndCancellationDiscardsPartialWalk(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "Film/movie.mkv", "video")
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	env.svc.afterWalk = func(context.Context) error {
		once.Do(func() { close(entered) })
		<-release
		return nil
	}
	firstID, err := env.svc.StartScan("manual")
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	secondID, err := env.svc.StartScan("manual")
	if err != nil {
		t.Fatal(err)
	}
	if secondID != firstID {
		t.Fatalf("concurrent scan started separately: first=%d second=%d", firstID, secondID)
	}
	var scans int
	if err := env.db.QueryRow("SELECT count(*) FROM download_scans").Scan(&scans); err != nil || scans != 1 {
		t.Fatalf("concurrent scan rows: %d, %v", scans, err)
	}
	close(release)
	env.svc.Drain()
	if fileCount(t, env.db) != 1 {
		t.Fatal("completed concurrent scan did not index file")
	}

	// Отмена контекста сервера во время обхода не применяет частичный снимок.
	cancelledSource := &fakeSource{}
	cancelRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cancelDownloads := filepath.Join(cancelRoot, "downloads")
	if err := os.MkdirAll(cancelDownloads, 0755); err != nil {
		t.Fatal(err)
	}
	db := openTestDB(t)
	if _, err := db.Exec("UPDATE app_settings SET downloads_path = ? WHERE id = 1", cancelDownloads); err != nil {
		t.Fatal(err)
	}
	newFile := filepath.Join(cancelDownloads, "Film", "new.mkv")
	if err := os.MkdirAll(filepath.Dir(newFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newFile, []byte("video"), 0644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	svc, err := New(ctx, db, cancelledSource, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	hookEntered := make(chan struct{})
	svc.afterWalk = func(ctx context.Context) error {
		close(hookEntered)
		<-ctx.Done()
		return ctx.Err()
	}
	scan, err := svc.start("manual")
	if err != nil {
		t.Fatal(err)
	}
	<-hookEntered
	cancel()
	select {
	case <-scan.done:
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled scan did not finish in time")
	}
	if !errors.Is(scan.err, context.Canceled) {
		t.Fatalf("cancellation error: %v", scan.err)
	}
	var status string
	var message sql.NullString
	if err := db.QueryRow("SELECT status, error_message FROM download_scans ORDER BY id DESC LIMIT 1").
		Scan(&status, &message); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || !message.Valid || !strings.Contains(message.String, "остановлено") {
		t.Fatalf("cancelled scan state: %q %v", status, message)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM downloaded_files").Scan(&count); err != nil || count != 0 {
		t.Fatalf("cancelled scan applied files: %d, %v", count, err)
	}
	var operationStatus string
	if err := db.QueryRow(`SELECT status FROM operation_history WHERE type = 'download_scan' ORDER BY id DESC LIMIT 1`).
		Scan(&operationStatus); err != nil || operationStatus != "error" {
		t.Fatalf("cancelled scan operation state: %q, %v", operationStatus, err)
	}
	svc.Drain()
}

func TestScheduledScanRunsAndCanBeDisabled(t *testing.T) {
	source := &fakeSource{}
	env := newTestEnv(t, source, nil)
	env.writeFile(t, "Film/movie.mkv", "video")
	source.set(healthySnapshot(), nil)
	go env.svc.Schedule(25 * time.Millisecond)
	waitFor(t, 2*time.Second, func() bool {
		var count int
		return env.db.QueryRow(`SELECT count(*) FROM download_scans WHERE trigger = 'scheduled'`).Scan(&count) == nil && count > 0
	})
	env.svc.UpdateSchedule(0)
	env.svc.Drain()
	var stable int
	if err := env.db.QueryRow("SELECT count(*) FROM download_scans").Scan(&stable); err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	var after int
	if err := env.db.QueryRow("SELECT count(*) FROM download_scans").Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != stable {
		t.Fatalf("disabled scheduler still started scans: %d -> %d", stable, after)
	}
	var trigger string
	if err := env.db.QueryRow("SELECT trigger FROM download_scans ORDER BY id LIMIT 1").Scan(&trigger); err != nil || trigger != "scheduled" {
		t.Fatalf("scheduled trigger not recorded: %q, %v", trigger, err)
	}
}

func TestNewMarksInterruptedDownloadScanFailed(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()
	result, err := db.Exec(`INSERT INTO download_scans
		(status, trigger, started_at, discovered_files, added_files, changed_files, missing_files, error_count)
		VALUES ('running', 'manual', 1, 0, 0, 0, 0, 0)`)
	if err != nil {
		t.Fatal(err)
	}
	scanID, _ := result.LastInsertId()
	if _, err := db.Exec(`INSERT INTO operation_history (type, title, status, created_at)
		VALUES ('download_scan', 'Сканирование скачанных файлов', 'running', 1)`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	svc, err := New(ctx, db, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); svc.Drain() }()
	var status, message string
	if err := db.QueryRow("SELECT status, error_message FROM download_scans WHERE id = ?", scanID).
		Scan(&status, &message); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || !strings.Contains(message, "прервано") {
		t.Fatalf("interrupted scan not failed on startup: %q %q", status, message)
	}
	var operationStatus string
	if err := db.QueryRow(`SELECT status FROM operation_history WHERE type = 'download_scan' ORDER BY id DESC LIMIT 1`).
		Scan(&operationStatus); err != nil || operationStatus != "error" {
		t.Fatalf("interrupted operation not failed: %q, %v", operationStatus, err)
	}
}
