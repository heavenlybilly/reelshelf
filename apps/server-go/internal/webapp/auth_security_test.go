package webapp

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/scrypt"
)

type securityTestApp struct {
	app  *Server
	db   *sql.DB
	root string
}

func newSecurityTestApp(t *testing.T, configure func(*Config, *sql.DB)) *securityTestApp {
	t.Helper()
	root := t.TempDir()
	db, err := OpenDatabase(filepath.Join(root, "security.sqlite"), "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	config := Config{SessionTTL: 3600, Assets: root}
	if configure != nil {
		configure(&config, db)
	}
	if config.Assets == "" {
		config.Assets = root
	}
	app, err := New(config, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		app.Stop()
		app.Drain()
		db.Close()
	})
	return &securityTestApp{app: app, db: db, root: root}
}

type testRequestOptions struct {
	body   string
	code   string
	cookie *http.Cookie
	csrf   string
	host   string
	origin string
}

func performTestRequest(app *Server, method, path string, options testRequestOptions) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(options.body))
	if options.host != "" {
		request.Host = options.host
	}
	if options.cookie != nil {
		request.AddCookie(options.cookie)
	}
	if options.csrf != "" {
		request.Header.Set("X-CSRF-Token", options.csrf)
	}
	if options.origin != "" {
		request.Header.Set("Origin", options.origin)
	}
	recorder := httptest.NewRecorder()
	app.ServeHTTP(recorder, request)
	return recorder
}

func responseErrorCode(recorder *httptest.ResponseRecorder) string {
	var payload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(recorder.Body.Bytes(), &payload)
	return payload.Error.Code
}

func responseCSRF(t *testing.T, recorder *httptest.ResponseRecorder) string {
	t.Helper()
	var payload struct {
		CSRF string `json:"csrfToken"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	return payload.CSRF
}

func setupTestAdministrator(t *testing.T, fixture *securityTestApp, password string) (*http.Cookie, string) {
	t.Helper()
	secret := testSetupSecret(t, fixture.db)
	response := performTestRequest(fixture.app, http.MethodPost, "/api/auth/setup", testRequestOptions{
		body: fmt.Sprintf(`{"username":"admin","password":%q,"setupSecret":%q}`, password, secret),
	})
	if response.Code != http.StatusOK {
		t.Fatalf("setup: %d %s", response.Code, response.Body.String())
	}
	return response.Result().Cookies()[0], responseCSRF(t, response)
}

func legacyPasswordHash(t *testing.T, password string) string {
	t.Helper()
	salt := []byte("0123456789abcdef")
	key, err := scrypt.Key([]byte(password), salt, legacyScryptN, 8, 1, 64)
	if err != nil {
		t.Fatal(err)
	}
	return "scrypt$" + base64.RawURLEncoding.EncodeToString(salt) + "$" + base64.RawURLEncoding.EncodeToString(key)
}

func insertLegacyAdministrator(t *testing.T, db *sql.DB, username, password string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO administrators
		(id, username, password_hash, created_at, updated_at) VALUES (1, ?, ?, 1, 1)`,
		username, legacyPasswordHash(t, password)); err != nil {
		t.Fatal(err)
	}
}

func TestSetupRequiresOneTimeSecretAndPasswordPolicy(t *testing.T) {
	fixture := newSecurityTestApp(t, nil)
	secret := testSetupSecret(t, fixture.db)
	wrong := performTestRequest(fixture.app, http.MethodPost, "/api/auth/setup", testRequestOptions{
		body: fmt.Sprintf(`{"username":"admin","password":"valid-password-123","setupSecret":%q}`, "wrong-secret"),
	})
	if wrong.Code != http.StatusForbidden || responseErrorCode(wrong) != "AUTH_SETUP_SECRET_INVALID" {
		t.Fatalf("wrong setup secret: %d %s", wrong.Code, wrong.Body.String())
	}
	var admins int
	if err := fixture.db.QueryRow("SELECT count(*) FROM administrators").Scan(&admins); err != nil || admins != 0 {
		t.Fatalf("administrator created with wrong secret: %d, %v", admins, err)
	}
	short := performTestRequest(fixture.app, http.MethodPost, "/api/auth/setup", testRequestOptions{
		body: fmt.Sprintf(`{"username":"admin","password":"short","setupSecret":%q}`, secret),
	})
	if short.Code != http.StatusBadRequest || responseErrorCode(short) != "AUTH_PASSWORD_TOO_SHORT" {
		t.Fatalf("short password: %d %s", short.Code, short.Body.String())
	}
	long := performTestRequest(fixture.app, http.MethodPost, "/api/auth/setup", testRequestOptions{
		body: fmt.Sprintf(`{"username":"admin","password":%q,"setupSecret":%q}`, strings.Repeat("a", passwordMaxBytes+1), secret),
	})
	if long.Code != http.StatusBadRequest || responseErrorCode(long) != "AUTH_PASSWORD_TOO_LONG" {
		t.Fatalf("long password: %d %s", long.Code, long.Body.String())
	}
	ok := performTestRequest(fixture.app, http.MethodPost, "/api/auth/setup", testRequestOptions{
		body: fmt.Sprintf(`{"username":"admin","password":"парольная фраза 2026","setupSecret":%q}`, secret),
	})
	if ok.Code != http.StatusOK {
		t.Fatalf("valid setup: %d %s", ok.Code, ok.Body.String())
	}
	cookie := ok.Result().Cookies()[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("session cookie attributes missing")
	}
	reuse := performTestRequest(fixture.app, http.MethodPost, "/api/auth/setup", testRequestOptions{
		body: fmt.Sprintf(`{"username":"other","password":"another-password-123","setupSecret":%q}`, secret),
	})
	if reuse.Code != http.StatusConflict || responseErrorCode(reuse) != "AUTH_ALREADY_CONFIGURED" {
		t.Fatalf("reused setup secret: %d %s", reuse.Code, reuse.Body.String())
	}
	if _, err := GenerateSetupSecret(fixture.db); err == nil {
		t.Fatal("setup secret generated after administrator already exists")
	}
	status := performTestRequest(fixture.app, http.MethodGet, "/api/auth/status", testRequestOptions{cookie: cookie})
	if status.Code != http.StatusOK || strings.Contains(status.Body.String(), secret) {
		t.Fatalf("status leaked setup secret or failed: %d %s", status.Code, status.Body.String())
	}
}

