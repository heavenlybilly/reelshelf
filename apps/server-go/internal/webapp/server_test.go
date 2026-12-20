package webapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHTTPAuthAndSettingsOnMigratedDatabase(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "database.sqlite")
	migrations := filepath.FromSlash("../../migrations")
	db, err := OpenDatabase(path, migrations)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app, err := New(Config{SessionTTL: 3600, Assets: root}, db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { app.Stop(); app.Drain() }()
	media := filepath.Join(root, "media")
	if err := os.Mkdir(media, 0755); err != nil {
		t.Fatal(err)
	}
	var cookie *http.Cookie
	request := func(method, path, data, csrf string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(data))
		if csrf != "" {
			r.Header.Set("X-CSRF-Token", csrf)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		return w
	}
	request("GET", "/api/library", "", "", 401)
	setupSecret := testSetupSecret(t, db)
	setup := request("POST", "/api/auth/setup",
		fmt.Sprintf(`{"username":"admin","password":"existing-password","setupSecret":%q}`, setupSecret), "", 200)
	cookie = setup.Result().Cookies()[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("missing session cookie attributes")
	}
	var state struct {
		CSRF string `json:"csrfToken"`
	}
	if err := json.Unmarshal(setup.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(object{"mediaPath": media, "revision": 1})
	request("PUT", "/api/settings/media-path", string(data), "", 403)
	request("PUT", "/api/settings/media-path", string(data), state.CSRF, 200)
	request("PUT", "/api/settings/media-path", string(data), state.CSRF, 409)
	request("GET", "/api/health/ready", "", "", 200)
	request("POST", "/api/library/scan", "", state.CSRF, 202)
	deadline := time.Now().Add(2 * time.Second)
	for {
		value := request("GET", "/api/library", "", "", 200)
		if strings.Contains(value.Body.String(), `"status":"completed"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("scan did not finish: %s", value.Body.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	request("POST", "/api/auth/logout", "", state.CSRF, 200)
	request("GET", "/api/library", "", "", 401)
	request("POST", "/api/auth/login", `{"username":"admin","password":"existing-password"}`, "", 200)
}

func TestLibraryLifecycleThroughHTTP(t *testing.T) {
	root := t.TempDir()
	db, err := OpenDatabase(filepath.Join(root, "library.sqlite"), "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	media := filepath.Join(root, "media")
	if err := os.Mkdir(media, 0755); err != nil {
		t.Fatal(err)
	}
	write := func(name, contents string) {
		t.Helper()
		path := filepath.Join(media, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("Arrival (2016)/Arrival (2016).mkv", "video")
	write("Occupied (2010)/Occupied (2010).mkv", "other")
	app, err := New(Config{SessionTTL: 3600, Assets: root}, db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { app.Stop(); app.Drain() }()
	var cookie *http.Cookie
	var csrf string
	request := func(method, path string, data any, want int) object {
		t.Helper()
		body, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, path, strings.NewReader(string(body)))
		if cookie != nil {
			r.AddCookie(cookie)
		}
		r.Header.Set("X-CSRF-Token", csrf)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: %d != %d: %s", method, path, w.Code, want, w.Body.String())
		}
		if path == "/api/auth/setup" {
			cookie = w.Result().Cookies()[0]
		}
		var result object
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	setupSecret := testSetupSecret(t, db)
	auth := request("POST", "/api/auth/setup", object{
		"username": "admin", "password": "testing-password", "setupSecret": setupSecret,
	}, 200)
	csrf = auth["csrfToken"].(string)
	request("PUT", "/api/settings/media-path", object{"mediaPath": media, "revision": 1}, 200)
	scan := func(added, changed, removed float64) object {
		t.Helper()
		request("POST", "/api/library/scan", nil, 202)
		app.library.Drain()
		view := request("GET", "/api/library", nil, 200)
		status := view["scan"].(map[string]any)
		if status["status"] != "completed" || status["addedFiles"] != added || status["changedFiles"] != changed || status["removedFiles"] != removed {
			t.Fatalf("unexpected scan %v", status)
		}
		return view
	}
	first := scan(2, 0, 0)
	var filmID float64
	for _, raw := range first["files"].([]any) {
		file := raw.(map[string]any)
		if file["relativePath"] == "Arrival (2016)/Arrival (2016).mkv" {
			filmID = file["id"].(float64)
		}
	}
	if filmID == 0 {
		t.Fatal("movie was not indexed")
	}
	write("Arrival (2016)/Arrival (2016).mkv", "updated video")
	write("extra.mp4", "new")
	scan(1, 1, 0)
	if err := os.Remove(filepath.Join(media, "extra.mp4")); err != nil {
		t.Fatal(err)
	}
	scan(0, 0, 1)

	endpoint := fmt.Sprintf("/api/library/files/%.0f", filmID)
	trash := fmt.Sprintf("/api/library/trash/%.0f", filmID)
	occupied := object{"originalTitle": "Occupied", "releaseYear": 2010}
	preview := request("POST", endpoint+"/rename/preview", occupied, 200)
	if preview["conflict"] != true {
		t.Fatal("existing destination was not reported")
	}
	request("PUT", endpoint+"/rename", occupied, 409)
	newName := object{"originalTitle": "Renamed", "releaseYear": 2016}
	result := request("PUT", endpoint+"/rename", newName, 200)
	if result["id"] != filmID || result["relativePath"] != "Renamed (2016)/Renamed (2016).mkv" {
		t.Fatalf("renamed movie: %v", result)
	}
	file := filepath.Join(media, "Renamed (2016)/Renamed (2016).mkv")
	request("DELETE", endpoint, nil, 200)
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("trashed file: %v", err)
	}
	result = request("POST", trash+"/restore", nil, 200)
	if result["id"] != filmID {
		t.Fatalf("restored ID: %v", result)
	}
	if contents, err := os.ReadFile(file); err != nil || string(contents) != "updated video" {
		t.Fatalf("restored contents: %q, %v", contents, err)
	}
	request("DELETE", endpoint, nil, 200)
	request("DELETE", trash, nil, 200)
	view := scan(0, 0, 0)
	if len(view["files"].([]any)) != 1 {
		t.Fatalf("deleted movie still indexed: %v", view)
	}
	write("Uncommitted (2018)/Uncommitted (2018).mkv", "new")
	if _, err := db.Exec(`CREATE TRIGGER reject_scan BEFORE UPDATE ON library_scans
		WHEN NEW.status = 'completed' BEGIN SELECT RAISE(ABORT, 'fixture failure'); END`); err != nil {
		t.Fatal(err)
	}
	request("POST", "/api/library/scan", nil, 202)
	app.library.Drain()
	failed := request("GET", "/api/library", nil, 200)
	if failed["scan"].(map[string]any)["status"] != "failed" || len(failed["files"].([]any)) != 1 {
		t.Fatalf("scan transaction did not roll back: %v", failed)
	}
	if _, err := db.Exec("DROP TRIGGER reject_scan"); err != nil {
		t.Fatal(err)
	}
	scan(1, 0, 0)
	if err := os.Rename(media, media+"-offline"); err != nil {
		t.Fatal(err)
	}
	request("POST", "/api/library/scan", nil, 202)
	app.library.Drain()
	offline := request("GET", "/api/library", nil, 200)
	if offline["scan"].(map[string]any)["status"] != "failed" || len(offline["files"].([]any)) != 2 {
		t.Fatalf("unavailable media should preserve indexed files: %v", offline)
	}

}

func TestAuthRateLimitAndPasswordReset(t *testing.T) {
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "auth.sqlite"), "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app, err := New(Config{SessionTTL: 3600}, db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { app.Stop(); app.Drain() }()
	request := func(method, path, body string, cookie *http.Cookie, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: %d want %d: %s", method, path, w.Code, status, w.Body.String())
		}
		return w
	}
	setupSecret := testSetupSecret(t, db)
	setup := request("POST", "/api/auth/setup",
		fmt.Sprintf(`{"username":"admin","password":"old-password","setupSecret":%q}`, setupSecret), nil, 200)
	cookie := setup.Result().Cookies()[0]
	request("POST", "/api/auth/setup",
		fmt.Sprintf(`{"username":"other","password":"other-password","setupSecret":%q}`, setupSecret), nil, 409)
	for i := 0; i < 5; i++ {
		request("POST", "/api/auth/login", `{"username":"unknown","password":"invalid"}`, nil, 401)
	}
	request("POST", "/api/auth/login", `{"username":"unknown","password":"invalid"}`, nil, 429)
	request("GET", "/api/library", "", cookie, 200)
	if err := ResetPassword(db, "admin", "new-password"); err != nil {
		t.Fatal(err)
	}
	request("GET", "/api/library", "", cookie, 401)
	request("POST", "/api/auth/login", `{"username":"admin","password":"old-password"}`, nil, 401)
	request("POST", "/api/auth/login", `{"username":"admin","password":"new-password"}`, nil, 200)
}
