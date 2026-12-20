package webapp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/scrypt"
)

const sessionCookie = "reelshelf_session"

const (
	comboWindow      = int64(15 * time.Minute / time.Millisecond)
	comboMaxFailures = 5
	ipMaxFailures    = 10

	passwordMinRunes      = 12
	passwordMaxBytes      = 1024
	loginPasswordMaxBytes = 4096

	authMaxActive  = 2
	authMaxWaiting = 6

	maxLoginAttemptRows = 4096

	currentScryptN = 1 << 17
	currentScryptR = 8
	currentScryptP = 1
	legacyScryptN  = 1 << 14
)

var usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9._-]{3,64}$`)

type credentials struct {
	Username    string `json:"username"`
	Password    string `json:"password"`
	SetupSecret string `json:"setupSecret"`
}

type user struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

type session struct {
	ID, CSRFHash, CSRF string
	User               user
}

type attemptPolicy struct {
	key         string
	maxFailures int
	window      int64
}

type authLimiter struct {
	slots      chan struct{}
	mu         sync.Mutex
	waiting    int
	maxWaiting int
	ipLocks    [256]sync.Mutex
}

func newAuthLimiter(maxActive, maxWaiting int) *authLimiter {
	return &authLimiter{slots: make(chan struct{}, maxActive), maxWaiting: maxWaiting}
}

func (l *authLimiter) acquire(ctx context.Context) (func(), bool, error) {
	l.mu.Lock()
	select {
	case l.slots <- struct{}{}:
		l.mu.Unlock()
		return l.releaseFunc(), true, nil
	default:
	}
	if l.waiting >= l.maxWaiting {
		l.mu.Unlock()
		return nil, false, nil
	}
	l.waiting++
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.waiting--
		l.mu.Unlock()
	}()
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case l.slots <- struct{}{}:
		return l.releaseFunc(), true, nil
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
}

func (l *authLimiter) releaseFunc() func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			<-l.slots
		})
	}
}

func tokenHash(token string) string {
	hash := sha256.Sum256([]byte(token))
	return hex.EncodeToString(hash[:])
}

func randomBytesChecked(size int) ([]byte, error) {
	value := make([]byte, size)
	if _, err := rand.Read(value); err != nil {
		return nil, err
	}
	return value, nil
}

func randomTokenChecked(size int) (string, error) {
	value, err := randomBytesChecked(size)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}

func randomToken(size int) string {
	token, err := randomTokenChecked(size)
	if err != nil {
		panic("crypto/rand failed")
	}
	return token
}

func hashPassword(password string) (string, error) {
	salt, err := randomBytesChecked(16)
	if err != nil {
		return "", err
	}
	key, err := scrypt.Key([]byte(password), salt, currentScryptN, currentScryptR, currentScryptP, 64)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("scrypt2$%d$%d$%d$%s$%s", currentScryptN, currentScryptR, currentScryptP,
		base64.RawURLEncoding.EncodeToString(salt), base64.RawURLEncoding.EncodeToString(key)), nil
}

func verifyPasswordDetails(password, hash string) (bool, bool) {
	fields := strings.Split(hash, "$")
	if len(fields) == 3 && fields[0] == "scrypt" {
		salt, saltErr := base64.RawURLEncoding.DecodeString(fields[1])
		expected, keyErr := base64.RawURLEncoding.DecodeString(fields[2])
		if saltErr != nil || keyErr != nil || len(salt) != 16 || len(expected) != 64 {
			return false, false
		}
		key, err := scrypt.Key([]byte(password), salt, legacyScryptN, 8, 1, 64)
		return err == nil && subtle.ConstantTimeCompare(key, expected) == 1, true
	}
	if len(fields) != 6 || fields[0] != "scrypt2" {
		return false, false
	}
	n, nErr := strconv.Atoi(fields[1])
	r, rErr := strconv.Atoi(fields[2])
	p, pErr := strconv.Atoi(fields[3])
	if nErr != nil || rErr != nil || pErr != nil ||
		n < 1<<10 || n > 1<<20 || n&(n-1) != 0 || r < 1 || r > 32 || p < 1 || p > 16 {
		return false, false
	}
	salt, saltErr := base64.RawURLEncoding.DecodeString(fields[4])
	expected, keyErr := base64.RawURLEncoding.DecodeString(fields[5])
	if saltErr != nil || keyErr != nil || len(salt) != 16 || len(expected) != 64 {
		return false, false
	}
	key, err := scrypt.Key([]byte(password), salt, n, r, p, 64)
	matches := err == nil && subtle.ConstantTimeCompare(key, expected) == 1
	needsRehash := n != currentScryptN || r != currentScryptR || p != currentScryptP
	return matches, needsRehash
}

func verifyPassword(password, hash string) bool {
	matches, _ := verifyPasswordDetails(password, hash)
	return matches
}

var (
	dummyHashOnce  sync.Once
	dummyHashValue string
	dummyHashErr   error
)

func cachedDummyHash() (string, error) {
	dummyHashOnce.Do(func() {
		dummyHashValue, dummyHashErr = hashPassword("invalid-password-placeholder")
	})
	return dummyHashValue, dummyHashErr
}

func validatePassword(password string) error {
	if !utf8.ValidString(password) {
		return &HTTPError{"AUTH_PASSWORD_INVALID", "Пароль содержит некорректные символы.", 400}
	}
	if utf8.RuneCountInString(password) < passwordMinRunes {
		return &HTTPError{
			"AUTH_PASSWORD_TOO_SHORT",
			fmt.Sprintf("Пароль должен содержать не менее %d символов.", passwordMinRunes),
			400,
		}
	}
	if len(password) > passwordMaxBytes {
		return &HTTPError{
			"AUTH_PASSWORD_TOO_LONG",
			fmt.Sprintf("Пароль слишком длинный: допустимо не более %d байт.", passwordMaxBytes),
			400,
		}
	}
	return nil
}

func (s *Server) authenticate(r *http.Request) (*session, error) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || cookie.Value == "" {
		return nil, nil
	}
	var current session
	var expires int64
	err = s.db.QueryRow(`SELECT s.id, s.csrf_hash, coalesce(s.csrf_token, ''), s.expires_at, a.id, a.username
		FROM auth_sessions s JOIN administrators a ON a.id = s.administrator_id WHERE token_hash = ?`, tokenHash(cookie.Value)).
		Scan(&current.ID, &current.CSRFHash, &current.CSRF, &expires, &current.User.ID, &current.User.Username)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	if expires <= now {
		_, err := s.db.Exec("DELETE FROM auth_sessions WHERE id = ?", current.ID)
		return nil, err
	}
	_, err = s.db.Exec("UPDATE auth_sessions SET last_seen_at = ? WHERE id = ?", now, current.ID)
	return &current, err
}

func authRequired() error {
	return &HTTPError{"AUTH_REQUIRED", "Требуется вход.", 401}
}

func invalidCredentials() error {
	return &HTTPError{"AUTH_INVALID_CREDENTIALS", "Неверное имя пользователя или пароль.", 401}
}

func setupSecretInvalid() error {
	return &HTTPError{"AUTH_SETUP_SECRET_INVALID", "Неверный секрет первоначальной настройки.", 403}
}

func (s *Server) authStatus(_ http.ResponseWriter, r *http.Request) (any, error) {
	current := sessionFrom(r)
	if current == nil {
		var count int
		err := s.db.QueryRow("SELECT count(*) FROM administrators").Scan(&count)
		return object{"authenticated": false, "setupRequired": count == 0}, err
	}
	csrf, err := s.ensureSessionCSRF(current)
	if err != nil {
		return nil, err
	}
	// Устаревшие сессии и записи попыток очищаются и при обычном обращении.
	_, _ = s.db.Exec("DELETE FROM auth_sessions WHERE expires_at <= ?", time.Now().UnixMilli())
	return authState(current.User, csrf), nil
}

func (s *Server) ensureSessionCSRF(current *session) (string, error) {
	if current.CSRF != "" {
		return current.CSRF, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var hash, token string
	if err := tx.QueryRow(`SELECT csrf_hash, coalesce(csrf_token, '') FROM auth_sessions WHERE id = ?`,
		current.ID).Scan(&hash, &token); err != nil {
		return "", err
	}
	if token == "" {
		token, err = randomTokenChecked(32)
		if err != nil {
			return "", err
		}
		hash = tokenHash(token)
		if _, err := tx.Exec("UPDATE auth_sessions SET csrf_hash = ?, csrf_token = ? WHERE id = ?",
			hash, token, current.ID); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	current.CSRF, current.CSRFHash = token, hash
	return token, nil
}

func authState(user user, csrf string) object {
	return object{"authenticated": true, "setupRequired": false, "csrfToken": csrf, "user": user}
}

func (s *Server) authenticateCredentials(w http.ResponseWriter, r *http.Request, setup bool) (any, error) {
	var input credentials
	if err := decode(w, r, &input); err != nil {
		return nil, err
	}
	if !usernamePattern.MatchString(input.Username) || input.Password == "" || len(input.Password) > loginPasswordMaxBytes {
		return nil, invalidRequest()
	}
	if setup {
		return s.setupAdministrator(w, r, input)
	}
	return s.loginAdministrator(w, r, input)
}

func (s *Server) setupAdministrator(w http.ResponseWriter, r *http.Request, input credentials) (any, error) {
	var configured bool
	if err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM administrators)").Scan(&configured); err != nil {
		return nil, err
	}
	if configured {
		return nil, alreadyConfigured()
	}
	release, accepted, err := s.authLimiter.acquire(r.Context())
	if err != nil {
		return nil, err
	}
	if !accepted {
		setRetryAfter(w, 1)
		return nil, &HTTPError{"AUTH_OVERLOADED", "Сервер занят проверкой попыток входа. Повторите позже.", 429}
	}
	defer release()
	// Проверка лимита и запись неудачи для одного IP выполняются последовательно.
	ipLock := &s.authLimiter.ipLocks[sha256.Sum256([]byte(clientIPFromRequest(r)))[0]]
	ipLock.Lock()
	defer ipLock.Unlock()
	if err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM administrators)").Scan(&configured); err != nil {
		return nil, err
	}
	if configured {
		return nil, alreadyConfigured()
	}
	policies := s.setupPolicies(r)
	if err := s.checkAttemptLimits(w, policies); err != nil {
		return nil, err
	}
	if err := s.verifySetupSecret(input.SetupSecret); err != nil {
		if recordErr := s.recordLoginFailures(policies); recordErr != nil {
			return nil, recordErr
		}
		return nil, err
	}
	if err := validatePassword(input.Password); err != nil {
		return nil, err
	}
	passwordHash, err := hashPassword(input.Password)
	if err != nil {
		return nil, err
	}
	token, csrf, err := newSessionTokens()
	if err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	var exists bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM administrators)").Scan(&exists); err != nil {
		return nil, err
	}
	if exists {
		return nil, alreadyConfigured()
	}
	result, err := tx.Exec("DELETE FROM setup_secret WHERE id = 1 AND secret_hash = ?", tokenHash(input.SetupSecret))
	if err != nil {
		return nil, err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return nil, setupSecretInvalid()
	}
	current := user{ID: 1, Username: input.Username}
	result, err = tx.Exec(`INSERT OR IGNORE INTO administrators
		(id, username, password_hash, created_at, updated_at) VALUES (1, ?, ?, ?, ?)`,
		current.Username, passwordHash, now, now)
	if err != nil {
		return nil, err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return nil, alreadyConfigured()
	}
	if _, err := tx.Exec("DELETE FROM setup_secret WHERE id = 1"); err != nil {
		return nil, err
	}
	if err := s.insertSession(tx, current.ID, token, csrf, now); err != nil {
		return nil, err
	}
	if _, err := tx.Exec("DELETE FROM login_attempts WHERE key = ?",
		policies[0].key); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.setSessionCookie(w, token, s.config.SessionTTL)
	return authState(current, csrf), nil
}

func (s *Server) loginAdministrator(w http.ResponseWriter, r *http.Request, input credentials) (any, error) {
	release, accepted, err := s.authLimiter.acquire(r.Context())
	if err != nil {
		return nil, err
	}
	if !accepted {
		setRetryAfter(w, 1)
		return nil, &HTTPError{"AUTH_OVERLOADED", "Сервер занят проверкой попыток входа. Повторите позже.", 429}
	}
	defer release()
	// Проверка лимита и запись неудачи для одного IP выполняются последовательно.
	ipLock := &s.authLimiter.ipLocks[sha256.Sum256([]byte(clientIPFromRequest(r)))[0]]
	ipLock.Lock()
	defer ipLock.Unlock()
	policies := s.loginPolicies(r, input.Username)
	if err := s.checkAttemptLimits(w, policies); err != nil {
		return nil, err
	}
	var current user
	var passwordHash string
	err = s.db.QueryRow("SELECT id, username, password_hash FROM administrators WHERE username = ? COLLATE NOCASE",
		input.Username).Scan(&current.ID, &current.Username, &passwordHash)
	missing := errors.Is(err, sql.ErrNoRows)
	if missing {
		passwordHash = s.dummyHash
	} else if err != nil {
		return nil, err
	}
	matches, needsRehash := verifyPasswordDetails(input.Password, passwordHash)
	// Always perform both legacy and current work for failed login attempts.
	// This also covers unknown usernames, which use the current dummy hash.
	if strings.HasPrefix(passwordHash, "scrypt$") {
		if !matches {
			verifyPassword(input.Password, s.dummyHash)
		}
	} else {
		if _, err := scrypt.Key([]byte(input.Password), make([]byte, 16), legacyScryptN, 8, 1, 64); err != nil {
			return nil, err
		}
	}
	if !matches || missing {
		if err := s.recordLoginFailures(policies); err != nil {
			return nil, err
		}
		return nil, invalidCredentials()
	}
	var rehashed string
	if needsRehash {
		rehashed, err = hashPassword(input.Password)
		if err != nil {
			return nil, err
		}
	}
	token, csrf, err := newSessionTokens()
	if err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	var stored string
	if err := tx.QueryRow("SELECT password_hash FROM administrators WHERE id = ?", current.ID).Scan(&stored); err != nil {
		return nil, err
	}
	if stored != passwordHash {
		return nil, invalidCredentials()
	}
	if rehashed != "" {
		if _, err := tx.Exec("UPDATE administrators SET password_hash = ?, updated_at = ? WHERE id = ?",
			rehashed, now, current.ID); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec("DELETE FROM login_attempts WHERE key IN (?, ?)",
		policies[0].key, policies[1].key); err != nil {
		return nil, err
	}
	if _, err := tx.Exec("DELETE FROM auth_sessions WHERE expires_at <= ?", now); err != nil {
		return nil, err
	}
	if err := s.insertSession(tx, current.ID, token, csrf, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.setSessionCookie(w, token, s.config.SessionTTL)
	return authState(current, csrf), nil
}

func newSessionTokens() (string, string, error) {
	token, err := randomTokenChecked(32)
	if err != nil {
		return "", "", err
	}
	csrf, err := randomTokenChecked(32)
	if err != nil {
		return "", "", err
	}
	return token, csrf, nil
}

func (s *Server) insertSession(tx *sql.Tx, administratorID int64, token, csrf string, now int64) error {
	idBytes, err := randomBytesChecked(16)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO auth_sessions
		(id, administrator_id, token_hash, csrf_hash, csrf_token, created_at, expires_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, hex.EncodeToString(idBytes), administratorID, tokenHash(token),
		tokenHash(csrf), csrf, now, now+int64(s.config.SessionTTL)*1000, now)
	return err
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string, maxAge int) {
	cookie := &http.Cookie{Name: sessionCookie, Value: token, Path: "/", HttpOnly: true,
		Secure: s.config.SecureCookies, SameSite: http.SameSiteStrictMode, MaxAge: maxAge}
	if maxAge < 0 {
		cookie.Expires = time.Unix(1, 0)
	}
	http.SetCookie(w, cookie)
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	s.setSessionCookie(w, "", -1)
}

func alreadyConfigured() error {
	return &HTTPError{"AUTH_ALREADY_CONFIGURED", "Администратор уже создан.", 409}
}

func (s *Server) loginPolicies(r *http.Request, username string) []attemptPolicy {
	ip := clientIPFromRequest(r)
	return []attemptPolicy{
		{key: tokenHash(ip + "\x00" + strings.ToLower(username)), maxFailures: comboMaxFailures, window: comboWindow},
		{key: tokenHash("ip\x00" + ip), maxFailures: ipMaxFailures, window: comboWindow},
	}
}

func (s *Server) setupPolicies(r *http.Request) []attemptPolicy {
	ip := clientIPFromRequest(r)
	return []attemptPolicy{
		{key: tokenHash("ip\x00" + ip), maxFailures: ipMaxFailures, window: comboWindow},
	}
}

func setRetryAfter(w http.ResponseWriter, seconds int) {
	if seconds < 1 {
		seconds = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
}

func (s *Server) checkAttemptLimits(w http.ResponseWriter, policies []attemptPolicy) error {
	now := time.Now().UnixMilli()
	var maxBlocked sql.NullInt64
	for _, policy := range policies {
		var blocked sql.NullInt64
		err := s.db.QueryRow("SELECT blocked_until FROM login_attempts WHERE key = ?", policy.key).Scan(&blocked)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if blocked.Valid && blocked.Int64 > now && (!maxBlocked.Valid || blocked.Int64 > maxBlocked.Int64) {
			maxBlocked = blocked
		}
	}
	if maxBlocked.Valid {
		retry := int((maxBlocked.Int64 - now + 999) / 1000)
		setRetryAfter(w, retry)
		return &HTTPError{"AUTH_RATE_LIMITED", "Слишком много попыток входа. Повторите позже.", 429}
	}
	return nil
}

func (s *Server) recordLoginFailures(policies []attemptPolicy) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	for _, policy := range policies {
		var failures int
		var window int64
		var blocked sql.NullInt64
		err := tx.QueryRow("SELECT failures, window_started_at, blocked_until FROM login_attempts WHERE key = ?",
			policy.key).Scan(&failures, &window, &blocked)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && now-window >= policy.window) {
			failures, window = 0, now
			blocked = sql.NullInt64{}
		} else if err != nil {
			return err
		}
		if blocked.Valid && blocked.Int64 > now {
			continue
		}
		failures++
		var blockedValue any
		if failures >= policy.maxFailures {
			blockedValue = now + policy.window
		}
		if _, err := tx.Exec(`INSERT INTO login_attempts (key, failures, window_started_at, blocked_until)
			VALUES (?, ?, ?, ?) ON CONFLICT(key) DO UPDATE SET failures = excluded.failures,
			window_started_at = excluded.window_started_at, blocked_until = excluded.blocked_until`,
			policy.key, failures, window, blockedValue); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM login_attempts
		WHERE window_started_at < ? AND (blocked_until IS NULL OR blocked_until <= ?)`,
		now-comboWindow, now); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM login_attempts WHERE key NOT IN (
		SELECT key FROM login_attempts ORDER BY window_started_at DESC LIMIT ?)`, maxLoginAttemptRows); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) (any, error) {
	if _, err := s.db.Exec("DELETE FROM auth_sessions WHERE id = ?", sessionFrom(r).ID); err != nil {
		return nil, err
	}
	s.clearSessionCookie(w)
	return object{"success": true}, nil
}

func initializeSetupSecret(db *sql.DB, secret string) error {
	_, err := db.Exec(`INSERT INTO setup_secret (id, secret_hash, created_at)
		SELECT 1, ?, ? WHERE NOT EXISTS (SELECT 1 FROM administrators)
		ON CONFLICT(id) DO NOTHING`, tokenHash(secret), time.Now().UnixMilli())
	return err
}

// GenerateSetupSecret создаёт новый одноразовый секрет первичной настройки,
// сохраняя только его SHA-256 в SQLite, и возвращает исходное значение для
// локальной административной команды. Старый секрет становится недействителен.
func GenerateSetupSecret(db *sql.DB) (string, error) {
	secret, err := randomTokenChecked(32)
	if err != nil {
		return "", err
	}
	result, err := db.Exec(`INSERT INTO setup_secret (id, secret_hash, created_at)
		SELECT 1, ?, ? WHERE NOT EXISTS (SELECT 1 FROM administrators)
		ON CONFLICT(id) DO UPDATE SET secret_hash = excluded.secret_hash, created_at = excluded.created_at`,
		tokenHash(secret), time.Now().UnixMilli())
	if err != nil {
		return "", err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if count != 1 {
		return "", alreadyConfigured()
	}
	return secret, nil
}

func (s *Server) verifySetupSecret(secret string) error {
	if secret == "" || len(secret) > 4096 {
		return setupSecretInvalid()
	}
	var stored string
	err := s.db.QueryRow("SELECT secret_hash FROM setup_secret WHERE id = 1").Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return &HTTPError{
			"AUTH_SETUP_SECRET_REQUIRED",
			"Секрет первоначальной настройки не создан. Выполните локальную административную команду setup-secret.",
			409,
		}
	}
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(tokenHash(secret)), []byte(stored)) != 1 {
		return setupSecretInvalid()
	}
	return nil
}

func cleanupAuthState(db *sql.DB, now int64) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM auth_sessions WHERE expires_at <= ?", now); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM login_attempts
		WHERE window_started_at < ? AND (blocked_until IS NULL OR blocked_until <= ?)`,
		now-comboWindow, now); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM login_attempts WHERE key NOT IN (
		SELECT key FROM login_attempts ORDER BY window_started_at DESC LIMIT ?)`, maxLoginAttemptRows); err != nil {
		return err
	}
	return tx.Commit()
}

func ResetPassword(db *sql.DB, username, password string) error {
	if err := validatePassword(password); err != nil {
		return err
	}
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id int64
	err = tx.QueryRow("SELECT id FROM administrators WHERE username = ? COLLATE NOCASE", username).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return &HTTPError{"AUTH_USER_NOT_FOUND", "Администратор не найден.", 404}
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE administrators SET password_hash = ?, updated_at = ? WHERE id = ?", hash, time.Now().UnixMilli(), id); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM auth_sessions WHERE administrator_id = ?", id); err != nil {
		return err
	}
	// Локальное восстановление доступа не должно оставаться заблокированным
	// накопленными ограничениями попыток входа.
	if _, err := tx.Exec("DELETE FROM login_attempts"); err != nil {
		return err
	}
	return tx.Commit()
}