func TestSetupSecretFromConfig(t *testing.T) {
	const secret = "configured-setup-secret"
	fixture := newSecurityTestApp(t, func(config *Config, _ *sql.DB) {
		config.SetupSecret = secret
	})
	if response := performTestRequest(fixture.app, http.MethodPost, "/api/auth/setup", testRequestOptions{
		body: `{"username":"admin","password":"valid-password-123","setupSecret":"wrong"}`,
	}); response.Code != http.StatusForbidden {
		t.Fatalf("wrong configured secret: %d %s", response.Code, response.Body.String())
	}
	if response := performTestRequest(fixture.app, http.MethodPost, "/api/auth/setup", testRequestOptions{
		body: fmt.Sprintf(`{"username":"admin","password":"valid-password-123","setupSecret":%q}`, secret),
	}); response.Code != http.StatusOK {
		t.Fatalf("configured setup secret rejected: %d %s", response.Code, response.Body.String())
	}
}

func TestReviewRotatedSetupSecretStaysInvalidAfterRestart(t *testing.T) {
	const original = "configured-setup-secret"
	fixture := newSecurityTestApp(t, func(config *Config, _ *sql.DB) {
		config.SetupSecret = original
	})
	rotated := testSetupSecret(t, fixture.db)
	fixture.app.Stop()
	fixture.app.Drain()
	restarted, err := New(fixture.app.config, fixture.db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		restarted.Stop()
		restarted.Drain()
	})
	setup := func(secret string) *httptest.ResponseRecorder {
		return performTestRequest(restarted, http.MethodPost, "/api/auth/setup", testRequestOptions{
			body: fmt.Sprintf(`{"username":"admin","password":"valid-password-123","setupSecret":%q}`, secret),
		})
	}
	if response := setup(original); response.Code != http.StatusForbidden {
		t.Fatalf("old secret restored after restart: %d %s", response.Code, response.Body.String())
	}
	if response := setup(rotated); response.Code != http.StatusOK {
		t.Fatalf("rotated secret rejected: %d %s", response.Code, response.Body.String())
	}
}

func TestConcurrentSetupSecretRotationAndRegistration(t *testing.T) {
	fixture := newSecurityTestApp(t, nil)
	original := testSetupSecret(t, fixture.db)
	start := make(chan struct{})
	var setupResponse *httptest.ResponseRecorder
	var rotated string
	var rotationErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		setupResponse = performTestRequest(fixture.app, http.MethodPost, "/api/auth/setup", testRequestOptions{
			body: fmt.Sprintf(`{"username":"admin","password":"valid-password-123","setupSecret":%q}`, original),
		})
	}()
	go func() {
		defer wg.Done()
		<-start
		rotated, rotationErr = GenerateSetupSecret(fixture.db)
	}()
	close(start)
	wg.Wait()
	if setupResponse.Code == http.StatusOK {
		var httpErr *HTTPError
		if !errors.As(rotationErr, &httpErr) || httpErr.Code != "AUTH_ALREADY_CONFIGURED" {
			t.Fatalf("rotation after completed registration: %v", rotationErr)
		}
	} else {
		if setupResponse.Code != http.StatusForbidden || rotationErr != nil {
			t.Fatalf("registration: %d %s, rotation: %v", setupResponse.Code, setupResponse.Body.String(), rotationErr)
		}
		response := performTestRequest(fixture.app, http.MethodPost, "/api/auth/setup", testRequestOptions{
			body: fmt.Sprintf(`{"username":"admin","password":"valid-password-123","setupSecret":%q}`, rotated),
		})
		if response.Code != http.StatusOK {
			t.Fatalf("rotated secret rejected: %d %s", response.Code, response.Body.String())
		}
	}
	var secrets int
	if err := fixture.db.QueryRow("SELECT count(*) FROM setup_secret").Scan(&secrets); err != nil || secrets != 0 {
		t.Fatalf("secret rows after registration: %d, %v", secrets, err)
	}
}

