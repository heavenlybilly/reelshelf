package webapp

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/scrypt"
)

const sessionCookie = "reelshelf_session"
const loginWindow = int64(15 * time.Minute / time.Millisecond)

var usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9._-]{3,64}$`)

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type user struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

type session struct {
	ID, CSRFHash string
	User         user
}

func tokenHash(token string) string {
	hash := sha256.Sum256([]byte(token))
	return hex.EncodeToString(hash[:])
}

func randomToken(size int) string {
	return base64.RawURLEncoding.EncodeToString(randomBytes(size))
}

func randomBytes(size int) []byte {
	value := make([]byte, size)
	rand.Read(value)
	return value
}

func hashPassword(password string) (string, error) {
	salt := randomBytes(16)
	key, err := scrypt.Key([]byte(password), salt, 16384, 8, 1, 64)
	if err != nil {
		return "", err
	}
	return "scrypt$" + base64.RawURLEncoding.EncodeToString(salt) + "$" + base64.RawURLEncoding.EncodeToString(key), nil
}

func verifyPassword(password, hash string) bool {
	fields := strings.Split(hash, "$")
	if len(fields) != 3 || fields[0] != "scrypt" {
		return false
	}
	salt, saltErr := base64.RawURLEncoding.DecodeString(fields[1])
	expected, keyErr := base64.RawURLEncoding.DecodeString(fields[2])
	if saltErr != nil || keyErr != nil || len(salt) != 16 || len(expected) != 64 {
		return false
	}
	key, err := scrypt.Key([]byte(password), salt, 16384, 8, 1, 64)
	return err == nil && subtle.ConstantTimeCompare(key, expected) == 1
}

func (s *Server) authenticate(r *http.Request) (*session, error) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || cookie.Value == "" {
		return nil, nil
	}
	var current session
	var expires int64
	err = s.db.QueryRow(`SELECT s.id, s.csrf_hash, s.expires_at, a.id, a.username
		FROM auth_sessions s JOIN administrators a ON a.id = s.administrator_id WHERE token_hash = ?`, tokenHash(cookie.Value)).
		Scan(&current.ID, &current.CSRFHash, &expires, &current.User.ID, &current.User.Username)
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

func (s *Server) authStatus(_ http.ResponseWriter, r *http.Request) (any, error) {
	current := sessionFrom(r)
	if current == nil {
		var count int
		err := s.db.QueryRow("SELECT count(*) FROM administrators").Scan(&count)
		return object{"authenticated": false, "setupRequired": count == 0}, err
	}
	csrf := randomToken(32)
	if _, err := s.db.Exec("UPDATE auth_sessions SET csrf_hash = ? WHERE id = ?", tokenHash(csrf), current.ID); err != nil {
		return nil, err
	}
	return authState(current.User, csrf), nil
}

func authState(user user, csrf string) object {
	return object{"authenticated": true, "setupRequired": false, "csrfToken": csrf, "user": user}
}

func (s *Server) authenticateCredentials(w http.ResponseWriter, r *http.Request, setup bool) (any, error) {
	var input credentials
	if err := decode(w, r, &input); err != nil {
		return nil, err
	}
	if !usernamePattern.MatchString(input.Username) || input.Password == "" {
		return nil, invalidRequest()
	}
	select {
	case s.authSlots <- struct{}{}:
		defer func() { <-s.authSlots }()
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}

	var current user
	var key, passwordHash string
	if setup {
		var configured bool
		if err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM administrators)").Scan(&configured); err != nil {
			return nil, err
		}
		if configured {
			return nil, alreadyConfigured()
		}
		var err error
		passwordHash, err = hashPassword(input.Password)
		if err != nil {
			return nil, err
		}
		current = user{ID: 1, Username: input.Username}
	} else {
		ip, _, _ := net.SplitHostPort(r.RemoteAddr)
		key = tokenHash(ip + "\x00" + strings.ToLower(input.Username))
		var blocked sql.NullInt64
		err := s.db.QueryRow("SELECT blocked_until FROM login_attempts WHERE key = ?", key).Scan(&blocked)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if blocked.Valid && blocked.Int64 > time.Now().UnixMilli() {
			return nil, &HTTPError{"AUTH_RATE_LIMITED", "Слишком много попыток входа. Повторите позже.", 429}
		}

		err = s.db.QueryRow("SELECT id, username, password_hash FROM administrators WHERE username = ? COLLATE NOCASE",
			input.Username).Scan(&current.ID, &current.Username, &passwordHash)
		missing := errors.Is(err, sql.ErrNoRows)
		if missing {
			passwordHash = s.dummyHash
		} else if err != nil {
			return nil, err
		}
		if matches := verifyPassword(input.Password, passwordHash); !matches || missing {
			if err := s.recordLoginFailure(key); err != nil {
				return nil, err
			}
			return nil, invalidCredentials()
		}
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	if setup {
		result, err := tx.Exec(`INSERT OR IGNORE INTO administrators
			(id, username, password_hash, created_at, updated_at) VALUES (1, ?, ?, ?, ?)`,
			current.Username, passwordHash, now, now)
		if err != nil {
			return nil, err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			return nil, alreadyConfigured()
		}
	} else {
		var stored string
		if err := tx.QueryRow("SELECT password_hash FROM administrators WHERE id = ?", current.ID).Scan(&stored); err != nil {
			return nil, err
		}
		if stored != passwordHash {
			return nil, invalidCredentials()
		}
		if _, err := tx.Exec("DELETE FROM login_attempts WHERE key = ?", key); err != nil {
			return nil, err
		}
	}
	token, csrf := randomToken(32), randomToken(32)
	if _, err := tx.Exec("DELETE FROM auth_sessions WHERE expires_at <= ?", now); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO auth_sessions
		(id, administrator_id, token_hash, csrf_hash, created_at, expires_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, hex.EncodeToString(randomBytes(16)), current.ID, tokenHash(token),
		tokenHash(csrf), now, now+int64(s.config.SessionTTL)*1000, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: token, Path: "/", HttpOnly: true,
		Secure: s.config.SecureCookies, SameSite: http.SameSiteStrictMode, MaxAge: s.config.SessionTTL})
	return authState(current, csrf), nil
}

func alreadyConfigured() error {
	return &HTTPError{"AUTH_ALREADY_CONFIGURED", "Администратор уже создан.", 409}
}

func (s *Server) recordLoginFailure(key string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	var window int64
	var failures int
	err = tx.QueryRow("SELECT failures, window_started_at FROM login_attempts WHERE key = ?", key).Scan(&failures, &window)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && now-window >= loginWindow) {
		failures, window = 0, now
	} else if err != nil {
		return err
	}
	failures++
	var blocked any
	if failures >= 5 {
		blocked = now + loginWindow
	}
	_, err = tx.Exec(`INSERT INTO login_attempts (key, failures, window_started_at, blocked_until)
		VALUES (?, ?, ?, ?) ON CONFLICT(key) DO UPDATE SET failures = excluded.failures,
		window_started_at = excluded.window_started_at, blocked_until = excluded.blocked_until`, key, failures, window, blocked)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) (any, error) {
	if _, err := s.db.Exec("DELETE FROM auth_sessions WHERE id = ?", sessionFrom(r).ID); err != nil {
		return nil, err
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: s.config.SecureCookies, MaxAge: -1})
	return object{"success": true}, nil
}

func ResetPassword(db *sql.DB, username, password string) error {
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
	return tx.Commit()
}
