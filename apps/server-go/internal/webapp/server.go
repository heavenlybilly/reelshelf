package webapp

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"reelshelf/server/internal/downloadedfiles"
	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/fileguard"
	"reelshelf/server/internal/fileimports"
	"reelshelf/server/internal/library"
	"reelshelf/server/internal/storage"
	"reelshelf/server/internal/torrents"
)

type object = map[string]any

type HTTPError struct {
	Code, Message string
	Status        int
}

func (e *HTTPError) Error() string { return e.Message }

type Server struct {
	config          Config
	db              *sql.DB
	library         *library.Service
	downloaded      *downloadedfiles.Service
	imports         *fileimports.Service
	torrents        *torrents.Service
	transmission    *downloads.Service
	storage         *storage.Guard
	tmdb            *metadata
	authLimiter     *authLimiter
	dummyHash       string
	trustedProxies  []*net.IPNet
	activeMu        sync.Mutex
	activeDownloads map[string]bool
	ctx             context.Context
	cancel          context.CancelFunc
	background      sync.WaitGroup
	tmdbQueue       chan struct{}
	requestID       atomic.Uint64
	mux             *http.ServeMux
}

func New(config Config, db *sql.DB) (*Server, error) {
	ctx, cancel := context.WithCancel(context.Background())
	trustedProxies, err := parseTrustedProxies(config.TrustedProxies)
	if err != nil {
		cancel()
		return nil, err
	}
	var storedMediaIdentity, storedDownloadsIdentity sql.NullString
	if err := db.QueryRow(`SELECT media_mount_identity, downloads_mount_identity
		FROM app_settings WHERE id = 1`).Scan(&storedMediaIdentity, &storedDownloadsIdentity); err != nil {
		cancel()
		return nil, err
	}
	guard := storage.NewWithIdentity(config.MediaMount, config.DownloadsMount,
		storedMediaIdentity.String, storedDownloadsIdentity.String, config.MountInfo)
	guard.SetIdentitySaver(func(mediaIdentity, downloadsIdentity string) error {
		nullable := func(value string) any {
			if value == "" {
				return nil
			}
			return value
		}
		_, err := db.Exec(`UPDATE app_settings SET media_mount_identity = ?, downloads_mount_identity = ?
			WHERE id = 1`, nullable(mediaIdentity), nullable(downloadsIdentity))
		return err
	})
	if err := guard.CaptureIdentities(); err != nil {
		fmt.Fprintln(os.Stderr, "storage mount identity:", err)
	}
	s := &Server{config: config, db: db, ctx: ctx, cancel: cancel, mux: http.NewServeMux(),
		authLimiter: newAuthLimiter(authMaxActive, authMaxWaiting), activeDownloads: make(map[string]bool),
		tmdbQueue: make(chan struct{}, 1), storage: guard, trustedProxies: trustedProxies}
	settings, err := s.readSettings()
	if err != nil {
		cancel()
		return nil, err
	}
	s.dummyHash, err = cachedDummyHash()
	if err != nil {
		cancel()
		return nil, err
	}
	if config.SetupSecret != "" {
		if err := initializeSetupSecret(db, config.SetupSecret); err != nil {
			cancel()
			return nil, err
		}
	}
	if err := cleanupAuthState(db, time.Now().UnixMilli()); err != nil {
		fmt.Fprintln(os.Stderr, "auth cleanup:", err)
	}
	// Файловые операции с сохранённым намерением восстанавливаются после
	// проверки хранилища ниже; остальные прерванные операции сразу помечаются
	// ошибкой, чтобы не оставаться в состоянии running.
	if _, err := db.Exec(`UPDATE operation_history SET status = 'error', completed_at = ?,
		error_message = 'Операция прервана перезапуском сервера.'
		WHERE status = 'running' AND (phase IS NULL OR phase = '')`, time.Now().UnixMilli()); err != nil {
		cancel()
		return nil, err
	}
	s.library, err = library.New(ctx, db, config.TMDBToken != "", func(_ string) {
		select {
		case s.tmdbQueue <- struct{}{}:
		default:
		}
	})
	if err == nil {
		s.library.SetStorage(guard)
		if recoverErr := s.library.RecoverInterrupted(); recoverErr != nil {
			cancel()
			return nil, recoverErr
		}
	}
	if err != nil {
		cancel()
		return nil, err
	}
	if config.TMDBToken != "" {
		s.tmdb = &metadata{db: db, token: config.TMDBToken, language: config.TMDBLanguage,
			http: &http.Client{Timeout: config.TMDBTimeout, CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			}}}
		s.background.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-s.tmdbQueue:
					s.tmdb.matchPending(ctx)
				}
			}
		})
	}
	if config.Transmission.BaseURL != "" {
		s.transmission = &downloads.Service{
			DB: db, Client: downloads.NewClient(config.Transmission),
			Scan: s.library.WaitForScan, ScanLocked: s.library.WaitForScanLocked,
			RecoverLocked: s.library.RecoverDeferredLocked,
			Storage:       guard, Gate: s.library.Gate(),
		}
		if err := s.transmission.Prepare(); err != nil {
			var unavailable *downloads.Error
			if !errors.As(err, &unavailable) || unavailable.Code != "DOWNLOADS_UNAVAILABLE" {
				cancel()
				s.background.Wait()
				return nil, err
			}
			fmt.Fprintln(os.Stderr, "downloads prepare:", err)
		}
		s.background.Go(func() { s.transmission.Watch(ctx) })
	}
	var torrentSource fileguard.TorrentSource
	if s.transmission != nil {
		torrentSource = s.transmission.Client
	}
	s.downloaded, err = downloadedfiles.New(ctx, db, torrentSource, guard, s.library.Gate())
	if err != nil {
		cancel()
		s.background.Wait()
		return nil, err
	}
	s.imports = &fileimports.Service{DB: db, Source: s.downloaded, RPC: torrentSource, Storage: guard, Gate: s.library.Gate()}
	if s.tmdb != nil {
		s.imports.TMDB = s.tmdb.importMovie
	}
	s.background.Go(func() { s.imports.Watch(ctx) })
	if s.transmission != nil {
		s.torrents = &torrents.Service{DB: db, RPC: s.transmission.Client, Storage: guard, Gate: s.library.Gate(), Scan: func() error { return s.downloaded.WaitForScan("manual") }}
		s.background.Go(func() { s.torrents.Watch(ctx) })
	}
	s.background.Go(func() { s.library.Schedule(time.Duration(settings.ScanIntervalSeconds) * time.Second) })
	s.background.Go(func() {
		s.downloaded.Schedule(time.Duration(settings.DownloadsScanIntervalSeconds) * time.Second)
	})
	s.background.Go(func() {
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := cleanupAuthState(db, time.Now().UnixMilli()); err != nil {
					fmt.Fprintln(os.Stderr, "auth cleanup:", err)
				}
			}
		}
	})
	s.registerRoutes()
	return s, nil
}