func TestConcurrentSetupCreatesSingleAdministrator(t *testing.T) {
	fixture := newSecurityTestApp(t, nil)
	secret := testSetupSecret(t, fixture.db)
	const workers = 4
	start := make(chan struct{})
	results := make(chan int, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			body := fmt.Sprintf(`{"username":"admin%d","password":"valid-password-%d","setupSecret":%q}`,
				index, index, secret)
			response := performTestRequest(fixture.app, http.MethodPost, "/api/auth/setup", testRequestOptions{body: body})
			results <- response.Code
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)
	successes := 0
	for code := range results {
		if code == http.StatusOK {
			successes++
		} else if code != http.StatusConflict {
			t.Fatalf("unexpected concurrent setup status: %d", code)
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent setup successes = %d, want 1", successes)
	}
	var admins, secrets int
	if err := fixture.db.QueryRow("SELECT count(*) FROM administrators").Scan(&admins); err != nil || admins != 1 {
		t.Fatalf("administrators after concurrent setup: %d, %v", admins, err)
	}
	if err := fixture.db.QueryRow("SELECT count(*) FROM setup_secret").Scan(&secrets); err != nil || secrets != 0 {
		t.Fatalf("setup secret rows after setup: %d, %v", secrets, err)
	}
}

func TestLegacyAdministratorLoginUpgradesHashAndResetPasswordPolicy(t *testing.T) {
	fixture := newSecurityTestApp(t, nil)
	insertLegacyAdministrator(t, fixture.db, "admin", "old")
	login := func(password string) *httptest.ResponseRecorder {
		return performTestRequest(fixture.app, http.MethodPost, "/api/auth/login", testRequestOptions{
			body: fmt.Sprintf(`{"username":"admin","password":%q}`, password),
		})
	}
	first := login("old")
	if first.Code != http.StatusOK {
		t.Fatalf("legacy administrator login failed: %d %s", first.Code, first.Body.String())
	}
	var stored string
	if err := fixture.db.QueryRow("SELECT password_hash FROM administrators WHERE username = 'admin'").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, "scrypt2$") {
		t.Fatalf("legacy password hash was not upgraded: %q", stored)
	}
	if !verifyPassword("old", stored) {
		t.Fatal("upgraded hash does not verify the original password")
	}
	if second := login("old"); second.Code != http.StatusOK {
		t.Fatalf("login after hash upgrade failed: %d %s", second.Code, second.Body.String())
	}
	if err := ResetPassword(fixture.db, "admin", "short"); err == nil {
		t.Fatal("reset password accepted short password")
	} else {
		var public *HTTPError
		if !errors.As(err, &public) || public.Code != "AUTH_PASSWORD_TOO_SHORT" {
			t.Fatalf("unexpected short reset error: %v", err)
		}
	}
	if _, err := fixture.db.Exec(`INSERT INTO login_attempts (key, failures, window_started_at, blocked_until)
		VALUES (?, 10, 1, ?) ON CONFLICT(key) DO UPDATE SET blocked_until = excluded.blocked_until`,
		tokenHash("ip\x00192.0.2.1"), time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	newPassword := "длинная парольная фраза для сброса"
	if err := ResetPassword(fixture.db, "admin", newPassword); err != nil {
		t.Fatalf("reset password failed: %v", err)
	}
	if response := login("old"); response.Code != http.StatusUnauthorized {
		t.Fatalf("old password still accepted after reset: %d", response.Code)
	}
	if response := login(newPassword); response.Code != http.StatusOK {
		t.Fatalf("new unicode password rejected: %d %s", response.Code, response.Body.String())
	}
}

func TestAuthSecurityMigrationPreservesExistingAdministratorAndSession(t *testing.T) {
	oldMigrations := filepath.Join(t.TempDir(), "migrations-old")
	copyMigrationsThrough(t, "../../migrations", oldMigrations, 17)
	root := t.TempDir()
	path := filepath.Join(root, "existing.sqlite")
	db, err := OpenDatabase(path, oldMigrations)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO administrators
		(id, username, password_hash, created_at, updated_at) VALUES (1, 'admin', ?, 1, 1)`,
		legacyPasswordHash(t, "old-password")); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	sessionToken := "existing-session-token"
	if _, err := db.Exec(`INSERT INTO auth_sessions
		(id, administrator_id, token_hash, csrf_hash, created_at, expires_at, last_seen_at)
		VALUES ('existing-session', 1, ?, ?, ?, ?, ?)`,
		tokenHash(sessionToken), tokenHash("old-csrf-token"), now, now+3600_000, now); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = OpenDatabase(path, "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	app, err := New(Config{SessionTTL: 3600, Assets: root}, db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		app.Stop()
		app.Drain()
		db.Close()
	}()
	legacyCookie := &http.Cookie{Name: sessionCookie, Value: sessionToken}
	status := performTestRequest(app, http.MethodGet, "/api/auth/status", testRequestOptions{cookie: legacyCookie})
	if status.Code != http.StatusOK || responseCSRF(t, status) == "" {
		t.Fatalf("existing session after migration: %d %s", status.Code, status.Body.String())
	}
	firstCSRF := responseCSRF(t, status)
	second := performTestRequest(app, http.MethodGet, "/api/auth/status", testRequestOptions{cookie: legacyCookie})
	if second.Code != http.StatusOK || responseCSRF(t, second) != firstCSRF {
		t.Fatalf("legacy session CSRF token is not stable: %s", second.Body.String())
	}
	login := performTestRequest(app, http.MethodPost, "/api/auth/login", testRequestOptions{
		body: `{"username":"admin","password":"old-password"}`,
	})
	if login.Code != http.StatusOK {
		t.Fatalf("existing administrator login after migration failed: %d %s", login.Code, login.Body.String())
	}
}

func TestPasswordHashUsesCurrentScryptAndVerifiesLegacy(t *testing.T) {
	current, err := hashPassword("valid-password-123")
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(current, "$")
	if len(parts) != 6 || parts[0] != "scrypt2" || parts[1] != fmt.Sprint(currentScryptN) {
		t.Fatalf("unexpected hash format: %q", current)
	}
	matches, needsRehash := verifyPasswordDetails("valid-password-123", current)
	if !matches || needsRehash {
		t.Fatalf("current hash verification: matches=%v needsRehash=%v", matches, needsRehash)
	}
	legacy := legacyPasswordHash(t, "old-password")
	matches, needsRehash = verifyPasswordDetails("old-password", legacy)
	if !matches || !needsRehash {
		t.Fatalf("legacy hash verification: matches=%v needsRehash=%v", matches, needsRehash)
	}
	if verifyPassword("wrong-password", current) {
		t.Fatal("wrong password verified")
	}
}

func TestCSRFStableAcrossTabsReloadLogoutAndReset(t *testing.T) {
	fixture := newSecurityTestApp(t, nil)
	cookie1, csrf1 := setupTestAdministrator(t, fixture, "valid-password-123")
	for i := 0; i < 3; i++ {
		status := performTestRequest(fixture.app, http.MethodGet, "/api/auth/status", testRequestOptions{cookie: cookie1})
		if status.Code != http.StatusOK || responseCSRF(t, status) != csrf1 {
			t.Fatalf("auth status rotated CSRF token on tab %d: %s", i, status.Body.String())
		}
	}
	login := performTestRequest(fixture.app, http.MethodPost, "/api/auth/login", testRequestOptions{
		body: `{"username":"admin","password":"valid-password-123"}`,
	})
	if login.Code != http.StatusOK {
		t.Fatalf("second login failed: %d %s", login.Code, login.Body.String())
	}
	cookie2, csrf2 := login.Result().Cookies()[0], responseCSRF(t, login)
	if csrf2 == csrf1 {
		t.Fatal("independent sessions share a CSRF token")
	}
	logout := performTestRequest(fixture.app, http.MethodPost, "/api/auth/logout", testRequestOptions{
		cookie: cookie1,
		csrf:   csrf1,
	})
	if logout.Code != http.StatusOK {
		t.Fatalf("logout with token from earlier tab failed: %d %s", logout.Code, logout.Body.String())
	}
	if response := performTestRequest(fixture.app, http.MethodGet, "/api/library", testRequestOptions{cookie: cookie1}); response.Code != http.StatusUnauthorized {
		t.Fatalf("logged out session still works: %d", response.Code)
	}
	if response := performTestRequest(fixture.app, http.MethodGet, "/api/library", testRequestOptions{cookie: cookie2}); response.Code != http.StatusOK {
		t.Fatalf("independent session was revoked by logout: %d %s", response.Code, response.Body.String())
	}
	if _, err := fixture.db.Exec("UPDATE auth_sessions SET expires_at = 0 WHERE token_hash = ?", tokenHash(cookie2.Value)); err != nil {
		t.Fatal(err)
	}
	if response := performTestRequest(fixture.app, http.MethodGet, "/api/library", testRequestOptions{cookie: cookie2}); response.Code != http.StatusUnauthorized {
		t.Fatalf("expired session accepted: %d", response.Code)
	}
	status := performTestRequest(fixture.app, http.MethodGet, "/api/auth/status", testRequestOptions{cookie: cookie2})
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"authenticated":false`) ||
		!strings.Contains(status.Body.String(), `"setupRequired":false`) {
		t.Fatalf("expired session status: %d %s", status.Code, status.Body.String())
	}
	var expiredCount int
	if err := fixture.db.QueryRow("SELECT count(*) FROM auth_sessions WHERE token_hash = ?", tokenHash(cookie2.Value)).Scan(&expiredCount); err != nil || expiredCount != 0 {
		t.Fatalf("expired session row not removed: %d, %v", expiredCount, err)
	}
	fresh := performTestRequest(fixture.app, http.MethodPost, "/api/auth/login", testRequestOptions{
		body: `{"username":"admin","password":"valid-password-123"}`,
	})
	if fresh.Code != http.StatusOK {
		t.Fatalf("fresh login failed: %d %s", fresh.Code, fresh.Body.String())
	}
	freshCookie := fresh.Result().Cookies()[0]
	if err := ResetPassword(fixture.db, "admin", "new-password-123"); err != nil {
		t.Fatal(err)
	}
	if response := performTestRequest(fixture.app, http.MethodGet, "/api/library", testRequestOptions{cookie: freshCookie}); response.Code != http.StatusUnauthorized {
		t.Fatalf("session survived password reset: %d", response.Code)
	}
}

