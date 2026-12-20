package downloadedfiles

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	sqlite3 "github.com/mattn/go-sqlite3"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/fileguard"
)

type measuringDriver struct {
	base    driver.Driver
	counter *atomic.Int64
}

func (d measuringDriver) Open(name string) (driver.Conn, error) {
	conn, err := d.base.Open(name)
	if err != nil {
		return nil, err
	}
	return &measuringConn{Conn: conn, counter: d.counter}, nil
}

type measuringConn struct {
	driver.Conn
	counter *atomic.Int64
}

func (c *measuringConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.counter.Add(1)
	if queryer, ok := c.Conn.(driver.QueryerContext); ok {
		return queryer.QueryContext(ctx, query, args)
	}
	return nil, driver.ErrSkip
}

func (c *measuringConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.counter.Add(1)
	if execer, ok := c.Conn.(driver.ExecerContext); ok {
		return execer.ExecContext(ctx, query, args)
	}
	return nil, driver.ErrSkip
}

func (c *measuringConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	c.counter.Add(1)
	if preparer, ok := c.Conn.(driver.ConnPrepareContext); ok {
		return preparer.PrepareContext(ctx, query)
	}
	return c.Conn.Prepare(query)
}

func (c *measuringConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if beginner, ok := c.Conn.(driver.ConnBeginTx); ok {
		return beginner.BeginTx(ctx, opts)
	}
	return c.Conn.Begin()
}

var measureDriverSeq atomic.Int64

func openMeasuringDB(tb testing.TB, counter *atomic.Int64) *sql.DB {
	tb.Helper()
	name := fmt.Sprintf("sqlite3-measure-%d", measureDriverSeq.Add(1))
	sql.Register(name, measuringDriver{base: &sqlite3.SQLiteDriver{}, counter: counter})
	databasePath := filepath.Join(tb.TempDir(), "downloads.sqlite")
	path, err := filepath.Abs(databasePath)
	if err != nil {
		tb.Fatal(err)
	}
	databaseURL := url.URL{
		Scheme:   "file",
		Path:     "/" + strings.TrimPrefix(filepath.ToSlash(path), "/"),
		RawQuery: "mode=rwc&_foreign_keys=on&_busy_timeout=5000&_txlock=immediate",
	}
	db, err := sql.Open(name, databaseURL.String())
	if err != nil {
		tb.Fatal(err)
	}
	files, err := filepath.Glob("../../migrations/*.sql")
	if err != nil {
		tb.Fatal(err)
	}
	sort.Strings(files)
	for _, file := range files {
		source, err := os.ReadFile(file)
		if err != nil {
			tb.Fatal(err)
		}
		for _, statement := range strings.Split(string(source), "--> statement-breakpoint") {
			if strings.TrimSpace(statement) == "" {
				continue
			}
			if _, err := db.Exec(statement); err != nil {
				tb.Fatalf("%s: %v", filepath.Base(file), err)
			}
		}
	}
	if _, err := db.Exec(`INSERT INTO app_settings
		(id, schema_version, revision, scan_interval_seconds) VALUES (1, 1, 1, 300)`); err != nil {
		tb.Fatal(err)
	}
	return db
}

func newMeasuringEnv(tb testing.TB, source *fakeSource, counter *atomic.Int64) *testEnv {
	tb.Helper()
	root, err := filepath.EvalSymlinks(tb.TempDir())
	if err != nil {
		tb.Fatal(err)
	}
	downloadsRoot := filepath.Join(root, "downloads")
	mediaRoot := filepath.Join(root, "media")
	for _, directory := range []string{downloadsRoot, mediaRoot} {
		if err := os.MkdirAll(directory, 0755); err != nil {
			tb.Fatal(err)
		}
	}
	db := openMeasuringDB(tb, counter)
	if _, err := db.Exec("UPDATE app_settings SET downloads_path = ?, media_path = ? WHERE id = 1",
		downloadsRoot, mediaRoot); err != nil {
		tb.Fatal(err)
	}
	if source != nil {
		source.set(healthySnapshot(), nil)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var torrentSource fileguard.TorrentSource
	if source != nil {
		torrentSource = source
	}
	svc, err := New(ctx, db, torrentSource, nil, nil)
	if err != nil {
		tb.Fatal(err)
	}
	env := &testEnv{svc: svc, db: db, root: downloadsRoot, media: mediaRoot, cancel: cancel, source: source}
	tb.Cleanup(func() {
		cancel()
		svc.Drain()
		db.Close()
	})
	return env
}

func writeMeasuringFile(tb testing.TB, root, relative, content string) {
	tb.Helper()
	path := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		tb.Fatal(err)
	}
}

func waitForMeasuringScan(tb testing.TB, env *testEnv, trigger string) error {
	tb.Helper()
	if active := env.svc.running(); active != nil {
		<-active.done
	}
	scan, err := env.svc.start(trigger)
	if err != nil {
		return err
	}
	<-scan.done
	return scan.err
}

