package downloadedfiles

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"reelshelf/server/internal/downloads"
)

func TestTorrentCompletenessUsageAndMultipleTaskStates(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "Active/partial.mkv", "12345")
	env.writeFile(t, "Stopped/complete.mkv", "complete")
	env.writeFile(t, "Seeding/complete.mkv", "seeding!")
	env.writeFile(t, "Preallocated/full-size.mkv", "1234567890")
	env.writeFile(t, "Manual/partial.mkv.part", "part")
	hashActive := testHash(1)
	hashStopped := testHash(2)
	hashSeeding := testHash(3)
	hashSharedA := testHash(4)
	hashSharedB := testHash(5)
	snapshot := healthySnapshot(
		testTorrent(hashActive, "Active", env.root, 4,
			testFile(0, "Active/partial.mkv", 10, 5)),
		testTorrent(hashStopped, "Stopped", env.root, 0,
			testFile(0, "Stopped/complete.mkv", 8, 8)),
		testTorrent(hashSeeding, "Seeding", env.root, 6,
			testFile(0, "Seeding/complete.mkv", 8, 8)),
		testTorrent("ffffffffffffffffffffffffffffffffffffffff", "External", env.root, 4,
			testFile(0, "Preallocated/full-size.mkv", 10, 0)),
	)
	snapshot.Torrents = append(snapshot.Torrents,
		testTorrent(hashSharedA, "Shared A", env.root, 0, testFile(0, "Stopped/complete.mkv", 8, 8)),
		testTorrent(hashSharedB, "Shared B", env.root, 4, testFile(0, "Stopped/complete.mkv", 8, 4)),
	)
	env.source.set(snapshot, nil)
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	state, err := env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byPath := make(map[string]FileView)
	for _, file := range state.Files {
		byPath[file.RelativePath] = file
	}
	active := byPath["Active/partial.mkv"]
	if active.Usage != "torrent_linked" || active.Completeness != "known_partial" || active.OperationsAvailable {
		t.Fatalf("active partial torrent state: %+v", active)
	}
	if len(active.LinkedTorrents) != 1 || active.LinkedTorrents[0].InfoHash != hashActive ||
		active.LinkedTorrents[0].FileIndex == nil || *active.LinkedTorrents[0].FileIndex != 0 {
		t.Fatalf("active torrent link missing: %+v", active.LinkedTorrents)
	}
	if !containsReason(active.BlockingReasons, "torrent:"+hashActive) {
		t.Fatalf("missing torrent blocking reason: %v", active.BlockingReasons)
	}
	// Файл с несколькими задачами: любая неполная задача не позволяет подтвердить полноту.
	stopped := byPath["Stopped/complete.mkv"]
	if stopped.Completeness != "known_partial" || stopped.Usage != "torrent_linked" || stopped.OperationsAvailable {
		t.Fatalf("multiple task completeness should stay conservative: %+v", stopped)
	}
	if len(stopped.LinkedTorrents) != 3 {
		t.Fatalf("expected three links for stopped file, got %+v", stopped.LinkedTorrents)
	}
	seeding := byPath["Seeding/complete.mkv"]
	if seeding.Completeness != "confirmed_complete" || seeding.Usage != "torrent_linked" || seeding.OperationsAvailable {
		t.Fatalf("seeding complete file state: %+v", seeding)
	}
	preallocated := byPath["Preallocated/full-size.mkv"]
	if preallocated.Completeness != "known_partial" || preallocated.Usage != "torrent_linked" {
		t.Fatalf("full-size preallocated file must not be confirmed: %+v", preallocated)
	}
	manualPart := byPath["Manual/partial.mkv.part"]
	if manualPart.FileType != "other" || manualPart.Completeness != "known_partial" ||
		manualPart.OperationsAvailable || !containsReason(manualPart.BlockingReasons, "file_incomplete") {
		t.Fatalf("partial auxiliary file state: %+v", manualPart)
	}
}