func TestLoginDoesNotRevealAdministratorExistence(t *testing.T) {
	fixture := newSecurityTestApp(t, nil)
	insertLegacyAdministrator(t, fixture.db, "admin", "old-password-123")
	attempt := func(username string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/auth/login",
			strings.NewReader(fmt.Sprintf(`{"username":%q,"password":"wrong-password-123"}`, username)))
		request.RemoteAddr = "203.0.113.90:1234"
		recorder := httptest.NewRecorder()
		fixture.app.ServeHTTP(recorder, request)
		return recorder
	}
	known := attempt("admin")
	unknown := attempt("missing-user")
	if known.Code != http.StatusUnauthorized || unknown.Code != http.StatusUnauthorized {
		t.Fatalf("existence leak statuses: %d %d", known.Code, unknown.Code)
	}
	var knownError, unknownError struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(known.Body.Bytes(), &knownError)
	_ = json.Unmarshal(unknown.Body.Bytes(), &unknownError)
	if knownError.Error.Code != unknownError.Error.Code ||
		knownError.Error.Message != unknownError.Error.Message {
		t.Fatalf("existence leak response: %q vs %q", known.Body.String(), unknown.Body.String())
	}
}

func TestAuthEndpointsRejectCrossOriginRequests(t *testing.T) {
	fixture := newSecurityTestApp(t, nil)
	secret := testSetupSecret(t, fixture.db)
	crossSetup := performTestRequest(fixture.app, http.MethodPost, "/api/auth/setup", testRequestOptions{
		body:   fmt.Sprintf(`{"username":"admin","password":"valid-password-123","setupSecret":%q}`, secret),
		origin: "https://evil.example",
	})
	if crossSetup.Code != http.StatusForbidden || responseErrorCode(crossSetup) != "CSRF_ORIGIN_INVALID" {
		t.Fatalf("cross-origin setup: %d %s", crossSetup.Code, crossSetup.Body.String())
	}
	setup := performTestRequest(fixture.app, http.MethodPost, "/api/auth/setup", testRequestOptions{
		body: fmt.Sprintf(`{"username":"admin","password":"valid-password-123","setupSecret":%q}`, secret),
	})
	if setup.Code != http.StatusOK {
		t.Fatalf("same-origin setup failed: %d %s", setup.Code, setup.Body.String())
	}
	cookie, csrf := setup.Result().Cookies()[0], responseCSRF(t, setup)
	crossLogin := performTestRequest(fixture.app, http.MethodPost, "/api/auth/login", testRequestOptions{
		body:   `{"username":"admin","password":"valid-password-123"}`,
		origin: "https://evil.example",
	})
	if crossLogin.Code != http.StatusForbidden || len(crossLogin.Result().Cookies()) != 0 {
		t.Fatalf("cross-origin login: %d %s", crossLogin.Code, crossLogin.Body.String())
	}
	crossLogout := performTestRequest(fixture.app, http.MethodPost, "/api/auth/logout", testRequestOptions{
		cookie: cookie, csrf: csrf, origin: "https://evil.example",
	})
	if crossLogout.Code != http.StatusForbidden || responseErrorCode(crossLogout) != "CSRF_ORIGIN_INVALID" {
		t.Fatalf("cross-origin logout: %d %s", crossLogout.Code, crossLogout.Body.String())
	}
	if response := performTestRequest(fixture.app, http.MethodGet, "/api/library", testRequestOptions{cookie: cookie}); response.Code != http.StatusOK {
		t.Fatalf("cross-origin logout destroyed session: %d", response.Code)
	}
	sameOriginLogin := performTestRequest(fixture.app, http.MethodPost, "/api/auth/login", testRequestOptions{
		body:   `{"username":"admin","password":"valid-password-123"}`,
		host:   "example.com",
		origin: "http://example.com",
	})
	if sameOriginLogin.Code != http.StatusOK {
		t.Fatalf("same-origin login failed: %d %s", sameOriginLogin.Code, sameOriginLogin.Body.String())
	}
}

