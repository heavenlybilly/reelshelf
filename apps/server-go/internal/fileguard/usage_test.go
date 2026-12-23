package fileguard

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reelshelf/server/internal/downloads"
)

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
	if _, err := db.Exec(`INSERT INTO legacy_download_jobs
		(hash, original_title, release_year, selected_file_index, selected_file_name,
		status, created_at, updated_at)
		VALUES (?, 'Film', 2016, 0, 'Film (2016).mkv', 'ready', 1, 1)`, legacyHash); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageTorrentLinked || !containsReason(usage.Reasons, "legacy_job:"+legacyHash+":ready") {
		t.Fatalf("legacy job not protected: %+v, %v", usage, err)
	}
	if _, err := db.Exec(`UPDATE legacy_download_jobs SET status = 'completed' WHERE hash = ?`, legacyHash); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageFree {
		t.Fatalf("completed legacy job blocks: %+v, %v", usage, err)
	}

	if _, err := db.Exec(`UPDATE legacy_download_jobs SET add_pending=1 WHERE hash=?`, legacyHash); err != nil {
		t.Fatal(err)
	}
	usage, err = InspectFileUsage(ctx, db, source, roots, target)
	if err != nil || usage.State != UsageTorrentLinked || !containsReason(usage.Reasons, "legacy_job:"+legacyHash+":pending_add") {
		t.Fatalf("unconfirmed legacy add not protected: %+v, %v", usage, err)
	}
	if _, err := db.Exec(`UPDATE legacy_download_jobs SET add_pending=0 WHERE hash=?`, legacyHash); err != nil {
		t.Fatal(err)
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
	if _, err := db.Exec(`UPDATE legacy_download_jobs SET status = 'ready' WHERE hash = ?`, legacyHash); err != nil {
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