func TestStatePageReadsSharedSnapshotQueriesOnce(t *testing.T) {
	// Базовая загрузка/выборка страницы выполняет 6 запросов, а общий
	// read-only снимок использования — ещё 8 (4 незавершённые операции и
	// 4 таблицы задач/связей/истории). Число файлов страницы не должно
	// увеличивать количество запросов.
	const expectedQueries = 14
	var observed []int64
	for _, count := range []int{3, 12} {
		t.Run(fmt.Sprintf("files=%d", count), func(t *testing.T) {
			counter := &atomic.Int64{}
			source := &fakeSource{}
			env := newMeasuringEnv(t, source, counter)
			for index := 0; index < count; index++ {
				writeMeasuringFile(t, env.root, fmt.Sprintf("Dir/file-%02d.mkv", index), "video")
			}
			stage := filepath.Join(env.media, ".reelshelf-torrents", "stage")
			if err := os.MkdirAll(stage, 0755); err != nil {
				t.Fatal(err)
			}
			for index := 0; index < 20; index++ {
				if err := os.WriteFile(filepath.Join(stage, fmt.Sprintf("stage-%02d.mkv", index)), []byte("stage"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			torrents := make([]downloads.SafetyTorrent, 0, 4)
			for torrentIndex := 0; torrentIndex < 4; torrentIndex++ {
				files := make([]downloads.SafetyTorrentFile, 0, 4)
				for fileIndex := 0; fileIndex < 4; fileIndex++ {
					index := torrentIndex*4 + fileIndex
					files = append(files, testFile(fileIndex, fmt.Sprintf("Dir/file-%02d.mkv", index), 5, 5))
				}
				torrents = append(torrents, testTorrent(testHash(100+torrentIndex), fmt.Sprintf("Torrent %d", torrentIndex), env.root, 0, files...))
			}
			source.set(healthySnapshot(torrents...), nil)
			if err := env.svc.WaitForScan("manual"); err != nil {
				t.Fatalf("scan failed: %v", err)
			}
			counter.Store(0)
			state, err := env.svc.StatePage(context.Background(), count, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(state.Files) != count {
				t.Fatalf("files returned: %d", len(state.Files))
			}
			queries := counter.Load()
			t.Logf("StatePage(files=%d) SQL queries=%d", count, queries)
			if queries != expectedQueries {
				t.Fatalf("StatePage(files=%d) made %d SQL queries, want %d", count, queries, expectedQueries)
			}
			observed = append(observed, queries)
		})
	}
	if len(observed) == 2 && observed[0] != observed[1] {
		t.Fatalf("SQL query count depends on page size: %v", observed)
	}
}

func BenchmarkMeasureMatchSnapshotFiles(b *testing.B) {
	base, err := filepath.EvalSymlinks(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	root := filepath.Join(base, "downloads")
	if err := os.MkdirAll(filepath.Join(root, "Dir"), 0755); err != nil {
		b.Fatal(err)
	}
	for index := 0; index < 80; index++ {
		writeMeasuringFile(b, root, fmt.Sprintf("Dir/file-%03d.mkv", index), "video")
	}
	walked, err := walkDownloads(context.Background(), root, walkOptions{})
	if err != nil || len(walked.files) != 80 {
		b.Fatalf("walked: %d, %v", len(walked.files), err)
	}
	torrents := make([]downloads.SafetyTorrent, 0, 20)
	for torrentIndex := 0; torrentIndex < 20; torrentIndex++ {
		files := make([]downloads.SafetyTorrentFile, 0, 4)
		for fileIndex := 0; fileIndex < 4; fileIndex++ {
			index := torrentIndex*4 + fileIndex
			files = append(files, testFile(fileIndex, fmt.Sprintf("Dir/file-%03d.mkv", index), 5, 5))
		}
		torrents = append(torrents, testTorrent(testHash(200+torrentIndex),
			fmt.Sprintf("Torrent %d", torrentIndex), root, 0, files...))
	}
	snapshot := healthySnapshot(torrents...)
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		files := matchSnapshotFiles(root, walked.files, snapshot, true)
		if len(files) != 80 {
			b.Fatal("unexpected result count")
		}
	}
}

func BenchmarkMeasureStatePageSnapshot(b *testing.B) {
	counter := &atomic.Int64{}
	source := &fakeSource{}
	env := newMeasuringEnv(b, source, counter)
	for index := 0; index < 20; index++ {
		writeMeasuringFile(b, env.root, fmt.Sprintf("Dir/file-%02d.mkv", index), "video")
	}
	for _, root := range []string{env.root, env.media} {
		stage := filepath.Join(root, ".reelshelf-torrents", "stage")
		if err := os.MkdirAll(stage, 0755); err != nil {
			b.Fatal(err)
		}
		for index := 0; index < 100; index++ {
			writeMeasuringFile(b, stage, fmt.Sprintf("stage-%02d.mkv", index), "stage")
		}
	}
	torrents := make([]downloads.SafetyTorrent, 0, 5)
	for torrentIndex := 0; torrentIndex < 5; torrentIndex++ {
		files := make([]downloads.SafetyTorrentFile, 0, 4)
		for fileIndex := 0; fileIndex < 4; fileIndex++ {
			index := torrentIndex*4 + fileIndex
			files = append(files, testFile(fileIndex, fmt.Sprintf("Dir/file-%02d.mkv", index), 5, 5))
		}
		torrents = append(torrents, testTorrent(testHash(300+torrentIndex),
			fmt.Sprintf("Torrent %d", torrentIndex), env.root, 0, files...))
	}
	source.set(healthySnapshot(torrents...), nil)
	if err := waitForMeasuringScan(b, env, "manual"); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		state, err := env.svc.StatePage(context.Background(), 20, 0)
		if err != nil || len(state.Files) != 20 {
			b.Fatalf("state: %d, %v", len(state.Files), err)
		}
	}
}