func TestReviewCrossSiteFetchMetadataRejectedWithoutOrigin(t *testing.T) {
	fixture := newSecurityTestApp(t, nil)
	cookie, csrf := setupTestAdministrator(t, fixture, "valid-password-123")
	for _, path := range []string{"/api/auth/login", "/api/auth/logout", "/api/library/scan"} {
		request := httptest.NewRequest(http.MethodPost, path,
			strings.NewReader(`{"username":"admin","password":"valid-password-123"}`))
		request.Header.Set("Sec-Fetch-Site", "cross-site")
		request.Header.Set("X-CSRF-Token", csrf)
		request.AddCookie(cookie)
		response := httptest.NewRecorder()
		fixture.app.ServeHTTP(response, request)
		if response.Code != http.StatusForbidden || responseErrorCode(response) != "CSRF_ORIGIN_INVALID" {
			t.Fatalf("cross-site %s: %d %s", path, response.Code, response.Body.String())
		}
	}
	for _, site := range []string{"same-origin", ""} {
		request := httptest.NewRequest(http.MethodPost, "/api/auth/login",
			strings.NewReader(`{"username":"admin","password":"valid-password-123"}`))
		if site != "" {
			request.Header.Set("Sec-Fetch-Site", site)
		}
		response := httptest.NewRecorder()
		fixture.app.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("login with metadata %q: %d %s", site, response.Code, response.Body.String())
		}
	}
}