func (s *Server) Stop() { s.cancel() }

func (s *Server) Drain() {
	s.background.Wait()
	s.library.Drain()
	s.downloaded.Drain()
}

type requestContextKey int

const (
	requestIDKey requestContextKey = iota
	sessionKey
	clientIPKey
)

func sessionFrom(r *http.Request) *session {
	current, _ := r.Context().Value(sessionKey).(*session)
	return current
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := context.WithValue(r.Context(), requestIDKey, fmt.Sprintf("req-%x", s.requestID.Add(1)))
	r = r.WithContext(ctx)
	ip := s.clientIP(r)
	ctx = context.WithValue(ctx, clientIPKey, ip)
	r = r.WithContext(ctx)
	s.setSecurityHeaders(w, r)
	path := r.URL.Path
	isAPI := path == "/api" || strings.HasPrefix(path, "/api/")
	if isAPI {
		w.Header().Set("Cache-Control", "no-store")
	}
	if s.ctx.Err() != nil && !strings.HasPrefix(path, "/api/health/") {
		writeError(w, r, &HTTPError{"SERVER_STOPPING", "Сервер завершает работу.", 503})
		return
	}
	if isAPI && isMutatingMethod(r.Method) && !s.sameOriginRequest(r) {
		writeError(w, r, &HTTPError{"CSRF_ORIGIN_INVALID", "Запрос с другого источника отклонён.", 403})
		return
	}
	public := isPublicEndpoint(r.Method, path)
	statusEndpoint := r.Method == http.MethodGet && path == "/api/auth/status"
	html := !isAPI && r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html")
	if (isAPI && !public) || statusEndpoint || html {
		current, err := s.authenticate(r)
		if err != nil {
			writeError(w, r, err)
			return
		}
		if current == nil {
			if _, cookieErr := r.Cookie(sessionCookie); cookieErr == nil {
				s.clearSessionCookie(w)
			}
		}
		if isAPI && !public {
			if current == nil {
				writeError(w, r, authRequired())
				return
			}
			if isMutatingMethod(r.Method) {
				token := r.Header.Get("X-CSRF-Token")
				if token == "" || subtle.ConstantTimeCompare([]byte(tokenHash(token)), []byte(current.CSRFHash)) != 1 {
					writeError(w, r, &HTTPError{"CSRF_INVALID", "Проверка безопасности запроса не пройдена.", 403})
					return
				}
			}
		} else if html && current == nil && path != "/login" && path != "/setup" {
			redirect := strings.ReplaceAll(url.QueryEscape(r.URL.RequestURI()), "+", "%20")
			http.Redirect(w, r, "/login?redirect="+redirect, http.StatusFound)
			return
		}
		if current != nil {
			r = r.WithContext(context.WithValue(ctx, sessionKey, current))
		}
	}
	s.mux.ServeHTTP(w, r)
}

type endpoint func(http.ResponseWriter, *http.Request) (any, error)

