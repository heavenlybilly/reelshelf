package downloads

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reelshelf/server/internal/library"
	"reelshelf/server/internal/oplock"
	"reelshelf/server/internal/storage"
)

func TestWatcherRechecksJobAfterGateAndIgnoresReusedHashSnapshot(t *testing.T) {
	db := openDownloadsTestDB(t)
	downloadsDir, mediaDir := t.TempDir(), t.TempDir()
	downloadsDir, err := filepath.EvalSymlinks(downloadsDir)
	if err != nil {
		t.Fatal(err)
	}
	mediaDir, err = filepath.EvalSymlinks(mediaDir)
	if err != nil {
		t.Fatal(err)
	}
	configureDownloadsPaths(t, db, downloadsDir, mediaDir)
	hash := strings.Repeat("f", 40)
	insertJob := func(status string, createdAt int64) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO download_jobs
			(hash, original_title, release_year, selected_file_index, selected_file_name,
			status, created_at, updated_at)
			VALUES (?, 'Film', 2016, 0, 'Film (2016).mkv', ?, ?, ?)`,
			hash, status, createdAt, createdAt); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO download_job_files
			(download_hash, file_index, name, size_bytes, wanted) VALUES (?, 0, 'Film (2016).mkv', 5, 1)`,
			hash); err != nil {
			t.Fatal(err)
		}
	}
	insertJob("completed", 1000)
	fake := &fakeTransmission{torrents: map[string]*lifecycleTransmission{
		hash: {
			present: true, started: false, hash: hash, name: "Film (2016)",
			downloadDir: filepath.Join(mediaDir, "Film (2016)"), fileName: "Film (2016).mkv",
			labels: []string{"reelshelf"},
			files:  []lifecycleFile{{name: "Film (2016).mkv", length: 5, wanted: true}},
		},
	}}
	gate := oplock.New()
	service := &Service{DB: db, Client: newFakeClient(fake), Gate: gate}
	release, ok := gate.TryAcquire()
	if !ok {
		t.Fatal("gate was busy before test start")
	}
	pollDone := make(chan error, 1)
	go func() { pollDone <- service.poll(context.Background()) }()
	waitForDownloadsGate(t, gate, 1)

	// Пока watcher ожидает общий Gate со старым снимком completed, задача
	// удаляется и тот же hash добавляется заново как новая downloading-задача.
	if _, err := db.Exec("DELETE FROM download_job_files WHERE download_hash = ?", hash); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DELETE FROM download_jobs WHERE hash = ?", hash); err != nil {
		t.Fatal(err)
	}
	insertJob("downloading", 2000)
	release()
	if err := waitResult(t, pollDone, "watcher poll"); err != nil {
		t.Fatalf("poll failed: %v", err)
	}
	fake.mu.Lock()
	_, stillPresent := fake.torrents[hash]
	fake.mu.Unlock()
	if !stillPresent {
		t.Fatal("stale watcher snapshot removed a newly added torrent")
	}
	for _, method := range fake.methodList() {
		if method == "torrent-remove" {
			t.Fatalf("stale watcher snapshot sent torrent-remove: %v", fake.methodList())
		}
	}
	var status string
	var createdAt int64
	if err := db.QueryRow("SELECT status, created_at FROM download_jobs WHERE hash = ?", hash).Scan(&status, &createdAt); err != nil {
		t.Fatal(err)
	}
	if status != "downloading" || createdAt != 2000 {
		t.Fatalf("new job changed by stale snapshot: %q %d", status, createdAt)
	}
}