func TestReviewQueuedRequestRechecksLimitAfterAdmission(t *testing.T) {
	fixture := newSecurityTestApp(t, nil)
	limiter := fixture.app.authLimiter
	for i := 0; i < authMaxActive; i++ {
		limiter.slots <- struct{}{}
	}
	defer func() {
		for len(limiter.slots) > 0 {
			<-limiter.slots
		}
	}()
	waitForQueue := func() {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			limiter.mu.Lock()
			waiting := limiter.waiting
			limiter.mu.Unlock()
			if waiting == 1 {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("request did not enter auth queue")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelled := make(chan error, 1)
	go func() {
		release, _, err := limiter.acquire(ctx)
		if release != nil {
			release()
		}
		cancelled <- err
	}()
	waitForQueue()
	cancel()
	if err := <-cancelled; !errors.Is(err, context.Canceled) {
		t.Fatalf("queued cancellation: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/auth/login",
		strings.NewReader(`{"username":"ghost","password":"wrong-password-123"}`))
	request.RemoteAddr = "192.0.2.1:1234"
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		fixture.app.ServeHTTP(response, request)
		close(done)
	}()
	waitForQueue()
	for i := 0; i < comboMaxFailures; i++ {
		if err := fixture.app.recordLoginFailures(fixture.app.loginPolicies(request, "ghost")); err != nil {
			t.Fatal(err)
		}
	}
	<-limiter.slots
	<-done
	if response.Code != http.StatusTooManyRequests || responseErrorCode(response) != "AUTH_RATE_LIMITED" {
		t.Fatalf("queued request not blocked: %d %s", response.Code, response.Body.String())
	}
}

func TestRateLimitByIPDistributedAndRecovery(t *testing.T) {
	fixture := newSecurityTestApp(t, nil)
	insertLegacyAdministrator(t, fixture.db, "admin", "old-password-123")
	fail := func(remoteAddr, username string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/auth/login",
			strings.NewReader(fmt.Sprintf(`{"username":%q,"password":"wrong-password-123"}`, username)))
		request.RemoteAddr = remoteAddr
		recorder := httptest.NewRecorder()
		fixture.app.ServeHTTP(recorder, request)
		return recorder
	}
	for i := 0; i < ipMaxFailures; i++ {
		response := fail("203.0.113.10:1234", fmt.Sprintf("ghost%d", i))
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d status: %d %s", i, response.Code, response.Body.String())
		}
	}
	blocked := fail("203.0.113.10:1234", "ghost-last")
	if blocked.Code != http.StatusTooManyRequests || blocked.Header().Get("Retry-After") == "" {
		t.Fatalf("IP rate limit not applied: %d %s headers=%v", blocked.Code, blocked.Body.String(), blocked.Header())
	}
	otherIP := httptest.NewRequest(http.MethodPost, "/api/auth/login",
		strings.NewReader(`{"username":"admin","password":"old-password-123"}`))
	otherIP.RemoteAddr = "203.0.113.20:1234"
	otherResponse := httptest.NewRecorder()
	fixture.app.ServeHTTP(otherResponse, otherIP)
	if otherResponse.Code != http.StatusOK {
		t.Fatalf("other IP was blocked by first IP: %d %s", otherResponse.Code, otherResponse.Body.String())
	}
	if _, err := fixture.db.Exec(`UPDATE login_attempts SET blocked_until = 0, window_started_at = 0
		WHERE key = ?`, tokenHash("ip\x00203.0.113.10")); err != nil {
		t.Fatal(err)
	}
	recovered := httptest.NewRequest(http.MethodPost, "/api/auth/login",
		strings.NewReader(`{"username":"admin","password":"old-password-123"}`))
	recovered.RemoteAddr = "203.0.113.10:1234"
	recoveredResponse := httptest.NewRecorder()
	fixture.app.ServeHTTP(recoveredResponse, recovered)
	if recoveredResponse.Code != http.StatusOK {
		t.Fatalf("login did not recover after block expiry: %d %s", recoveredResponse.Code, recoveredResponse.Body.String())
	}

	// Distributed failures must not lock out an administrator on another IP.
	for i := 0; i < 20; i++ {
		response := fail(fmt.Sprintf("198.51.100.%d:1234", i+1), fmt.Sprintf("remote%d", i))
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("distributed attempt %d: %d %s", i, response.Code, response.Body.String())
		}
	}
	owner := httptest.NewRequest(http.MethodPost, "/api/auth/login",
		strings.NewReader(`{"username":"admin","password":"old-password-123"}`))
	owner.RemoteAddr = "198.51.100.250:1234"
	ownerResponse := httptest.NewRecorder()
	fixture.app.ServeHTTP(ownerResponse, owner)
	if ownerResponse.Code != http.StatusOK {
		t.Fatalf("distributed failures locked out owner: %d %s", ownerResponse.Code, ownerResponse.Body.String())
	}
}

