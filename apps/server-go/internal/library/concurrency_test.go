package library

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"reelshelf/server/internal/oplock"
	"reelshelf/server/internal/storage"
)

type operationFixture struct {
	db       *sql.DB
	lib      *service
	root     string
	media    string
	id       int64
	relative string
	source   string
	trashRel string
	trash    string
}

func newOperationFixture(t *testing.T, trashed bool) *operationFixture {
	t.Helper()
	db := openLibraryTestDB(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(root, "media")
	if err := os.Mkdir(media, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE app_settings SET media_path = ? WHERE id = 1`, media); err != nil {
		t.Fatal(err)
	}
	relative := "Film (2016)/Film (2016).mkv"
	source := filepath.Join(media, filepath.FromSlash(relative))
	trashRel := ".reelshelf-trash/1-1/Film (2016).mkv"
	trash := filepath.Join(media, filepath.FromSlash(trashRel))
	if trashed {
		if err := os.MkdirAll(filepath.Dir(trash), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(trash, []byte("video"), 0644); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(source), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(source, []byte("video"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	movie, err := db.Exec(`INSERT INTO movies (original_title, release_year, created_at, updated_at)
		VALUES ('Film', 2016, 1, 1)`)
	if err != nil {
		t.Fatal(err)
	}
	movieID, _ := movie.LastInsertId()
	var mediaID int64
	if trashed {
		row, err := db.Exec(`INSERT INTO media_files
			(relative_path, display_name, original_file_name, extension, structure_status, movie_id,
			size_bytes, modified_at, original_relative_path, trash_relative_path, trashed_at,
			discovered_at, last_seen_at)
			VALUES (?, 'Film', 'Film (2016).mkv', '.mkv', 'valid', ?, 5, 1, ?, ?, 2, 1, 1)`,
			trashRel, movieID, relative, trashRel)
		if err != nil {
			t.Fatal(err)
		}
		mediaID, _ = row.LastInsertId()
	} else {
		row, err := db.Exec(`INSERT INTO media_files
			(relative_path, display_name, original_file_name, extension, structure_status, movie_id,
			size_bytes, modified_at, discovered_at, last_seen_at)
			VALUES (?, 'Film', 'Film (2016).mkv', '.mkv', 'valid', ?, 5, 1, 1, 1)`,
			relative, movieID)
		if err != nil {
			t.Fatal(err)
		}
		mediaID, _ = row.LastInsertId()
	}
	lib, err := New(context.Background(), db, false, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	return &operationFixture{db: db, lib: lib, root: root, media: media, id: mediaID,
		relative: relative, source: source, trashRel: trashRel, trash: trash}
}

func waitForGateWaiters(t *testing.T, gate *oplock.Gate, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if gate.Waiters() >= want {
			return
		}
		runtime.Gosched()
	}
	t.Fatalf("operation did not wait for shared gate: waiters=%d want=%d", gate.Waiters(), want)
}

func blockingScanGuard(t *testing.T, root string, blockedCall int) (*storage.Guard, <-chan struct{}, func()) {
	t.Helper()
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	calls := 0
	provider := func() ([]storage.MountEntry, error) {
		mu.Lock()
		calls++
		call := calls
		mu.Unlock()
		if call == blockedCall {
			once.Do(func() { close(entered) })
			<-release
		}
		return []storage.MountEntry{{
			ID: 10, Target: root, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1",
		}}, nil
	}
	return storage.NewWithMountInfo(root, "", provider), entered, func() {
		once.Do(func() {})
		close(release)
	}
}

func TestScanSerializesWithFileMutations(t *testing.T) {
	cases := []struct {
		name    string
		action  string
		trashed bool
		input   MovieInput
		verify  func(*testing.T, *operationFixture)
	}{
		{
			name: "rename", action: "rename", input: MovieInput{Title: "Renamed", Year: 2016},
			verify: func(t *testing.T, f *operationFixture) {
				var relative string
				if err := f.db.QueryRow("SELECT relative_path FROM media_files WHERE id = ?", f.id).Scan(&relative); err != nil {
					t.Fatal(err)
				}
				want := "Renamed (2016)/Renamed (2016).mkv"
				if relative != want {
					t.Fatalf("relative path after rename: %q", relative)
				}
				if _, err := os.Stat(filepath.Join(f.media, filepath.FromSlash(want))); err != nil {
					t.Fatalf("renamed file missing: %v", err)
				}
				if _, err := os.Stat(f.source); !os.IsNotExist(err) {
					t.Fatalf("old file still exists: %v", err)
				}
			},
		},
		{
			name: "trash", action: "trash",
			verify: func(t *testing.T, f *operationFixture) {
				var trashedAt sql.NullInt64
				var relative string
				if err := f.db.QueryRow("SELECT trashed_at, relative_path FROM media_files WHERE id = ?", f.id).
					Scan(&trashedAt, &relative); err != nil {
					t.Fatal(err)
				}
				if !trashedAt.Valid || relative == f.relative {
					t.Fatalf("file not trashed consistently: %v %q", trashedAt, relative)
				}
				if _, err := os.Stat(f.source); !os.IsNotExist(err) {
					t.Fatalf("original file still exists: %v", err)
				}
				if _, err := os.Stat(filepath.Join(f.media, filepath.FromSlash(relative))); err != nil {
					t.Fatalf("trashed file missing: %v", err)
				}
			},
		},
		{
			name: "restore", action: "restore", trashed: true,
			verify: func(t *testing.T, f *operationFixture) {
				var trashedAt sql.NullInt64
				var relative string
				if err := f.db.QueryRow("SELECT trashed_at, relative_path FROM media_files WHERE id = ?", f.id).
					Scan(&trashedAt, &relative); err != nil {
					t.Fatal(err)
				}
				if trashedAt.Valid || relative != f.relative {
					t.Fatalf("file not restored consistently: %v %q", trashedAt, relative)
				}
				if _, err := os.Stat(f.source); err != nil {
					t.Fatalf("restored file missing: %v", err)
				}
				if _, err := os.Stat(f.trash); !os.IsNotExist(err) {
					t.Fatalf("trash file still exists: %v", err)
				}
			},
		},
		{
			name: "delete", action: "delete", trashed: true,
			verify: func(t *testing.T, f *operationFixture) {
				var count int
				if err := f.db.QueryRow("SELECT count(*) FROM media_files WHERE id = ?", f.id).Scan(&count); err != nil {
					t.Fatal(err)
				}
				if count != 0 {
					t.Fatalf("media record survived delete: %d", count)
				}
				if _, err := os.Stat(f.trash); !os.IsNotExist(err) {
					t.Fatalf("deleted file still exists: %v", err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newOperationFixture(t, tc.trashed)
			guard, scanEntered, releaseScan := blockingScanGuard(t, fixture.root, 3)
			fixture.lib.SetStorage(guard)

			scanResult := make(chan error, 1)
			go func() { scanResult <- fixture.lib.WaitForScan() }()
			<-scanEntered

			operationResult := make(chan error, 1)
			go func() {
				_, err := fixture.lib.Execute(tc.action, fixture.id, tc.input)
				operationResult <- err
			}()
			waitForGateWaiters(t, fixture.lib.Gate(), 1)

			// Пока сканирование удерживает блокировку, операция не должна
			// успеть изменить ни файл, ни запись SQLite.
			if tc.trashed {
				if _, err := os.Stat(fixture.trash); err != nil {
					t.Fatalf("mutation ran while scan held gate: %v", err)
				}
			} else {
				if _, err := os.Stat(fixture.source); err != nil {
					t.Fatalf("mutation ran while scan held gate: %v", err)
				}
			}

			releaseScan()
			if err := <-scanResult; err != nil {
				t.Fatalf("scan failed: %v", err)
			}
			if err := <-operationResult; err != nil {
				t.Fatalf("%s failed: %v", tc.action, err)
			}
			tc.verify(t, fixture)
		})
	}
}

func TestConcurrentRenamesOfSameFileStayConsistent(t *testing.T) {
	fixture := newOperationFixture(t, false)
	inputs := []MovieInput{
		{Title: "First", Year: 2016},
		{Title: "Second", Year: 2016},
	}
	start := make(chan struct{})
	results := make(chan error, len(inputs))
	for _, input := range inputs {
		go func(input MovieInput) {
			<-start
			_, err := fixture.lib.Execute("rename", fixture.id, input)
			results <- err
		}(input)
	}
	close(start)
	for range inputs {
		if err := <-results; err != nil {
			t.Fatalf("sequentialized rename returned error: %v", err)
		}
	}
	var relative string
	if err := fixture.db.QueryRow("SELECT relative_path FROM media_files WHERE id = ?", fixture.id).Scan(&relative); err != nil {
		t.Fatal(err)
	}
	if relative != "First (2016)/First (2016).mkv" && relative != "Second (2016)/Second (2016).mkv" {
		t.Fatalf("unexpected final relative path: %q", relative)
	}
	if _, err := os.Stat(filepath.Join(fixture.media, filepath.FromSlash(relative))); err != nil {
		t.Fatalf("final file missing: %v", err)
	}
	if _, err := os.Stat(fixture.source); !os.IsNotExist(err) {
		t.Fatalf("original source still exists: %v", err)
	}
	var count int
	if err := fixture.db.QueryRow("SELECT count(*) FROM media_files WHERE relative_path = ?", relative).Scan(&count); err != nil || count != 1 {
		t.Fatalf("final record count: %d, %v", count, err)
	}
	other := "First (2016)/First (2016).mkv"
	if relative == other {
		other = "Second (2016)/Second (2016).mkv"
	}
	if _, err := os.Stat(filepath.Join(fixture.media, filepath.FromSlash(other))); !os.IsNotExist(err) {
		t.Fatalf("conflicting target exists: %v", err)
	}
}