func TestSeedingFinishRemoveFailureKeepsProtectionAndCanRetry(t *testing.T) {
	fixture := newImportFixtureWithName(t, true, "release/Film (2016).mkv")
	fixture.service.Scan = fixture.library.WaitForScan
	if err := fixture.service.Import(context.Background(), fixture.hash, true); err != nil {
		t.Fatalf("seed import failed: %v", err)
	}
	var mediaID int64
	if err := fixture.db.QueryRow(`SELECT id FROM media_files
		WHERE relative_path = 'Film (2016)/Film (2016).mkv' AND trashed_at IS NULL`).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	stageDir := filepath.Join(fixture.media, stagingDirectory, fixture.hash)
	if _, err := os.Stat(stageDir); err != nil {
		t.Fatalf("staging hardlink missing after import: %v", err)
	}
	fixture.fake.mu.Lock()
	fixture.fake.failRemove = true
	fixture.fake.mu.Unlock()
	if err := fixture.service.Control(context.Background(), "finish", fixture.hash); err == nil {
		t.Fatal("finish succeeded despite torrent-remove failure")
	}
	var status string
	if err := fixture.db.QueryRow("SELECT status FROM download_jobs WHERE hash = ?", fixture.hash).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "seeding_library" {
		t.Fatalf("job completed before torrent removal was confirmed: %q", status)
	}
	present, _, _ := fixture.fake.snapshot()
	if !present {
		t.Fatal("torrent unexpectedly vanished from Transmission")
	}
	if _, err := os.Stat(stageDir); err != nil {
		t.Fatalf("staging hardlink was cleaned while torrent could still use it: %v", err)
	}
	_, err := fixture.library.Execute("rename", mediaID, library.MovieInput{Title: "Renamed", Year: 2016})
	var public *library.APIError
	if !errors.As(err, &public) || public.Code != "MEDIA_TORRENT_ACTIVE" {
		t.Fatalf("media file was not protected after failed finish: %v", err)
	}
	fixture.fake.mu.Lock()
	fixture.fake.failRemove = false
	fixture.fake.mu.Unlock()
	if err := fixture.service.Control(context.Background(), "finish", fixture.hash); err != nil {
		t.Fatalf("retry finish failed: %v", err)
	}
	if err := fixture.db.QueryRow("SELECT status FROM download_jobs WHERE hash = ?", fixture.hash).Scan(&status); err != nil || status != "completed" {
		t.Fatalf("status after retry finish: %q, %v", status, err)
	}
	if present, _, _ := fixture.fake.snapshot(); present {
		t.Fatal("torrent still present after successful finish")
	}
	if _, err := os.Stat(stageDir); !os.IsNotExist(err) {
		t.Fatalf("staging hardlink not cleaned after confirmed finish: %v", err)
	}
	if _, err := fixture.library.Execute("rename", mediaID, library.MovieInput{Title: "Renamed", Year: 2016}); err != nil {
		t.Fatalf("rename after successful finish failed: %v", err)
	}
}