func TestConcurrentLoginRespectsFailureLimit(t *testing.T) {
	fixture := newSecurityTestApp(t, nil)
	const workers = comboMaxFailures + 1
	start := make(chan struct{})
	results := make(chan int, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			request := httptest.NewRequest(http.MethodPost, "/api/auth/login",
				strings.NewReader(`{"username":"ghost","password":"wrong-password-123"}`))
			request.RemoteAddr = "192.0.2.1:1234"
			response := httptest.NewRecorder()
			fixture.app.ServeHTTP(response, request)
			results <- response.Code
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	failures, blocked := 0, 0
	for code := range results {
		switch code {
		case http.StatusUnauthorized:
			failures++
		case http.StatusTooManyRequests:
			blocked++
		default:
			t.Fatalf("unexpected concurrent login status: %d", code)
		}
	}
	if failures != comboMaxFailures || blocked != 1 {
		t.Fatalf("failures = %d, blocked = %d", failures, blocked)
	}
}

func TestConcurrentLoginAttemptsAreBounded(t *testing.T) {
	fixture := newSecurityTestApp(t, nil)
	insertLegacyAdministrator(t, fixture.db, "admin", "old-password-123")
	const workers = authMaxActive + authMaxWaiting + 6
	start := make(chan struct{})
	results := make(chan int, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			request := httptest.NewRequest(http.MethodPost, "/api/auth/login",
				strings.NewReader(`{"username":"ghost","password":"wrong-password-123"}`))
			request.RemoteAddr = fmt.Sprintf("192.0.2.%d:1234", index+1)
			recorder := httptest.NewRecorder()
			fixture.app.ServeHTTP(recorder, request)
			results <- recorder.Code
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)
	overloaded := 0
	for code := range results {
		switch code {
		case http.StatusUnauthorized:
		case http.StatusTooManyRequests:
			overloaded++
		default:
			t.Fatalf("unexpected concurrent login status: %d", code)
		}
	}
	if overloaded == 0 {
		t.Fatal("concurrent login queue limit was not enforced")
	}
}

func TestReverseProxyClientIPAndEffectiveScheme(t *testing.T) {
	fixture := newSecurityTestApp(t, func(config *Config, _ *sql.DB) {
		config.TrustedProxies = "10.0.0.0/8,127.0.0.1,::1"
	})
	cases := []struct {
		name       string
		remote     string
		forwarded  string
		realIP     string
		proto      string
		wantIP     string
		wantScheme string
	}{
		{name: "direct ignores spoofed headers", remote: "203.0.113.5:1234", forwarded: "1.2.3.4", proto: "https", wantIP: "203.0.113.5", wantScheme: "http"},
		{name: "untrusted proxy ignored", remote: "192.0.2.10:5555", forwarded: "1.2.3.4", proto: "https", wantIP: "192.0.2.10", wantScheme: "http"},
		{name: "trusted proxy rightmost untrusted", remote: "10.0.0.2:1234", forwarded: "198.51.100.1, 203.0.113.9", proto: "https", wantIP: "203.0.113.9", wantScheme: "https"},
		{name: "trusted proxy chain", remote: "10.0.0.2:1234", forwarded: "203.0.113.7, 10.0.0.5", proto: "https", wantIP: "203.0.113.7", wantScheme: "https"},
		{name: "trusted IPv6 proxy", remote: "[::1]:1234", forwarded: "2001:db8::5", proto: "https", wantIP: "2001:db8::5", wantScheme: "https"},
		{name: "untrusted IPv6 proxy", remote: "[2001:db8::1]:1234", forwarded: "203.0.113.8", proto: "https", wantIP: "2001:db8::1", wantScheme: "http"},
		{name: "trusted proxy real ip fallback", remote: "127.0.0.1:1234", realIP: "198.51.100.44", wantIP: "198.51.100.44", wantScheme: "http"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/api/auth/status", nil)
			request.RemoteAddr = tc.remote
			if tc.forwarded != "" {
				request.Header.Set("X-Forwarded-For", tc.forwarded)
			}
			if tc.realIP != "" {
				request.Header.Set("X-Real-IP", tc.realIP)
			}
			if tc.proto != "" {
				request.Header.Set("X-Forwarded-Proto", tc.proto)
			}
			if got := fixture.app.clientIP(request); got != tc.wantIP {
				t.Errorf("clientIP = %q, want %q", got, tc.wantIP)
			}
			if got := fixture.app.effectiveScheme(request); got != tc.wantScheme {
				t.Errorf("effectiveScheme = %q, want %q", got, tc.wantScheme)
			}
		})
	}
}

