package webapp

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reelshelf/server/internal/downloads"
)

func TestServerStartsWhenDownloadsRootIsMissing(t *testing.T) {
	root := t.TempDir()
	db, err := OpenDatabase(filepath.Join(root, "startup.sqlite"), "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	missing := filepath.Join(root, "missing-downloads")
	media := filepath.Join(root, "media")
	if err := os.Mkdir(media, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE app_settings SET downloads_path = ?, media_path = ? WHERE id = 1`,
		missing, media); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO legacy_download_jobs
		(hash, original_title, release_year, selected_file_index, selected_file_name,
		status, created_at, updated_at) VALUES (?, 'Film', 2016, 0, 'Film (2016).mkv', 'ready', 1, 1)`,
		strings.Repeat("a", 40)); err != nil {
		t.Fatal(err)
	}
	app, err := New(Config{
		SessionTTL: 3600,
		Assets:     root,
		Transmission: downloads.Options{
			BaseURL:   "http://127.0.0.1:1",
			TimeoutMs: 100,
		},
	}, db)
	if err != nil {
		t.Fatalf("server initialization failed with missing downloads root: %v", err)
	}
	defer func() {
		app.Stop()
		app.Drain()
	}()
	for _, path := range []string{"/api/auth/status", "/api/health", "/api/library"} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		recorder := httptest.NewRecorder()
		app.ServeHTTP(recorder, request)
		want := http.StatusOK
		if path == "/api/library" {
			want = http.StatusUnauthorized
		}
		if recorder.Code != want {
			t.Fatalf("%s: got %d, want %d: %s", path, recorder.Code, want, recorder.Body.String())
		}
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing downloads root was created: %v", err)
	}
	var status string
	if err := db.QueryRow(`SELECT status FROM legacy_download_jobs WHERE hash = ?`, strings.Repeat("a", 40)).Scan(&status); err != nil || status != "ready" {
		t.Fatalf("download job changed: %q, %v", status, err)
	}
}