func TestDismissMissingCancelsPendingAddWithoutTorrentAndReleasesReservation(t *testing.T) {
	t.Run("empty owned reservation", func(t *testing.T) {
		fake := &lifecycleTransmission{loseAddBeforeCreate: true}
		service, db, downloadsDir, _ := newLifecycleService(t, fake)
		torrent, hash := makeTestTorrent(t, "movie.mkv", 5)
		if _, err := service.Add(context.Background(), AddDownload{
			Hash: hash, Title: "Film", Year: 2016, Index: 0, Torrent: torrent,
		}); err == nil {
			t.Fatal("Add succeeded despite request not reaching Transmission")
		}
		present, _, _ := fake.snapshot()
		if present {
			t.Fatal("torrent unexpectedly exists in Transmission")
		}
		dir := filepath.Join(downloadsDir, "Film (2016)")
		if _, err := os.Stat(filepath.Join(dir, ownerMarker)); err != nil {
			t.Fatalf("pending reservation marker missing: %v", err)
		}
		if err := service.Control(context.Background(), "dismiss-missing", hash); err != nil {
			t.Fatalf("dismiss-missing of pending add failed: %v", err)
		}
		var jobs int
		if err := db.QueryRow("SELECT count(*) FROM download_jobs WHERE hash = ?", hash).Scan(&jobs); err != nil || jobs != 0 {
			t.Fatalf("pending job row remains: %d, %v", jobs, err)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("owned empty reservation was not removed: %v", err)
		}
	})

	t.Run("non-empty reservation preserved", func(t *testing.T) {
		fake := &lifecycleTransmission{loseAddBeforeCreate: true}
		service, db, downloadsDir, _ := newLifecycleService(t, fake)
		torrent, hash := makeTestTorrent(t, "movie.mkv", 5)
		if _, err := service.Add(context.Background(), AddDownload{
			Hash: hash, Title: "Film", Year: 2016, Index: 0, Torrent: torrent,
		}); err == nil {
			t.Fatal("Add succeeded despite request not reaching Transmission")
		}
		dir := filepath.Join(downloadsDir, "Film (2016)")
		userFile := filepath.Join(dir, "user.txt")
		if err := os.WriteFile(userFile, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		err := service.Control(context.Background(), "dismiss-missing", hash)
		var public *Error
		if !errors.As(err, &public) || public.Code != "DOWNLOAD_CLEANUP_REQUIRED" {
			t.Fatalf("dismiss-missing removed non-empty reservation: %v", err)
		}
		if data, err := os.ReadFile(userFile); err != nil || string(data) != "keep" {
			t.Fatalf("user file changed during rejected cancellation: %q, %v", data, err)
		}
		var jobs int
		if err := db.QueryRow("SELECT count(*) FROM download_jobs WHERE hash = ?", hash).Scan(&jobs); err != nil || jobs != 1 {
			t.Fatalf("job row was removed while reservation was non-empty: %d, %v", jobs, err)
		}
		if err := os.Remove(userFile); err != nil {
			t.Fatal(err)
		}
		if err := service.Control(context.Background(), "dismiss-missing", hash); err != nil {
			t.Fatalf("dismiss-missing after removing user file failed: %v", err)
		}
		if err := db.QueryRow("SELECT count(*) FROM download_jobs WHERE hash = ?", hash).Scan(&jobs); err != nil || jobs != 0 {
			t.Fatalf("pending job row remains after retry: %d, %v", jobs, err)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("reservation directory remains after cancellation: %v", err)
		}
	})
}

func TestDismissMissingRejectsPendingReservationOnForeignMount(t *testing.T) {
	fake := &lifecycleTransmission{loseAddBeforeCreate: true}
	service, db, downloadsDir, _ := newLifecycleService(t, fake)
	torrent, hash := makeTestTorrent(t, "movie.mkv", 5)
	if _, err := service.Add(context.Background(), AddDownload{
		Hash: hash, Title: "Film", Year: 2016, Index: 0, Torrent: torrent,
	}); err == nil {
		t.Fatal("Add succeeded despite request not reaching Transmission")
	}

	reserved := filepath.Join(downloadsDir, "Film (2016)")
	marker := filepath.Join(reserved, ownerMarker)
	foreignMounted := true
	service.Storage = storage.NewWithMountInfo("", downloadsDir, func() ([]storage.MountEntry, error) {
		entries := []storage.MountEntry{
			{ID: 10, Target: downloadsDir, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"},
		}
		if foreignMounted {
			entries = append(entries, storage.MountEntry{
				ID: 11, Target: reserved, Device: "8:17", Root: "/", FSType: "ext4", Source: "/dev/sdb1",
			})
		}
		return entries, nil
	})

	err := service.Control(context.Background(), "dismiss-missing", hash)
	var public *Error
	if !errors.As(err, &public) || public.Code != "DOWNLOADS_STORAGE_MISMATCH" {
		t.Fatalf("expected foreign mount rejection, got %v", err)
	}
	if data, err := os.ReadFile(marker); err != nil || strings.TrimSpace(string(data)) != hash {
		t.Fatalf("reservation marker changed: %q, %v", data, err)
	}
	var jobs int
	if err := db.QueryRow("SELECT count(*) FROM download_jobs WHERE hash = ?", hash).Scan(&jobs); err != nil || jobs != 1 {
		t.Fatalf("pending job was removed: %d, %v", jobs, err)
	}

	foreignMounted = false
	if err := service.Control(context.Background(), "dismiss-missing", hash); err != nil {
		t.Fatalf("cancellation after mount restoration failed: %v", err)
	}
	if err := db.QueryRow("SELECT count(*) FROM download_jobs WHERE hash = ?", hash).Scan(&jobs); err != nil || jobs != 0 {
		t.Fatalf("pending job remains after cancellation: %d, %v", jobs, err)
	}
	if _, err := os.Stat(reserved); !os.IsNotExist(err) {
		t.Fatalf("reservation remains after cancellation: %v", err)
	}
}

func TestImportCompletesAfterTransmissionRemovedTorrentBeforeLostResponse(t *testing.T) {
	fixture := newImportFixtureWithName(t, false, "release/Film (2016).mkv")
	fixture.service.Scan = fixture.library.WaitForScan
	fixture.fake.mu.Lock()
	fixture.fake.failRemoveAfterDelete = true
	fixture.fake.mu.Unlock()
	if err := fixture.service.Import(context.Background(), fixture.hash, false); err == nil {
		t.Fatal("import returned success despite lost torrent-remove response")
	}
	if present, _, _ := fixture.fake.snapshot(); present {
		t.Fatal("fake Transmission should have removed the torrent before losing response")
	}
	var status string
	var mediaFileID sql.NullInt64
	if err := fixture.db.QueryRow("SELECT status, media_file_id FROM download_jobs WHERE hash = ?", fixture.hash).
		Scan(&status, &mediaFileID); err != nil {
		t.Fatal(err)
	}
	if status != "error" || !mediaFileID.Valid {
		t.Fatalf("job after lost response: status=%q media_file_id=%v", status, mediaFileID)
	}
	var mediaID int64
	if err := fixture.db.QueryRow(`SELECT id FROM media_files
		WHERE relative_path = 'Film (2016)/Film (2016).mkv' AND trashed_at IS NULL`).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	stageDir := filepath.Join(fixture.media, stagingDirectory, fixture.hash)
	if _, err := os.Stat(stageDir); err != nil {
		t.Fatalf("staging hardlink missing before retry: %v", err)
	}
	_, err := fixture.library.Execute("rename", mediaID, library.MovieInput{Title: "Renamed", Year: 2016})
	var public *library.APIError
	if !errors.As(err, &public) || public.Code != "MEDIA_IMPORT_INCOMPLETE" {
		t.Fatalf("media file was not protected before retry: %v", err)
	}
	err = fixture.service.Control(context.Background(), "dismiss-missing", fixture.hash)
	var cleanupErr *Error
	if !errors.As(err, &cleanupErr) || cleanupErr.Code != "DOWNLOAD_CLEANUP_REQUIRED" {
		t.Fatalf("dismiss-missing deleted task before cleanup: %v", err)
	}
	var count int
	if err := fixture.db.QueryRow("SELECT count(*) FROM download_jobs WHERE hash = ?", fixture.hash).Scan(&count); err != nil || count != 1 {
		t.Fatalf("job row was removed while staging cleanup was pending: %d, %v", count, err)
	}
	fixture.fake.mu.Lock()
	fixture.fake.failRemoveAfterDelete = false
	fixture.fake.mu.Unlock()
	if err := fixture.service.Control(context.Background(), "retry-import", fixture.hash); err != nil {
		t.Fatalf("retry-import after lost response failed: %v", err)
	}
	if err := fixture.db.QueryRow("SELECT status FROM download_jobs WHERE hash = ?", fixture.hash).Scan(&status); err != nil || status != "completed" {
		t.Fatalf("job status after completion retry: %q, %v", status, err)
	}
	if _, err := os.Stat(stageDir); !os.IsNotExist(err) {
		t.Fatalf("staging hardlink was not cleaned by retry-import: %v", err)
	}
	if _, err := fixture.library.Execute("rename", mediaID, library.MovieInput{Title: "Renamed", Year: 2016}); err != nil {
		t.Fatalf("rename after completed cleanup failed: %v", err)
	}
}

func TestNormalImportRemoveFailureKeepsProtectionAndCanRetry(t *testing.T) {
	fixture := newImportFixtureWithName(t, false, "release/Film (2016).mkv")
	fixture.service.Scan = fixture.library.WaitForScan
	fixture.fake.mu.Lock()
	fixture.fake.failRemove = true
	fixture.fake.mu.Unlock()
	if err := fixture.service.Import(context.Background(), fixture.hash, false); err == nil {
		t.Fatal("import succeeded despite torrent-remove failure")
	}
	var mediaID int64
	var status string
	if err := fixture.db.QueryRow(`SELECT id FROM media_files
		WHERE relative_path = 'Film (2016)/Film (2016).mkv' AND trashed_at IS NULL`).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.QueryRow("SELECT status FROM download_jobs WHERE hash = ?", fixture.hash).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status == "completed" {
		t.Fatalf("import completed before torrent removal was confirmed: %q", status)
	}
	stageDir := filepath.Join(fixture.media, stagingDirectory, fixture.hash)
	if _, err := os.Stat(stageDir); err != nil {
		t.Fatalf("staging hardlink was cleaned before confirmed torrent removal: %v", err)
	}
	_, err := fixture.library.Execute("trash", mediaID, library.MovieInput{})
	var public *library.APIError
	if !errors.As(err, &public) || public.Code != "MEDIA_IMPORT_INCOMPLETE" {
		t.Fatalf("media file was not protected after failed import completion: %v", err)
	}
	fixture.fake.mu.Lock()
	fixture.fake.failRemove = false
	fixture.fake.mu.Unlock()
	if err := fixture.service.Control(context.Background(), "retry-import", fixture.hash); err != nil {
		t.Fatalf("retry import failed: %v", err)
	}
	if err := fixture.db.QueryRow("SELECT status FROM download_jobs WHERE hash = ?", fixture.hash).Scan(&status); err != nil || status != "completed" {
		t.Fatalf("status after retry import: %q, %v", status, err)
	}
	if present, _, _ := fixture.fake.snapshot(); present {
		t.Fatal("torrent still present after successful import completion")
	}
	if _, err := os.Stat(stageDir); !os.IsNotExist(err) {
		t.Fatalf("staging hardlink not cleaned after successful import: %v", err)
	}
	if _, err := fixture.library.Execute("rename", mediaID, library.MovieInput{Title: "Renamed", Year: 2016}); err != nil {
		t.Fatalf("rename after successful import failed: %v", err)
	}
}