func (s *Server) route(pattern string, status int, handle endpoint) {
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		data, err := handle(w, r)
		if err != nil {
			writeError(w, r, err)
			return
		}
		writeJSON(w, status, data)
	})
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	public := HTTPError{"INTERNAL_ERROR", "Внутренняя ошибка сервера.", 500}
	var local *HTTPError
	var lib *library.APIError
	var transfer *downloads.Error
	var indexed *downloadedfiles.Error
	var imported *fileimports.Error
	switch {
	case errors.As(err, &local):
		public = *local
	case errors.As(err, &lib):
		public = HTTPError{lib.Code, lib.Message, lib.Status}
	case errors.As(err, &transfer):
		public = HTTPError{transfer.Code, transfer.Message, transfer.Status}
	case errors.As(err, &indexed):
		public = HTTPError{indexed.Code, indexed.Message, indexed.Status}
	case errors.As(err, &imported):
		public = HTTPError{imported.Code, imported.Message, imported.Status}
	}
	id, _ := r.Context().Value(requestIDKey).(string)
	if public.Status >= 500 {
		slog.Error("request failed", "code", public.Code, "requestId", id)
	}
	writeJSON(w, public.Status, object{"error": object{"code": public.Code, "message": public.Message, "requestId": id}})
}

func invalidRequest() error {
	return &HTTPError{"VALIDATION_ERROR", "Параметры запроса не прошли проверку.", 400}
}

func notFound() error {
	return &HTTPError{"NOT_FOUND", "Ресурс не найден.", 404}
}

func requestTooLarge() error {
	return &HTTPError{"HTTP_413", "Слишком большой запрос.", 413}
}

func isRequestTooLarge(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr) || strings.Contains(err.Error(), "request body too large")
}

func decode(w http.ResponseWriter, r *http.Request, target any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := decoder.Decode(target); err != nil {
		if isRequestTooLarge(err) {
			return requestTooLarge()
		}
		return invalidRequest()
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		if isRequestTooLarge(err) {
			return requestTooLarge()
		}
		return invalidRequest()
	}
	return nil
}

func positiveID(value string) (int64, error) {
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n <= 0 {
		return 0, invalidRequest()
	}
	return n, nil
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if (r.Method != http.MethodGet && r.Method != http.MethodHead) ||
		path == "/api" || strings.HasPrefix(path, "/api/") {
		writeError(w, r, notFound())
		return
	}
	root, err := os.OpenRoot(s.config.Assets)
	if err != nil {
		writeError(w, r, notFound())
		return
	}
	defer root.Close()
	serveFile := func(name, displayName string) bool {
		file, err := root.Open(name)
		if err != nil {
			return false
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
		if displayName == "index.html" {
			w.Header().Set("Cache-Control", "no-cache")
		}
		http.ServeContent(w, r, displayName, info.ModTime(), file)
		return true
	}
	if name := strings.TrimPrefix(path, "/"); name != "" && filepath.IsLocal(filepath.FromSlash(name)) {
		if serveFile(filepath.FromSlash(name), filepath.Base(name)) {
			return
		}
	}
	if !strings.Contains(path, ".") {
		if serveFile("index.html", "index.html") {
			return
		}
	}
	writeError(w, r, notFound())
}

func (s *Server) registerRoutes() {
	s.route("GET /api/auth/status", 200, s.authStatus)
	s.route("POST /api/auth/setup", 200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.authenticateCredentials(w, r, true)
	})
	s.route("POST /api/auth/login", 200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.authenticateCredentials(w, r, false)
	})
	s.route("POST /api/auth/logout", 200, s.logout)
	s.route("GET /api/health/live", 200, func(http.ResponseWriter, *http.Request) (any, error) {
		return object{"status": "alive"}, nil
	})
	s.route("GET /api/health", 200, func(http.ResponseWriter, *http.Request) (any, error) {
		_, err := s.readSettings()
		return object{"status": "ok", "service": "reelshelf", "database": "ok"}, err
	})
	s.mux.HandleFunc("GET /api/health/ready", s.readiness)
	s.route("GET /api/settings", 200, func(http.ResponseWriter, *http.Request) (any, error) {
		return s.readSettings()
	})
	s.route("PUT /api/settings/media-path", 200, s.changePath(true))
	s.route("PUT /api/settings/downloads-path", 200, s.changePath(false))
	s.route("PUT /api/settings/downloads-scan-interval", 200, s.changeDownloadsScanInterval)
	s.route("GET /api/operations", 200, func(http.ResponseWriter, *http.Request) (any, error) {
		var rows string
		err := s.db.QueryRow(`SELECT json_object('operations', json_group_array(json_object(
			'id', id, 'type', type, 'title', title, 'target', target, 'status', status, 'errorMessage', error_message,
			'createdAt', strftime('%Y-%m-%dT%H:%M:%fZ', created_at/1000.0, 'unixepoch'),
			'completedAt', strftime('%Y-%m-%dT%H:%M:%fZ', completed_at/1000.0, 'unixepoch'))))
			FROM (SELECT * FROM operation_history ORDER BY created_at DESC, id DESC LIMIT 100)`).Scan(&rows)
		return json.RawMessage(rows), err
	})
	s.registerLibrary()
	s.registerDownloads()
	s.registerTorrents()
	s.registerDownloadedFiles()
	s.registerFileImports()
	s.mux.HandleFunc("/", s.static)
}
