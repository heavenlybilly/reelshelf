package webapp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

type testTransport func(*http.Request) (*http.Response, error)

func (fn testTransport) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestTMDBMatchingWritesCardAndKeepsManualLock(t *testing.T) {
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "metadata.sqlite"), "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO movies (id,original_title,release_year,created_at,updated_at)
		VALUES (1,'Café',2016,1,1)`); err != nil {
		t.Fatal(err)
	}

	requests := 0
	tmdb := metadata{db: db, token: "fixture", language: "ru-RU", http: &http.Client{
		Transport: testTransport(func(r *http.Request) (*http.Response, error) {
			requests++
			if r.Header.Get("Authorization") != "Bearer fixture" || r.URL.Query().Get("language") != "ru-RU" {
				t.Fatal("TMDB request omitted its auth or language")
			}
			var payload string
			switch r.URL.Path {
			case "/3/search/movie":
				if r.URL.Query().Get("query") != "Café" || r.URL.Query().Get("year") != "2016" {
					t.Fatal("wrong search parameters")
				}
				payload = `{"results":[{"id":42,"original_title":"Cafe","title":"Кафе","original_language":"fr","release_date":"2016-05-01"}]}`
			case "/3/movie/42":
				payload = `{"id":42,"original_title":"Cafe","title":"Кафе","original_language":"fr","release_date":"2016-05-01","imdb_id":"tt1234567","poster_path":"/poster.jpg"}`
			default:
				t.Fatalf("unexpected TMDB path %s", r.URL.Path)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
		}),
	}}
	result, err := tmdb.search(context.Background(), 1, true)
	if err != nil {
		t.Fatal(err)
	}
	if result.(object)["status"] != "matched" {
		t.Fatalf("unexpected search outcome %v", result)
	}
	var movie struct {
		TMDB      int    `json:"tmdbId"`
		Locked    bool   `json:"metadataMatchLocked"`
		Localized string `json:"localizedTitle"`
	}
	if err := json.Unmarshal(result.(object)["movie"].(json.RawMessage), &movie); err != nil {
		t.Fatal(err)
	}
	if movie.TMDB != 42 || !movie.Locked || movie.Localized != "Кафе" {
		t.Fatalf("invalid movie card: %+v", movie)
	}
	if _, err := tmdb.search(context.Background(), 1, false); err != nil {
		t.Fatal(err)
	}
	if requests != 2 {
		t.Fatalf("automatic search contacted TMDB after manual lock; %d requests", requests)
	}
}