func TestConfirmedCompletenessSurvivesTransientUnavailabilityAndRemovedTask(t *testing.T) {
	source := &fakeSource{}
	env := newTestEnv(t, source, nil)
	env.writeFile(t, "Film/complete.mkv", "complete")
	hash := testHash(10)
	source.set(healthySnapshot(testTorrent(hash, "Film", env.root, 0,
		testFile(0, "Film/complete.mkv", 8, 8))), nil)
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("initial scan failed: %v", err)
	}
	var id int64
	var completeness string
	if err := env.db.QueryRow("SELECT id, completeness_state FROM downloaded_files").
		Scan(&id, &completeness); err != nil {
		t.Fatal(err)
	}
	if completeness != "confirmed_complete" {
		t.Fatalf("initial completeness: %q", completeness)
	}

	// Transmission недоступен: сохранённое подтверждение и запись не теряются,
	// использование становится unknown и операции блокируются.
	source.set(downloads.SafetySnapshot{}, errors.New("transmission offline"))
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan with unavailable Transmission failed: %v", err)
	}
	state, err := env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Files) != 1 || state.Files[0].ID != id || state.Files[0].Completeness != "confirmed_complete" {
		t.Fatalf("stored confirmation lost: %+v", state.Files)
	}
	if state.Files[0].Usage != "unknown" || state.Files[0].OperationsAvailable ||
		!containsReason(state.Files[0].BlockingReasons, "transmission_snapshot_unavailable") {
		t.Fatalf("unavailable Transmission must block usage safely: %+v", state.Files[0])
	}

	// Задача исчезла из свежего снимка: ранее подтверждённый неизменённый файл
	// остаётся подтверждённым, а ссылка внешней задачи снимается.
	source.set(healthySnapshot(), nil)
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan after task disappearance failed: %v", err)
	}
	state, err = env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.Files[0].ID != id || state.Files[0].Completeness != "confirmed_complete" ||
		state.Files[0].Usage != "free" || !state.Files[0].OperationsAvailable ||
		len(state.Files[0].LinkedTorrents) != 0 {
		t.Fatalf("unexpected state after task disappearance: %+v", state.Files[0])
	}
}

func TestReplacementIncrementsVersionResetsConfirmationAndMissingPreservesID(t *testing.T) {
	source := &fakeSource{}
	env := newTestEnv(t, source, nil)
	path := env.writeFile(t, "Film/replace.mkv", "original")
	hash := testHash(11)
	source.set(healthySnapshot(testTorrent(hash, "Film", env.root, 0,
		testFile(0, "Film/replace.mkv", 8, 8))), nil)
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("initial scan failed: %v", err)
	}
	var id int64
	var version int
	var identity, completeness string
	if err := env.db.QueryRow(`SELECT id, version, file_identity, completeness_state
		FROM downloaded_files`).Scan(&id, &version, &identity, &completeness); err != nil {
		t.Fatal(err)
	}
	if completeness != "confirmed_complete" || version != 1 {
		t.Fatalf("initial state: completeness=%q version=%d", completeness, version)
	}

	// Замена файла по тому же пути: ID сохраняется, версия растёт, подтверждение
	// не переносится со старого файла, даже если снимок Transmission устарел.
	if err := os.WriteFile(path, []byte("different-size"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("replacement scan failed: %v", err)
	}
	var newIdentity string
	var newSize int64
	if err := env.db.QueryRow(`SELECT id, version, file_identity, size_bytes, completeness_state
		FROM downloaded_files`).Scan(&id, &version, &newIdentity, &newSize, &completeness); err != nil {
		t.Fatal(err)
	}
	if version != 2 || newIdentity == identity || newSize != int64(len("different-size")) ||
		completeness != "unverified" {
		t.Fatalf("replacement not detected: version=%d identity=%q size=%d completeness=%q",
			version, newIdentity, newSize, completeness)
	}
	scanID, status, _, added, changed, missing, errorCount, _ := latestScan(t, env.db)
	_ = scanID
	if status != "completed" || added != 0 || changed != 1 || missing != 0 || errorCount != 0 {
		t.Fatalf("replacement scan counters: status=%s added=%d changed=%d missing=%d errors=%d",
			status, added, changed, missing, errorCount)
	}

	// Исчезновение файла: запись сохраняется с availability=missing и тем же ID.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("missing scan failed: %v", err)
	}
	if _, _, _, _, _, missing, _, _ := latestScan(t, env.db); missing != 1 {
		t.Fatalf("missing_files counter: %d", missing)
	}
	var availability string
	if err := env.db.QueryRow("SELECT id, availability_state FROM downloaded_files").
		Scan(&id, &availability); err != nil {
		t.Fatal(err)
	}
	if availability != "missing" || id == 0 {
		t.Fatalf("missing state not preserved: id=%d availability=%q", id, availability)
	}
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("repeated missing scan failed: %v", err)
	}
	if _, _, _, _, _, missing, _, _ := latestScan(t, env.db); missing != 0 {
		t.Fatal("repeated scan counted already missing file again")
	}
	state, err := env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Files) != 1 || state.Files[0].Availability != "missing" ||
		state.Files[0].OperationsAvailable || !containsReason(state.Files[0].BlockingReasons, "file_missing") {
		t.Fatalf("missing API view: %+v", state.Files)
	}

	// Новый файл по прежнему пути получает тот же стабильный ID и новую версию.
	env.writeFile(t, "Film/replace.mkv", "new-file")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("return scan failed: %v", err)
	}
	var returnedID int64
	var returnedVersion int
	if err := env.db.QueryRow("SELECT id, version, availability_state FROM downloaded_files").
		Scan(&returnedID, &returnedVersion, &availability); err != nil {
		t.Fatal(err)
	}
	if returnedID != id || returnedVersion != 3 || availability != "present" {
		t.Fatalf("returned file identity: id=%d want=%d version=%d availability=%q",
			returnedID, id, returnedVersion, availability)
	}
}

