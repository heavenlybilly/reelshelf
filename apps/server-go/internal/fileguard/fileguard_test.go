package fileguard

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/reconciliation"
	"reelshelf/server/internal/storage"
)

func openFileguardTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := reconciliation.OpenWithMode(filepath.Join(t.TempDir(), "fileguard.sqlite"), "rwc")
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	for _, file := range files {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, statement := range strings.Split(string(source), "--> statement-breakpoint") {
			if strings.TrimSpace(statement) == "" {
				continue
			}
			if _, err := db.Exec(statement); err != nil {
				t.Fatalf("%s: %v", filepath.Base(file), err)
			}
		}
	}
	if _, err := db.Exec(`INSERT INTO app_settings
		(id, schema_version, revision, scan_interval_seconds) VALUES (1, 1, 1, 300)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func testRoots(t *testing.T) (Roots, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	downloadsRoot := filepath.Join(root, "downloads")
	mediaRoot := filepath.Join(root, "media")
	for _, directory := range []string{downloadsRoot, mediaRoot} {
		if err := os.Mkdir(directory, 0755); err != nil {
			t.Fatal(err)
		}
	}
	return Roots{Downloads: downloadsRoot, Media: mediaRoot}, root
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func insertTestTask(t *testing.T, db *sql.DB, hash, name, downloadDir string, managed bool) int64 {
	t.Helper()
	now := int64(1)
	result, err := db.Exec(`INSERT INTO torrent_tasks
		(info_hash, name, download_dir, managed, added_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)`, hash, name, downloadDir, managed, now, now)
	if err != nil {
		t.Fatal(err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func insertTestDownloadedFile(t *testing.T, db *sql.DB, relative, identity string) int64 {
	t.Helper()
	result, err := db.Exec(`INSERT INTO downloaded_files
		(relative_path, file_type, size_bytes, modified_at, file_identity,
		first_seen_at, last_seen_at, updated_at)
		VALUES (?, 'video', 5, 1, ?, 1, 1, 1)`, relative, identity)
	if err != nil {
		t.Fatal(err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestPathValidationAndRootContainment(t *testing.T) {
	roots, root := testRoots(t)
	file := filepath.Join(roots.Downloads, "Film (2016)", "Film (2016).mkv")
	writeTestFile(t, file, "video")
	for _, invalid := range []string{"", "/abs", "../x", "a/../b", "a//b", "a/./b", `a\b`, "a\x00b"} {
		if _, err := ValidateRelativePath(invalid); !errors.Is(err, ErrInvalidRelativePath) {
			t.Errorf("relative path %q accepted: %v", invalid, err)
		}
	}
	clean, err := ValidateRelativePath("Film (2016)/Film (2016).mkv")
	if err != nil || clean != "Film (2016)/Film (2016).mkv" {
		t.Fatalf("valid path rejected: %q, %v", clean, err)
	}
	resolved, err := ResolvePath(roots.Downloads, "Film (2016)/Film (2016).mkv")
	if err != nil || resolved != file {
		t.Fatalf("resolve path: %q, %v", resolved, err)
	}
	future, err := ResolvePath(roots.Downloads, "Future (2020)/future.mkv")
	if err != nil || future != filepath.Join(roots.Downloads, "Future (2020)", "future.mkv") {
		t.Fatalf("future path: %q, %v", future, err)
	}
	if belongs, err := PathBelongsToRoot(roots.Downloads, file); err != nil || !belongs {
		t.Fatalf("file should belong to downloads root: %v, %v", belongs, err)
	}
	if belongs, err := PathBelongsToRoot(roots.Downloads, roots.Downloads); err != nil || belongs {
		t.Fatalf("root itself should not count as a file: %v, %v", belongs, err)
	}
	sibling := filepath.Join(root, "downloads-other", "film.mkv")
	if belongs, err := PathBelongsToRoot(roots.Downloads, sibling); err != nil || belongs {
		t.Fatalf("prefix sibling accepted: %v, %v", belongs, err)
	}

	outside := filepath.Join(root, "outside")
	writeTestFile(t, filepath.Join(outside, "secret.mkv"), "secret")
	if err := os.Symlink(outside, filepath.Join(roots.Downloads, "escape")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := ResolvePath(roots.Downloads, "escape/secret.mkv"); !errors.Is(err, ErrPathOutsideRoot) {
		t.Fatalf("symlink directory escape accepted: %v", err)
	}
	if belongs, err := PathBelongsToRoot(roots.Downloads, filepath.Join(roots.Downloads, "escape", "secret.mkv")); err != nil || belongs {
		t.Fatalf("symlink target accepted: %v, %v", belongs, err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.mkv"), filepath.Join(roots.Downloads, "alias.mkv")); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolvePath(roots.Downloads, "alias.mkv"); !errors.Is(err, ErrPathOutsideRoot) {
		t.Fatalf("symlink file accepted: %v", err)
	}

	db := openFileguardTestDB(t)
	if _, err := db.Exec(`UPDATE app_settings SET downloads_path = ?, media_path = ? WHERE id = 1`,
		roots.Downloads, roots.Media); err != nil {
		t.Fatal(err)
	}
	configured, err := LoadRoots(context.Background(), db)
	if err != nil || configured != roots {
		t.Fatalf("configured roots: %+v, %v", configured, err)
	}
	if _, err := ResolveConfiguredPath(context.Background(), db, RootDownloads, "Film (2016)/Film (2016).mkv"); err != nil {
		t.Fatalf("configured path rejected: %v", err)
	}
	if _, err := ResolveConfiguredPath(context.Background(), db, RootDownloads, "../media/escape.mkv"); !errors.Is(err, ErrInvalidRelativePath) {
		t.Fatalf("traversal accepted: %v", err)
	}
	if _, err := db.Exec("UPDATE app_settings SET media_path = NULL WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveConfiguredPath(context.Background(), db, RootMedia, "film.mkv"); !errors.Is(err, ErrRootNotConfigured) {
		t.Fatalf("missing root not detected: %v", err)
	}
}

func TestStorageCheckWrapsGuardIdentityAndNestedMounts(t *testing.T) {
	roots, root := testRoots(t)
	entry := storage.MountEntry{ID: 10, Target: root, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"}
	provider := func() ([]storage.MountEntry, error) {
		return []storage.MountEntry{entry}, nil
	}
	guard := storage.NewWithMountInfo(root, root, provider)
	if err := CheckStorage(guard, RootDownloads, roots.Downloads); err != nil {
		t.Fatalf("available mount rejected: %v", err)
	}
	if err := CheckStorage(guard, RootMedia, roots.Media); err != nil {
		t.Fatalf("available media mount rejected: %v", err)
	}
	if StorageIdentity(guard, RootDownloads) == "" || StorageIdentity(guard, RootMedia) == "" {
		t.Fatal("storage identity was not captured")
	}
	if err := CheckStorage(guard, RootKind("unknown"), roots.Downloads); !errors.Is(err, ErrRootNotConfigured) {
		t.Fatalf("unknown root kind accepted: %v", err)
	}
	if err := CheckStorage(guard, RootMedia, ""); !errors.Is(err, ErrRootNotConfigured) {
		t.Fatalf("empty root accepted: %v", err)
	}

	nestedMedia := filepath.Join(roots.Media, "nested")
	if err := os.Mkdir(nestedMedia, 0755); err != nil {
		t.Fatal(err)
	}
	nestedProvider := func() ([]storage.MountEntry, error) {
		return []storage.MountEntry{
			entry,
			{ID: 11, Target: nestedMedia, Device: "8:17", Root: "/", FSType: "ext4", Source: "/dev/sdb1"},
		}, nil
	}
	nestedGuard := storage.NewWithMountInfo(root, root, nestedProvider)
	err := CheckStorageTree(nestedGuard, RootMedia, nestedMedia)
	if !errors.Is(err, storage.ErrMountIdentityMismatch) || !IsStorageError(err) {
		t.Fatalf("nested mount not detected: %v", err)
	}
	var checkErr *StorageCheckError
	if !errors.As(err, &checkErr) || checkErr.Root != RootMedia {
		t.Fatalf("root kind lost in storage error: %v", err)
	}

	wrongProvider := func() ([]storage.MountEntry, error) {
		return []storage.MountEntry{{
			ID: 12, Target: root, Device: "8:17", Root: "/", FSType: "ext4", Source: "/dev/sdb1",
		}}, nil
	}
	wrongGuard := storage.NewWithIdentity(root, root, guard.MediaIdentity(), guard.DownloadsIdentity(), wrongProvider)
	if err := CheckStorage(wrongGuard, RootMedia, roots.Media); !errors.Is(err, storage.ErrMountIdentityMismatch) {
		t.Fatalf("different disk accepted: %v", err)
	}

	missingProvider := func() ([]storage.MountEntry, error) {
		return []storage.MountEntry{{ID: 1, Target: "/"}}, nil
	}
	missingGuard := storage.NewWithMountInfo(root, root, missingProvider)
	if err := CheckStorage(missingGuard, RootDownloads, roots.Downloads); !errors.Is(err, storage.ErrNotMounted) {
		t.Fatalf("missing mount accepted: %v", err)
	}
}

func TestPendingOperationsCoverHistoryImportsAndScans(t *testing.T) {
	db := openFileguardTestDB(t)
	ctx := context.Background()
	pending, err := HasPendingOperations(ctx, db)
	if err != nil || pending {
		t.Fatalf("fresh database has pending operations: %v, %v", pending, err)
	}
	if _, err := db.Exec(`INSERT INTO operation_history (type, title, status, created_at)
		VALUES ('rename', 'Переименование', 'running', 1)`); err != nil {
		t.Fatal(err)
	}
	if pending, err := HasPendingOperations(ctx, db); err != nil || !pending {
		t.Fatalf("running operation not detected: %v, %v", pending, err)
	}
	if _, err := db.Exec(`UPDATE operation_history SET status = 'completed', completed_at = 2`); err != nil {
		t.Fatal(err)
	}
	if pending, err := HasPendingOperations(ctx, db); err != nil || pending {
		t.Fatalf("completed operation still pending: %v, %v", pending, err)
	}
	if _, err := db.Exec(`INSERT INTO operation_history (type, title, status, created_at, phase)
		VALUES ('trash', 'Корзина', 'partial', 1, 'prepared')`); err != nil {
		t.Fatal(err)
	}
	operations, err := ListPendingOperations(ctx, db)
	if err != nil || len(operations) != 1 || operations[0].Source != "operation_history" ||
		operations[0].SourceRoot != RootMedia || operations[0].TargetRoot != RootMedia {
		t.Fatalf("partial operation: %+v, %v", operations, err)
	}
	if _, err := db.Exec(`UPDATE operation_history SET phase = 'rolled_back'`); err != nil {
		t.Fatal(err)
	}
	if pending, err := HasPendingOperations(ctx, db); err != nil || pending {
		t.Fatalf("resolved partial operation still pending: %v, %v", pending, err)
	}

	if _, err := db.Exec(`INSERT INTO file_imports
		(source_relative_path, target_relative_path, state, created_at, updated_at)
		VALUES ('downloads/film.mkv', 'Film (2016)/Film (2016).mkv', 'queued', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if pending, err := HasPendingOperations(ctx, db); err != nil || !pending {
		t.Fatalf("queued import not detected: %v, %v", pending, err)
	}
	operations, err = ListPendingOperations(ctx, db)
	if err != nil || len(operations) != 1 || operations[0].Source != "file_imports" ||
		operations[0].SourceRoot != RootDownloads || operations[0].TargetRoot != RootMedia {
		t.Fatalf("import operation roots: %+v, %v", operations, err)
	}
	if _, err := db.Exec(`UPDATE file_imports SET state = 'completed'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO download_scans
		(status, trigger, started_at, discovered_files, added_files, changed_files, missing_files, error_count)
		VALUES ('running', 'manual', 1, 0, 0, 0, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	if pending, err := HasPendingOperations(ctx, db); err != nil || !pending {
		t.Fatalf("running download scan not detected: %v, %v", pending, err)
	}
	if _, err := db.Exec(`UPDATE download_scans SET status = 'completed'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO library_scans
		(status, trigger, started_at, added_files, changed_files, removed_files, discovered_files, error_count)
		VALUES ('running', 'manual', 1, 0, 0, 0, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	if pending, err := HasPendingOperations(ctx, db); err != nil || !pending {
		t.Fatalf("running library scan not detected: %v, %v", pending, err)
	}
}

func TestTorrentCompletenessRequiresConfirmation(t *testing.T) {
	complete := downloads.SafetyTorrentFile{Size: 100, Downloaded: 100, Progress: 1, Wanted: true, WantedKnown: true}
	partial := downloads.SafetyTorrentFile{Size: 100, Downloaded: 99, Progress: 0.99, Wanted: true, WantedKnown: true}
	unknownSelection := downloads.SafetyTorrentFile{Size: 100, Downloaded: 100, Progress: 1}
	unwanted := downloads.SafetyTorrentFile{Size: 100, Downloaded: 100, Progress: 1, Wanted: false, WantedKnown: true}
	torrent := downloads.SafetyTorrent{Hash: "abc", Status: 6, Files: []downloads.SafetyTorrentFile{complete, partial}}

	if got := FileCompleteness(torrent, complete); got != CompletenessConfirmedComplete {
		t.Fatalf("complete file: %q", got)
	}
	if got := FileCompleteness(torrent, partial); got != CompletenessKnownPartial {
		t.Fatalf("partial file: %q", got)
	}
	if got := FileCompleteness(torrent, unknownSelection); got != CompletenessUnverified {
		t.Fatalf("unknown selection: %q", got)
	}
	if got := FileCompleteness(torrent, unwanted); got != CompletenessUnverified {
		t.Fatalf("unwanted file: %q", got)
	}
	if got := FileCompleteness(downloads.SafetyTorrent{Status: 2}, complete); got != CompletenessUnverified {
		t.Fatalf("checking torrent: %q", got)
	}
	if got := FileCompleteness(downloads.SafetyTorrent{Status: 6, ErrorString: "tracker error"}, complete); got != CompletenessUnverified {
		t.Fatalf("error torrent: %q", got)
	}
	if got := FileCompleteness(torrent, downloads.SafetyTorrentFile{Size: 0, Wanted: true, WantedKnown: true}); got != CompletenessUnverified {
		t.Fatalf("zero-size file: %q", got)
	}

	if got := TorrentCompleteness(torrent); got != CompletenessKnownPartial {
		t.Fatalf("torrent with partial file: %q", got)
	}
	allComplete := downloads.SafetyTorrent{Status: 6, Files: []downloads.SafetyTorrentFile{complete, complete}}
	if got := TorrentCompleteness(allComplete); got != CompletenessConfirmedComplete {
		t.Fatalf("complete torrent: %q", got)
	}
	allComplete.LeftUntilDoneBytes = 1
	if got := TorrentCompleteness(allComplete); got != CompletenessKnownPartial {
		t.Fatalf("torrent with bytes left: %q", got)
	}
	if got := TorrentCompleteness(downloads.SafetyTorrent{Status: 6, Files: []downloads.SafetyTorrentFile{unknownSelection}}); got != CompletenessUnverified {
		t.Fatalf("torrent with unknown selection: %q", got)
	}
	if got := TorrentCompleteness(downloads.SafetyTorrent{Status: 6, Files: []downloads.SafetyTorrentFile{unwanted}}); got != CompletenessUnverified {
		t.Fatalf("torrent without wanted files: %q", got)
	}
	if got := TorrentCompleteness(downloads.SafetyTorrent{Status: 6}); got != CompletenessUnverified {
		t.Fatalf("empty torrent: %q", got)
	}
	for _, unknown := range []downloads.SafetyTorrent{
		{Status: 99, State: "unknown", Files: []downloads.SafetyTorrentFile{complete}},
		{Status: 6, State: "unknown", Files: []downloads.SafetyTorrentFile{complete}},
	} {
		if got := FileCompleteness(unknown, complete); got != CompletenessUnverified {
			t.Fatalf("unknown technical state confirmed file: %+v -> %q", unknown, got)
		}
		if got := TorrentCompleteness(unknown); got != CompletenessUnverified {
			t.Fatalf("unknown technical state confirmed torrent: %+v -> %q", unknown, got)
		}
	}
}

type fakeSafetySource struct {
	torrents                []downloads.SafetyTorrent
	err                     error
	calls                   int
	incompleteConfigUnknown bool
	incompleteDirEnabled    bool
	incompleteDir           string
}

func (f *fakeSafetySource) ReadSafetyTorrents(context.Context) ([]downloads.SafetyTorrent, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.torrents, nil
}

func (f *fakeSafetySource) ReadSafetySnapshot(context.Context) (downloads.SafetySnapshot, error) {
	f.calls++
	if f.err != nil {
		return downloads.SafetySnapshot{}, f.err
	}
	return downloads.SafetySnapshot{
		IncompleteDirEnabled: f.incompleteDirEnabled,
		IncompleteDir:        f.incompleteDir,
		IncompleteDirKnown:   !f.incompleteConfigUnknown,
		Torrents:             f.torrents,
	}, nil
}

func TestInspectFileUsageCombinesRPCNewModelLegacyAndHardlinks(t *testing.T) {
	db := openFileguardTestDB(t)
	roots, _ := testRoots(t)
	ctx := context.Background()
	relative := "Film (2016)/Film (2016).mkv"
	targetPath := filepath.Join(roots.Downloads, filepath.FromSlash(relative))
	writeTestFile(t, targetPath, "video")
	freeRelative := "Free/movie.mkv"
	writeTestFile(t, filepath.Join(roots.Downloads, filepath.FromSlash(freeRelative)), "free")
	target := Target{Root: RootDownloads, RelativePath: relative}

	usage, err := InspectFileUsage(ctx, db, nil, roots, target)
	if err != nil || usage.State != UsageFree {
		t.Fatalf("fresh free file: %+v, %v", usage, err)
	}

	hash := strings.Repeat("a", 40)
	taskID := insertTestTask(t, db, hash, "Film (2016)", "Film (2016)", true)
	usage, err = InspectFileUsage(ctx, db, nil, roots, target)
	if err != nil || usage.State != UsageTorrentLinked {
		t.Fatalf("active task directory not protected: %+v, %v", usage, err)
	}
	usage, err = InspectFileUsage(ctx, db, nil, roots, Target{Root: RootDownloads, RelativePath: freeRelative})
	if err != nil || usage.State != UsageUnknown || !containsReason(usage.Reasons, "transmission_not_configured") {
		t.Fatalf("active task without RPC must be unknown: %+v, %v", usage, err)
	}

	source := &fakeSafetySource{}
	if _, err := db.Exec(`UPDATE torrent_tasks SET operation_state = 'removed', removed_at = 1 WHERE id = ?`, taskID); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageFree {
		t.Fatalf("removed task still blocks: %+v, %v", usage, err)
	}
	source.torrents = []downloads.SafetyTorrent{{
		Hash: strings.Repeat("b", 40), Name: "External", DownloadDir: filepath.Dir(targetPath),
		State: "stopped", Status: 0,
		Files: []downloads.SafetyTorrentFile{{
			Index: 0, Name: filepath.Base(targetPath), Size: 5, Downloaded: 5, Progress: 1, Wanted: true, WantedKnown: true,
		}},
	}}
	usage, err = InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageTorrentLinked || !containsReason(usage.Reasons, "torrent:"+strings.Repeat("b", 40)) {
		t.Fatalf("external unlabeled stopped torrent not protected: %+v, %v", usage, err)
	}
	source.torrents = nil
	source.err = errors.New("rpc unavailable")
	usage, err = InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageUnknown || !containsReason(usage.Reasons, "transmission_snapshot_unavailable") {
		t.Fatalf("RPC failure must be unknown: %+v, %v", usage, err)
	}
	source.err = nil

	// Ссылка новой модели сохраняет защиту, пока задача активна, и не мешает
	// после её подтверждённого удаления (история остаётся с task_id = NULL).
	info, err := os.Lstat(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := FileIdentity(info)
	if err != nil {
		t.Fatal(err)
	}
	fileID := insertTestDownloadedFile(t, db, relative, identity)
	linkTask := insertTestTask(t, db, strings.Repeat("c", 40), "Linked", "", true)
	if _, err := db.Exec(`INSERT INTO torrent_file_links
		(task_id, downloaded_file_id, info_hash, root_kind, relative_path, file_identity, link_kind, confidence, observed_at)
		VALUES (?, ?, ?, 'downloads', ?, ?, 'path', 'confirmed', 1)`,
		linkTask, fileID, strings.Repeat("c", 40), relative, identity); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageTorrentLinked || !containsReason(usage.Reasons, "torrent_link:"+strings.Repeat("c", 40)) {
		t.Fatalf("active link not protected: %+v, %v", usage, err)
	}
	if _, err := db.Exec(`DELETE FROM torrent_tasks WHERE id = ?`, linkTask); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageFree {
		t.Fatalf("historical link after task deletion blocks: %+v, %v", usage, err)
	}
	var preserved int
	if err := db.QueryRow(`SELECT count(*) FROM torrent_file_links WHERE task_id IS NULL AND info_hash = ?`, strings.Repeat("c", 40)).Scan(&preserved); err != nil || preserved != 1 {
		t.Fatalf("link history lost: %d, %v", preserved, err)
	}
	if _, err := db.Exec(`INSERT INTO torrent_file_links
		(info_hash, root_kind, relative_path, confidence, observed_at)
		VALUES ('ambiguous', 'downloads', ?, 'ambiguous', 1)`, relative); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageUnknown || !containsReasonStartsWith(usage.Reasons, "ambiguous_link:") {
		t.Fatalf("ambiguous link not protected: %+v, %v", usage, err)
	}
	if _, err := db.Exec("DELETE FROM torrent_file_links"); err != nil {
		t.Fatal(err)
	}

	legacyHash := strings.Repeat("d", 40)
	if _, err := db.Exec(`INSERT INTO download_jobs
		(hash, original_title, release_year, selected_file_index, selected_file_name,
		status, created_at, updated_at)
		VALUES (?, 'Film', 2016, 0, 'Film (2016).mkv', 'ready', 1, 1)`, legacyHash); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageTorrentLinked || !containsReason(usage.Reasons, "legacy_job:"+legacyHash+":ready") {
		t.Fatalf("legacy job not protected: %+v, %v", usage, err)
	}
	if _, err := db.Exec(`UPDATE download_jobs SET status = 'completed' WHERE hash = ?`, legacyHash); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageFree {
		t.Fatalf("completed legacy job blocks: %+v, %v", usage, err)
	}

	stage := filepath.Join(roots.Media, ".reelshelf-torrents", legacyHash, "Film (2016).mkv")
	if err := os.MkdirAll(filepath.Dir(stage), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(targetPath, stage); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageTorrentLinked || !containsReasonStartsWith(usage.Reasons, "hardlink_staging:") {
		t.Fatalf("hardlink staging not protected: %+v, %v", usage, err)
	}
	if err := os.Remove(stage); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageFree {
		t.Fatalf("removed hardlink still blocks: %+v, %v", usage, err)
	}

	markerDir := filepath.Join(roots.Downloads, "Film (2016)")
	if err := os.WriteFile(filepath.Join(markerDir, OwnerMarker), []byte(legacyHash+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageUnknown || !containsReason(usage.Reasons, "owner_marker_unconfirmed:"+legacyHash) {
		t.Fatalf("stale owner marker not kept uncertain: %+v, %v", usage, err)
	}
	if _, err := db.Exec(`UPDATE download_jobs SET status = 'ready' WHERE hash = ?`, legacyHash); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageTorrentLinked || !containsReason(usage.Reasons, "owner_marker:"+legacyHash) {
		t.Fatalf("active owner marker not protected: %+v, %v", usage, err)
	}
}

func TestInspectFileUsagePendingOperationsAndMultipleTasks(t *testing.T) {
	db := openFileguardTestDB(t)
	roots, _ := testRoots(t)
	ctx := context.Background()
	relative := "Shared/movie.mkv"
	targetPath := filepath.Join(roots.Downloads, filepath.FromSlash(relative))
	writeTestFile(t, targetPath, "video")
	target := Target{Root: RootDownloads, RelativePath: relative}
	mediaPath := filepath.Join(roots.Media, filepath.FromSlash(relative))
	writeTestFile(t, mediaPath, "video")
	mediaTarget := Target{Root: RootMedia, RelativePath: relative}

	hashA := strings.Repeat("e", 40)
	hashB := strings.Repeat("f", 40)
	taskA := insertTestTask(t, db, hashA, "Shared A", "Shared", true)
	taskB := insertTestTask(t, db, hashB, "Shared B", "Shared", true)
	fileID := insertTestDownloadedFile(t, db, relative, "")
	if _, err := db.Exec(`INSERT INTO torrent_file_links
		(task_id, downloaded_file_id, info_hash, root_kind, relative_path, link_kind, confidence, observed_at)
		VALUES (?, ?, ?, 'downloads', ?, 'path', 'confirmed', 1)`, taskA, fileID, hashA, relative); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO torrent_file_links
		(task_id, downloaded_file_id, info_hash, root_kind, relative_path, link_kind, confidence, observed_at)
		VALUES (?, ?, ?, 'downloads', ?, 'path', 'confirmed', 1)`, taskB, fileID, hashB, relative); err != nil {
		t.Fatal(err)
	}
	source := &fakeSafetySource{}
	usage, err := InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageTorrentLinked {
		t.Fatalf("shared file should be linked: %+v, %v", usage, err)
	}
	if _, err := db.Exec(`UPDATE torrent_tasks SET operation_state = 'removed', removed_at = 1 WHERE id = ?`, taskA); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageTorrentLinked {
		t.Fatalf("releasing one task released shared file: %+v, %v", usage, err)
	}
	if _, err := db.Exec(`UPDATE torrent_tasks SET operation_state = 'removed', removed_at = 1 WHERE id = ?`, taskB); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageFree {
		t.Fatalf("released shared file still blocked: %+v, %v", usage, err)
	}

	if _, err := db.Exec(`INSERT INTO operation_history
		(type, title, status, created_at, source_path, target_path)
		VALUES ('rename', 'Переименование', 'running', 1, ?, 'Shared/renamed.mkv')`, relative); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, mediaTarget)
	if err != nil || usage.State != UsageOperationInProgress {
		t.Fatalf("pending media operation not detected: %+v, %v", usage, err)
	}
	// Библиотечная операция относится к медиатеке и не должна блокировать
	// файл загрузок с тем же относительным путём.
	usage, err = InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageFree {
		t.Fatalf("media operation blocked downloads file: %+v, %v", usage, err)
	}
	if _, err := db.Exec(`UPDATE operation_history SET status = 'partial', phase = 'ambiguous'`); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, mediaTarget)
	if err != nil || usage.State != UsageRecoveryRequired {
		t.Fatalf("ambiguous operation not marked recovery: %+v, %v", usage, err)
	}
	if _, err := db.Exec(`UPDATE operation_history SET status = 'error', phase = 'rolled_back'`); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, mediaTarget)
	if err != nil || usage.State != UsageFree {
		t.Fatalf("terminal operation still blocks: %+v, %v", usage, err)
	}

	if _, err := db.Exec(`INSERT INTO file_imports
		(source_relative_path, target_relative_path, state, phase, created_at, updated_at)
		VALUES (?, 'Film (2016)/Film (2016).mkv', 'recovery_required', 'prepared', 1, 1)`, relative); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageRecoveryRequired {
		t.Fatalf("unresolved import not detected: %+v, %v", usage, err)
	}
}

func TestInspectFileUsageProtectsIncompleteAndPartFiles(t *testing.T) {
	db := openFileguardTestDB(t)
	roots, _ := testRoots(t)
	ctx := context.Background()
	downloadDir := filepath.Join(roots.Downloads, "Film (2016)")
	incompleteDir := filepath.Join(roots.Downloads, ".incomplete")
	partPath := filepath.Join(downloadDir, "Film (2016).mkv.part")
	incompletePath := filepath.Join(incompleteDir, "Film (2016).mkv")
	incompletePartPath := filepath.Join(incompleteDir, "Film (2016).mkv.part")
	independentPath := filepath.Join(roots.Downloads, "Other", "independent.mkv")
	for _, file := range []string{partPath, incompletePath, incompletePartPath, independentPath} {
		writeTestFile(t, file, "data")
	}
	hash := strings.Repeat("1", 40)
	source := &fakeSafetySource{
		incompleteDirEnabled: true,
		incompleteDir:        incompleteDir,
		torrents: []downloads.SafetyTorrent{{
			Hash: hash, Name: "Film (2016)", DownloadDir: downloadDir, State: "downloading", Status: 4,
			Files: []downloads.SafetyTorrentFile{{
				Index: 0, Name: "Film (2016).mkv", Size: 4, Downloaded: 2, Progress: 0.5, Wanted: true, WantedKnown: true,
			}},
		}},
	}
	for _, relative := range []string{
		"Film (2016)/Film (2016).mkv.part",
		".incomplete/Film (2016).mkv",
		".incomplete/Film (2016).mkv.part",
	} {
		usage, err := InspectFileUsage(ctx, db, source, roots, Target{Root: RootDownloads, RelativePath: relative})
		if err != nil || usage.State == UsageFree {
			t.Fatalf("incomplete file %q was released: %+v, %v", relative, usage, err)
		}
	}
	usage, err := InspectFileUsage(ctx, db, source, roots, Target{Root: RootDownloads, RelativePath: "Other/independent.mkv"})
	if err != nil || usage.State != UsageFree {
		t.Fatalf("independent file blocked by incomplete configuration: %+v, %v", usage, err)
	}

	source.incompleteConfigUnknown = true
	usage, err = InspectFileUsage(ctx, db, source, roots, Target{Root: RootDownloads, RelativePath: "Other/independent.mkv"})
	if err != nil || usage.State != UsageUnknown || !containsReason(usage.Reasons, "transmission_incomplete_dir_unknown") {
		t.Fatalf("unknown incomplete configuration must block: %+v, %v", usage, err)
	}
	source.incompleteConfigUnknown = false
	source.incompleteDir = "relative/.incomplete"
	usage, err = InspectFileUsage(ctx, db, source, roots, Target{Root: RootDownloads, RelativePath: "Other/independent.mkv"})
	if err != nil || usage.State != UsageUnknown || !containsReason(usage.Reasons, "transmission_incomplete_dir_invalid") {
		t.Fatalf("invalid incomplete configuration must block: %+v, %v", usage, err)
	}
	source.incompleteDirEnabled = false
	source.incompleteDir = ""
	usage, err = InspectFileUsage(ctx, db, source, roots, Target{Root: RootDownloads, RelativePath: "Film (2016)/Film (2016).mkv.part"})
	if err != nil || usage.State != UsageTorrentLinked {
		t.Fatalf(".part file in download directory was released without incomplete dir: %+v, %v", usage, err)
	}
}

func TestInspectFileUsageVerifiesProvidedFileIdentity(t *testing.T) {
	db := openFileguardTestDB(t)
	roots, _ := testRoots(t)
	ctx := context.Background()
	relative := "Film (2016)/Film (2016).mkv"
	targetPath := filepath.Join(roots.Downloads, filepath.FromSlash(relative))
	writeTestFile(t, targetPath, "video")
	info, err := os.Lstat(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := FileIdentity(info)
	if err != nil {
		t.Fatal(err)
	}
	source := &fakeSafetySource{}
	usage, err := InspectFileUsage(ctx, db, source, roots, Target{
		Root: RootDownloads, RelativePath: relative, FileIdentity: identity,
	})
	if err != nil || usage.State != UsageFree {
		t.Fatalf("matching identity rejected: %+v, %v", usage, err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, Target{
		Root: RootDownloads, RelativePath: relative, FileIdentity: "different-identity",
	})
	if err != nil || usage.State != UsageUnknown || !containsReason(usage.Reasons, "file_identity_mismatch") {
		t.Fatalf("mismatched identity accepted: %+v, %v", usage, err)
	}
	writeTestFile(t, targetPath, "replaced with longer content")
	usage, err = InspectFileUsage(ctx, db, source, roots, Target{
		Root: RootDownloads, RelativePath: relative, FileIdentity: identity,
	})
	if err != nil || usage.State != UsageUnknown || !containsReason(usage.Reasons, "file_identity_mismatch") {
		t.Fatalf("replaced file accepted with old identity: %+v, %v", usage, err)
	}
	if err := os.Remove(targetPath); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, Target{
		Root: RootDownloads, RelativePath: relative, FileIdentity: identity,
	})
	if err != nil || usage.State != UsageUnknown || !containsReason(usage.Reasons, "file_missing") {
		t.Fatalf("missing file with identity accepted: %+v, %v", usage, err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, Target{Root: RootDownloads, RelativePath: relative})
	if err != nil || usage.State != UsageUnknown || !containsReason(usage.Reasons, "file_missing") {
		t.Fatalf("missing file without identity accepted: %+v, %v", usage, err)
	}
	if err := os.MkdirAll(filepath.Join(roots.Downloads, "Directory"), 0755); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, Target{Root: RootDownloads, RelativePath: "Directory"})
	if err != nil || usage.State != UsageUnknown || !containsReason(usage.Reasons, "file_not_regular") {
		t.Fatalf("non-regular file accepted: %+v, %v", usage, err)
	}
}

func TestInspectFileUsageChecksOwnerMarkersInAncestors(t *testing.T) {
	db := openFileguardTestDB(t)
	roots, _ := testRoots(t)
	ctx := context.Background()
	relative := "Owner (2016)/extras/clip.mkv"
	writeTestFile(t, filepath.Join(roots.Downloads, filepath.FromSlash(relative)), "video")
	hash := strings.Repeat("2", 40)
	insertTestTask(t, db, hash, "Owner (2016)", "", true)
	if err := os.WriteFile(filepath.Join(roots.Downloads, "Owner (2016)", OwnerMarker),
		[]byte(hash+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	source := &fakeSafetySource{}
	usage, err := InspectFileUsage(ctx, db, source, roots, Target{Root: RootDownloads, RelativePath: relative})
	if err != nil || usage.State != UsageTorrentLinked || !containsReason(usage.Reasons, "owner_marker:"+hash) {
		t.Fatalf("nested owner marker was not found: %+v, %v", usage, err)
	}
}

func TestInspectFileUsageScopesAmbiguousHistoricalLinks(t *testing.T) {
	db := openFileguardTestDB(t)
	roots, _ := testRoots(t)
	ctx := context.Background()
	relatedRelative := "Film (2016)/Film (2016).mkv"
	independentRelative := "Other/other.mkv"
	writeTestFile(t, filepath.Join(roots.Downloads, filepath.FromSlash(relatedRelative)), "video")
	writeTestFile(t, filepath.Join(roots.Downloads, filepath.FromSlash(independentRelative)), "video")
	if _, err := db.Exec(`INSERT INTO torrent_file_links
		(info_hash, root_kind, relative_path, link_kind, confidence, observed_at)
		VALUES ('ambiguous', 'downloads', ?, 'path', 'ambiguous', 1)`, relatedRelative); err != nil {
		t.Fatal(err)
	}
	source := &fakeSafetySource{}
	independent, err := InspectFileUsage(ctx, db, source, roots, Target{
		Root: RootDownloads, RelativePath: independentRelative,
	})
	if err != nil || independent.State != UsageFree {
		t.Fatalf("ambiguous link blocked independent file: %+v, %v", independent, err)
	}
	related, err := InspectFileUsage(ctx, db, source, roots, Target{
		Root: RootDownloads, RelativePath: relatedRelative,
	})
	if err != nil || related.State != UsageUnknown || !containsReasonStartsWith(related.Reasons, "ambiguous_link:") {
		t.Fatalf("ambiguous link did not block related file: %+v, %v", related, err)
	}

	info, err := os.Lstat(filepath.Join(roots.Downloads, filepath.FromSlash(relatedRelative)))
	if err != nil {
		t.Fatal(err)
	}
	identity, err := FileIdentity(info)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE torrent_file_links SET relative_path = 'Old/renamed.mkv', file_identity = ?`, identity); err != nil {
		t.Fatal(err)
	}
	related, err = InspectFileUsage(ctx, db, source, roots, Target{
		Root: RootDownloads, RelativePath: relatedRelative,
	})
	if err != nil || related.State != UsageUnknown {
		t.Fatalf("ambiguous link with matching identity released related file: %+v, %v", related, err)
	}
	independent, err = InspectFileUsage(ctx, db, source, roots, Target{
		Root: RootDownloads, RelativePath: independentRelative,
	})
	if err != nil || independent.State != UsageFree {
		t.Fatalf("ambiguous link with other identity blocked independent file: %+v, %v", independent, err)
	}

	fileID := insertTestDownloadedFile(t, db, independentRelative, "")
	if _, err := db.Exec(`UPDATE torrent_file_links SET relative_path = 'Old/other.mkv',
		file_identity = NULL, downloaded_file_id = ?`, fileID); err != nil {
		t.Fatal(err)
	}
	independent, err = InspectFileUsage(ctx, db, source, roots, Target{
		Root: RootDownloads, RelativePath: independentRelative,
	})
	if err != nil || independent.State != UsageUnknown {
		t.Fatalf("ambiguous link by downloaded file id did not block: %+v, %v", independent, err)
	}
	related, err = InspectFileUsage(ctx, db, source, roots, Target{
		Root: RootDownloads, RelativePath: relatedRelative,
	})
	if err != nil || related.State != UsageFree {
		t.Fatalf("ambiguous link blocked unrelated file by stale path: %+v, %v", related, err)
	}
}

func TestInspectFileUsageMatchesPendingImportByDownloadedFileID(t *testing.T) {
	db := openFileguardTestDB(t)
	roots, _ := testRoots(t)
	ctx := context.Background()
	currentRelative := "Current/renamed-film.mkv"
	staleRelative := "Old/stale-name.mkv"
	targetRelative := "Library (2016)/Library (2016).mkv"
	writeTestFile(t, filepath.Join(roots.Downloads, filepath.FromSlash(currentRelative)), "source video")
	writeTestFile(t, filepath.Join(roots.Media, filepath.FromSlash(targetRelative)), "target video")
	fileID := insertTestDownloadedFile(t, db, currentRelative, "")
	if _, err := db.Exec(`INSERT INTO file_imports
		(source_file_id, source_relative_path, target_relative_path, state, phase, created_at, updated_at)
		VALUES (?, ?, ?, 'queued', 'prepared', 1, 1)`, fileID, staleRelative, targetRelative); err != nil {
		t.Fatal(err)
	}
	source := &fakeSafetySource{}
	downloadsUsage, err := InspectFileUsage(ctx, db, source, roots, Target{
		Root: RootDownloads, RelativePath: currentRelative,
	})
	if err != nil || downloadsUsage.State != UsageOperationInProgress {
		t.Fatalf("pending import source matched by file ID was released: %+v, %v", downloadsUsage, err)
	}
	explicitIDUsage, err := InspectFileUsage(ctx, db, source, roots, Target{
		Root: RootDownloads, RelativePath: currentRelative, DownloadedFileID: fileID,
	})
	if err != nil || explicitIDUsage.State != UsageOperationInProgress {
		t.Fatalf("pending import source with explicit file ID was released: %+v, %v", explicitIDUsage, err)
	}
	mediaUsage, err := InspectFileUsage(ctx, db, source, roots, Target{
		Root: RootMedia, RelativePath: targetRelative,
	})
	if err != nil || mediaUsage.State != UsageOperationInProgress {
		t.Fatalf("pending import target was released: %+v, %v", mediaUsage, err)
	}
}

func TestPendingImportPathsAreScopedByRoot(t *testing.T) {
	db := openFileguardTestDB(t)
	roots, _ := testRoots(t)
	ctx := context.Background()
	sourceRelative := "source.mkv"
	targetRelative := "Target (2016)/Target (2016).mkv"
	sourcePath := filepath.Join(roots.Downloads, filepath.FromSlash(sourceRelative))
	targetPath := filepath.Join(roots.Media, filepath.FromSlash(targetRelative))
	writeTestFile(t, sourcePath, "downloads source")
	writeTestFile(t, targetPath, "media target")
	// Одинаковые относительные пути существуют в обоих настроенных корнях.
	writeTestFile(t, filepath.Join(roots.Media, filepath.FromSlash(sourceRelative)), "independent media file")
	writeTestFile(t, filepath.Join(roots.Downloads, filepath.FromSlash(targetRelative)), "independent downloads file")
	info, err := os.Lstat(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	sourceIdentity, err := FileIdentity(info)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO file_imports
		(source_relative_path, source_file_identity, target_relative_path, state, phase, created_at, updated_at)
		VALUES (?, ?, ?, 'queued', 'prepared', 1, 1)`,
		sourceRelative, sourceIdentity, targetRelative); err != nil {
		t.Fatal(err)
	}
	source := &fakeSafetySource{}
	for _, test := range []struct {
		name   string
		target Target
		want   string
	}{
		{
			name:   "import source",
			target: Target{Root: RootDownloads, RelativePath: sourceRelative},
			want:   UsageOperationInProgress,
		},
		{
			name:   "import target",
			target: Target{Root: RootMedia, RelativePath: targetRelative},
			want:   UsageOperationInProgress,
		},
		{
			name:   "same relative path in media root",
			target: Target{Root: RootMedia, RelativePath: sourceRelative},
			want:   UsageFree,
		},
		{
			name:   "target relative path in downloads root",
			target: Target{Root: RootDownloads, RelativePath: targetRelative},
			want:   UsageFree,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			usage, err := InspectFileUsage(ctx, db, source, roots, test.target)
			if err != nil || usage.State != test.want {
				t.Fatalf("usage: got %+v, want %s, err=%v", usage, test.want, err)
			}
		})
	}

	hardlink := filepath.Join(roots.Media, "hardlink-source.mkv")
	if err := os.Link(sourcePath, hardlink); err != nil {
		t.Fatal(err)
	}
	usage, err := InspectFileUsage(ctx, db, source, roots, Target{
		Root: RootMedia, RelativePath: "hardlink-source.mkv",
	})
	if err != nil || usage.State != UsageOperationInProgress {
		t.Fatalf("identity/hardlink of pending import source was released: %+v, %v", usage, err)
	}
}

func TestPendingLibraryOperationPathIsScopedToMediaRoot(t *testing.T) {
	db := openFileguardTestDB(t)
	roots, _ := testRoots(t)
	ctx := context.Background()
	relative := "same-name.mkv"
	writeTestFile(t, filepath.Join(roots.Media, filepath.FromSlash(relative)), "media video")
	writeTestFile(t, filepath.Join(roots.Downloads, filepath.FromSlash(relative)), "downloads video")
	if _, err := db.Exec(`INSERT INTO operation_history
		(type, title, status, created_at, source_path, target_path)
		VALUES ('rename', 'Переименование', 'running', 1, ?, 'renamed.mkv')`, relative); err != nil {
		t.Fatal(err)
	}
	source := &fakeSafetySource{}
	mediaUsage, err := InspectFileUsage(ctx, db, source, roots, Target{
		Root: RootMedia, RelativePath: relative,
	})
	if err != nil || mediaUsage.State != UsageOperationInProgress {
		t.Fatalf("pending library operation did not block media file: %+v, %v", mediaUsage, err)
	}
	downloadsUsage, err := InspectFileUsage(ctx, db, source, roots, Target{
		Root: RootDownloads, RelativePath: relative,
	})
	if err != nil || downloadsUsage.State != UsageFree {
		t.Fatalf("pending library operation blocked downloads file: %+v, %v", downloadsUsage, err)
	}
}

func containsReason(reasons []string, want string) bool {
	for _, reason := range reasons {
		if reason == want {
			return true
		}
	}
	return false
}

func containsReasonStartsWith(reasons []string, prefix string) bool {
	for _, reason := range reasons {
		if strings.HasPrefix(reason, prefix) {
			return true
		}
	}
	return false
}