func TestTrustedProxyForwardedIPUsedForLoginLimits(t *testing.T) {
	fixture := newSecurityTestApp(t, func(config *Config, _ *sql.DB) {
		config.TrustedProxies = "127.0.0.1"
	})
	insertLegacyAdministrator(t, fixture.db, "admin", "old-password-123")
	failFrom := func(forwarded string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/auth/login",
			strings.NewReader(`{"username":"admin","password":"wrong-password-123"}`))
		request.RemoteAddr = "127.0.0.1:1234"
		request.Header.Set("X-Forwarded-For", forwarded)
		recorder := httptest.NewRecorder()
		fixture.app.ServeHTTP(recorder, request)
		return recorder
	}
	for i := 0; i < comboMaxFailures; i++ {
		if response := failFrom("198.51.100.10"); response.Code != http.StatusUnauthorized {
			t.Fatalf("failed attempt %d: %d %s", i, response.Code, response.Body.String())
		}
	}
	if response := failFrom("198.51.100.10"); response.Code != http.StatusTooManyRequests {
		t.Fatalf("forwarded client IP was not rate limited: %d %s", response.Code, response.Body.String())
	}
	login := httptest.NewRequest(http.MethodPost, "/api/auth/login",
		strings.NewReader(`{"username":"admin","password":"old-password-123"}`))
	login.RemoteAddr = "127.0.0.1:1234"
	login.Header.Set("X-Forwarded-For", "198.51.100.11")
	recorder := httptest.NewRecorder()
	fixture.app.ServeHTTP(recorder, login)
	if recorder.Code != http.StatusOK {
		t.Fatalf("different forwarded client was blocked: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestSecurityHeadersPublicAPIStaticAndRequestLimits(t *testing.T) {
	assets := t.TempDir()
	if err := os.WriteFile(filepath.Join(assets, "index.html"), []byte("<!doctype html><title>app</title>"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(assets, "assets"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assets, "assets", "app.js"), []byte("console.log('app')"), 0644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("outside-secret"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(assets, "leak.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	fixture := newSecurityTestApp(t, func(config *Config, _ *sql.DB) {
		config.Assets = assets
		config.SecureCookies = true
		config.TrustedProxies = "127.0.0.1"
	})
	status := performTestRequest(fixture.app, http.MethodGet, "/api/auth/status", testRequestOptions{})
	if status.Code != http.StatusOK {
		t.Fatalf("public status: %d %s", status.Code, status.Body.String())
	}
	headers := status.Header()
	for _, expected := range []struct{ name, fragment string }{
		{"Content-Security-Policy", "default-src 'self'"},
		{"Content-Security-Policy", "script-src 'self'"},
		{"Content-Security-Policy", "frame-ancestors 'none'"},
		{"Content-Security-Policy", "img-src 'self' data: https://image.tmdb.org"},
		{"X-Content-Type-Options", "nosniff"},
		{"X-Frame-Options", "DENY"},
		{"Referrer-Policy", "no-referrer"},
		{"Permissions-Policy", "camera=()"},
		{"Cache-Control", "no-store"},
	} {
		if !strings.Contains(headers.Get(expected.name), expected.fragment) {
			t.Errorf("%s = %q, want %q", expected.name, headers.Get(expected.name), expected.fragment)
		}
	}
	if headers.Get("Strict-Transport-Security") != "" {
		t.Fatal("HSTS sent for direct HTTP")
	}
	trustedHTTPS := httptest.NewRequest(http.MethodGet, "/api/auth/status", nil)
	trustedHTTPS.RemoteAddr = "127.0.0.1:1234"
	trustedHTTPS.Header.Set("X-Forwarded-Proto", "https")
	trustedRecorder := httptest.NewRecorder()
	fixture.app.ServeHTTP(trustedRecorder, trustedHTTPS)
	if trustedRecorder.Header().Get("Strict-Transport-Security") == "" {
		t.Fatal("HSTS missing for trusted HTTPS proxy")
	}
	untrustedHTTPS := httptest.NewRequest(http.MethodGet, "/api/auth/status", nil)
	untrustedHTTPS.RemoteAddr = "203.0.113.1:1234"
	untrustedHTTPS.Header.Set("X-Forwarded-Proto", "https")
	untrustedRecorder := httptest.NewRecorder()
	fixture.app.ServeHTTP(untrustedRecorder, untrustedHTTPS)
	if untrustedRecorder.Header().Get("Strict-Transport-Security") != "" {
		t.Fatal("HSTS trusted untrusted X-Forwarded-Proto")
	}
	for _, path := range []string{"/api/health", "/api/health/live", "/api/health/ready"} {
		if response := performTestRequest(fixture.app, http.MethodGet, path, testRequestOptions{}); response.Code == http.StatusUnauthorized {
			t.Errorf("public endpoint %s requires authentication", path)
		}
	}
	for _, path := range []string{"/api/library", "/api/operations", "/api/downloads", "/api/settings"} {
		if response := performTestRequest(fixture.app, http.MethodGet, path, testRequestOptions{}); response.Code != http.StatusUnauthorized {
			t.Errorf("protected endpoint %s allowed unauthenticated access: %d", path, response.Code)
		}
	}
	if response := performTestRequest(fixture.app, http.MethodPost, "/api/library/scan", testRequestOptions{}); response.Code != http.StatusUnauthorized {
		t.Errorf("protected mutation allowed unauthenticated access: %d", response.Code)
	}
	if response := performTestRequest(fixture.app, http.MethodGet, "/assets/app.js", testRequestOptions{}); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "console.log") {
		t.Fatalf("static asset: %d %s", response.Code, response.Body.String())
	}
	leak := performTestRequest(fixture.app, http.MethodGet, "/leak.txt", testRequestOptions{})
	if leak.Code == http.StatusOK || strings.Contains(leak.Body.String(), "outside-secret") {
		t.Fatalf("static handler served escaping symlink: %d %s", leak.Code, leak.Body.String())
	}
	redirect := httptest.NewRequest(http.MethodGet, "/settings", nil)
	redirect.Header.Set("Accept", "text/html")
	redirectRecorder := httptest.NewRecorder()
	fixture.app.ServeHTTP(redirectRecorder, redirect)
	if redirectRecorder.Code != http.StatusFound || !strings.Contains(redirectRecorder.Header().Get("Location"), "/login") {
		t.Fatalf("SPA navigation without session: %d %q", redirectRecorder.Code, redirectRecorder.Header().Get("Location"))
	}
	cookie, _ := setupTestAdministrator(t, fixture, "valid-password-123")
	spa := httptest.NewRequest(http.MethodGet, "/settings", nil)
	spa.Header.Set("Accept", "text/html")
	spa.AddCookie(cookie)
	spaRecorder := httptest.NewRecorder()
	fixture.app.ServeHTTP(spaRecorder, spa)
	if spaRecorder.Code != http.StatusOK || !strings.Contains(spaRecorder.Body.String(), "<title>app</title>") {
		t.Fatalf("authenticated SPA navigation: %d %s", spaRecorder.Code, spaRecorder.Body.String())
	}
	oversized := performTestRequest(fixture.app, http.MethodPost, "/api/auth/login", testRequestOptions{
		body: `{"username":"admin","password":"` + strings.Repeat("a", 1<<20) + `"}`,
	})
	if oversized.Code != http.StatusRequestEntityTooLarge || strings.Contains(oversized.Body.String(), "password") {
		t.Fatalf("oversized JSON request: %d %s", oversized.Code, oversized.Body.String())
	}
}
