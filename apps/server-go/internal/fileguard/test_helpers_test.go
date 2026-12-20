package fileguard

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/reconciliation"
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