func TestCommentsMetadataAndIdempotentRescan(t *testing.T) {
	source := &fakeSource{}
	env := newTestEnv(t, source, nil)
	env.writeFile(t, "Film/comment.mkv", "video")
	hash := testHash(12)
	result, err := env.db.Exec(`INSERT INTO torrent_tasks
		(info_hash, name, download_dir, comment, added_at, updated_at)
		VALUES (?, 'Film', ?, 'saved torrent comment', 1, 1)`, hash, env.root)
	if err != nil {
		t.Fatal(err)
	}
	taskID, _ := result.LastInsertId()
	source.set(healthySnapshot(testTorrent(hash, "Film", env.root, 0,
		testFile(0, "Film/comment.mkv", 5, 5))), nil)
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	var id int64
	var comment sql.NullString
	var taskLink sql.NullInt64
	if err := env.db.QueryRow("SELECT id, download_comment FROM downloaded_files").
		Scan(&id, &comment); err != nil {
		t.Fatal(err)
	}
	if !comment.Valid || comment.String != "saved torrent comment" {
		t.Fatalf("torrent comment not saved: %v", comment)
	}
	if err := env.db.QueryRow("SELECT task_id FROM torrent_file_links LIMIT 1").Scan(&taskLink); err != nil {
		t.Fatal(err)
	}
	if !taskLink.Valid || taskLink.Int64 != taskID {
		t.Fatalf("torrent link task_id: %v want %d", taskLink, taskID)
	}
	if _, err := env.db.Exec(`UPDATE downloaded_files SET download_comment = 'manual comment',
		movie_hint_title = 'Film', movie_hint_year = 2020, movie_hint_tmdb_id = 42,
		original_relative_path = 'Old/path.mkv' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec("UPDATE torrent_tasks SET comment = 'changed upstream comment' WHERE id = ?", taskID); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("repeat scan failed: %v", err)
	}
	scanID, status, discovered, added, changed, missing, errorCount, _ := latestScan(t, env.db)
	_ = scanID
	if status != "completed" || discovered != 1 || added != 0 || changed != 0 || missing != 0 || errorCount != 0 {
		t.Fatalf("repeat scan not idempotent: status=%s discovered=%d added=%d changed=%d missing=%d errors=%d",
			status, discovered, added, changed, missing, errorCount)
	}
	var newID int64
	var count int
	var hintTitle, original sql.NullString
	var hintYear, hintTMDB sql.NullInt64
	if err := env.db.QueryRow("SELECT count(*) FROM downloaded_files").Scan(&count); err != nil || count != 1 {
		t.Fatalf("duplicate records after repeat scan: %d, %v", count, err)
	}
	if err := env.db.QueryRow(`SELECT id, download_comment, movie_hint_title,
		movie_hint_year, movie_hint_tmdb_id, original_relative_path FROM downloaded_files`).
		Scan(&newID, &comment, &hintTitle, &hintYear, &hintTMDB, &original); err != nil {
		t.Fatal(err)
	}
	if newID != id || comment.String != "manual comment" || hintTitle.String != "Film" ||
		hintYear.Int64 != 2020 || hintTMDB.Int64 != 42 || original.String != "Old/path.mkv" {
		t.Fatalf("metadata overwritten by rescan: id=%d comment=%q hint=%q/%d/%d original=%q",
			newID, comment.String, hintTitle.String, hintYear.Int64, hintTMDB.Int64, original.String)
	}
	var links int
	if err := env.db.QueryRow("SELECT count(*) FROM torrent_file_links").Scan(&links); err != nil || links != 1 {
		t.Fatalf("duplicate torrent links after rescan: %d, %v", links, err)
	}
	detail, err := env.svc.File(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Comment == nil || *detail.Comment != "manual comment" || detail.MovieHint == nil ||
		detail.MovieHint.Title == nil || *detail.MovieHint.Title != "Film" ||
		detail.MovieHint.Year == nil || *detail.MovieHint.Year != 2020 ||
		detail.MovieHint.TMDBID == nil || *detail.MovieHint.TMDBID != 42 {
		t.Fatalf("API did not return preserved metadata: %+v", detail)
	}
}

func TestPendingOperationsAndRecoveryUsageStates(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "Film/running.mkv", "video")
	env.writeFile(t, "Film/recovery.mkv", "video")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	if _, err := env.db.Exec(`INSERT INTO operation_history
		(type, title, status, phase, source_path, created_at) VALUES
		('import', 'Импорт', 'running', 'prepared', 'Film/running.mkv', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`INSERT INTO file_imports
		(source_relative_path, target_relative_path, state, phase, created_at, updated_at)
		VALUES ('Film/recovery.mkv', 'Film (2020)/Film (2020).mkv', 'recovery_required', 'ambiguous', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	state, err := env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byPath := make(map[string]FileView)
	for _, file := range state.Files {
		byPath[file.RelativePath] = file
	}
	running := byPath["Film/running.mkv"]
	if running.Usage != "operation_in_progress" || running.OperationsAvailable || len(running.BlockingReasons) == 0 {
		t.Fatalf("operation_in_progress usage not reflected: %+v", running)
	}
	recovery := byPath["Film/recovery.mkv"]
	if recovery.Usage != "recovery_required" || recovery.OperationsAvailable || len(recovery.BlockingReasons) == 0 {
		t.Fatalf("recovery_required usage not reflected: %+v", recovery)
	}
}

func TestManualFileWithoutConfiguredTransmissionIsBlockedUnknown(t *testing.T) {
	env := newTestEnv(t, nil, nil)
	env.writeFile(t, "Manual/movie.mkv", "video")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan without Transmission failed: %v", err)
	}
	state, err := env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Files) != 1 {
		t.Fatalf("expected one manual file: %+v", state.Files)
	}
	file := state.Files[0]
	if file.Availability != "present" || file.Completeness != "unverified" {
		t.Fatalf("manual file states changed: %+v", file)
	}
	if file.Usage != "unknown" || file.OperationsAvailable ||
		!containsReason(file.BlockingReasons, "transmission_not_configured") {
		t.Fatalf("file without Transmission source must stay blocked unknown: %+v", file)
	}
}

func TestExternalRenamePreservesStableIDWhenIdentityIsUnambiguous(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	oldPath := env.writeFile(t, "Old/name.mkv", "video")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("initial scan failed: %v", err)
	}
	var id int64
	var version int
	if err := env.db.QueryRow("SELECT id, version FROM downloaded_files").
		Scan(&id, &version); err != nil {
		t.Fatal(err)
	}
	newDir := filepath.Join(env.root, "New")
	if err := os.MkdirAll(newDir, 0755); err != nil {
		t.Fatal(err)
	}
	newPath := filepath.Join(newDir, "name.mkv")
	if err := os.Rename(oldPath, newPath); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("rename scan failed: %v", err)
	}
	var count int
	if err := env.db.QueryRow("SELECT count(*) FROM downloaded_files").Scan(&count); err != nil || count != 1 {
		t.Fatalf("rename created duplicate record: %d, %v", count, err)
	}
	var newID int64
	var newVersion int
	var relative string
	if err := env.db.QueryRow("SELECT id, version, relative_path FROM downloaded_files").
		Scan(&newID, &newVersion, &relative); err != nil {
		t.Fatal(err)
	}
	if newID != id || newVersion != version+1 || relative != "New/name.mkv" {
		t.Fatalf("rename did not preserve stable ID: id=%d want=%d version=%d path=%q",
			newID, id, newVersion, relative)
	}
	_, status, _, added, changed, missing, errorCount, _ := latestScan(t, env.db)
	if status != "completed" || added != 0 || changed != 1 || missing != 0 || errorCount != 0 {
		t.Fatalf("rename counters: status=%s added=%d changed=%d missing=%d errors=%d",
			status, added, changed, missing, errorCount)
	}
}
