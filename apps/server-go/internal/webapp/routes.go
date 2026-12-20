package webapp

import (
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/library"
)

var imdbPattern = regexp.MustCompile(`^tt[0-9]{7,10}$`)
var hashPattern = regexp.MustCompile(`^[a-fA-F0-9]{40}([a-fA-F0-9]{24})?$`)

func (s *Server) registerLibrary() {
	for _, route := range []struct {
		pattern, action string
		status          int
		needsMovie      bool
	}{
		{"GET /api/library", "read-library", 200, false},
		{"POST /api/library/scan", "start-scan", 202, false},
		{"GET /api/library/trash", "read-trash", 200, false},
		{"PUT /api/library/files/{id}/movie", "save-movie", 200, true},
		{"POST /api/library/files/{id}/rename/preview", "preview-rename", 200, true},
		{"PUT /api/library/files/{id}/rename", "rename", 200, true},
		{"DELETE /api/library/files/{id}", "trash", 200, false},
		{"POST /api/library/trash/{id}/restore", "restore", 200, false},
		{"DELETE /api/library/trash/{id}", "delete", 200, false},
	} {
		s.route(route.pattern, route.status, func(w http.ResponseWriter, r *http.Request) (any, error) {
			var id int64
			if raw := r.PathValue("id"); raw != "" {
				var err error
				if id, err = positiveID(raw); err != nil {
					return nil, err
				}
			}
			var movie library.MovieInput
			if route.needsMovie {
				if err := decode(w, r, &movie); err != nil {
					return nil, err
				}
				if movie.Year < 1888 || movie.Year > 3000 || movie.Title == "" || len(utf16.Encode([]rune(movie.Title))) > 200 ||
					strings.IndexFunc(movie.Title, func(r rune) bool { return r < 32 || r == 127 || r == '/' || r == '\\' }) >= 0 ||
					(route.action == "save-movie" && (movie.TMDBID != nil && *movie.TMDBID < 1 || movie.IMDbID != nil && !imdbPattern.MatchString(*movie.IMDbID))) {
					return nil, invalidRequest()
				}
			}
			value, err := s.library.Execute(route.action, id, movie)
			if err != nil || route.action != "save-movie" || s.tmdb == nil {
				return value, err
			}
			movieID, status, err := s.tmdb.fileMovie(id)
			if err == nil && status == "not_requested" {
				_, _ = s.tmdb.search(r.Context(), movieID, false)
				if refreshed, err := s.library.Execute("read-file", id, library.MovieInput{}); err == nil {
					return refreshed, nil
				}
			}
			return value, nil
		})
	}
	s.route("POST /api/library/movies/{id}/tmdb/search", 200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		if s.tmdb == nil {
			return nil, tmdbNotConfigured()
		}
		return s.tmdb.search(r.Context(), id, true)
	})
	s.route("PUT /api/library/movies/{id}/tmdb/match", 200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		var input struct {
			ID int64 `json:"tmdbId"`
		}
		if err := decode(w, r, &input); err != nil {
			return nil, err
		}
		if input.ID < 1 {
			return nil, invalidRequest()
		}
		if s.tmdb == nil {
			return nil, tmdbNotConfigured()
		}
		return s.tmdb.selectMovie(r.Context(), id, input.ID, true)
	})
}

func (s *Server) registerDownloads() {
	s.route("GET /api/downloads", 200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		if s.transmission == nil {
			return object{"connection": object{"freeSpaceBytes": nil, "message": "Подключение Transmission не настроено.",
				"staleSince": nil, "status": "not_configured", "version": nil}, "torrents": []any{}}, nil
		}
		return s.transmission.View(r.Context()), nil
	})
	s.route("POST /api/downloads/preview", 200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		data, _, err := readTorrentForm(w, r)
		if err != nil {
			return nil, err
		}
		return downloads.ParseTorrent(data)
	})
	s.route("POST /api/downloads", 200, s.addTorrent)
	s.route("GET /api/downloads/{hash}/{resource}", 200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		if r.PathValue("resource") != "files" {
			return nil, notFound()
		}
		hash, err := validHash(r.PathValue("hash"))
		if err != nil {
			return nil, err
		}
		if s.transmission == nil {
			return nil, transmissionNotConfigured()
		}
		return s.transmission.Client.ReadFiles(r.Context(), hash)
	})
	for _, action := range []string{"stop", "start", "verify", "reannounce", "remove", "finish", "keep-seeding", "move-and-seed",
		"delete-download", "recover-orphan", "delete-orphan", "dismiss-missing", "retry-import"} {
		s.route("POST /api/downloads/{hash}/"+action, 200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
			hash, err := validHash(r.PathValue("hash"))
			if err != nil {
				return nil, err
			}
			if s.transmission == nil {
				return nil, transmissionNotConfigured()
			}
			if !s.lockDownload(hash) {
				return nil, downloadInProgress()
			}
			defer s.unlockDownload(hash)
			ctx := r.Context()
			switch action {
			case "finish", "move-and-seed", "retry-import":
				// A browser disconnect must not interrupt a move that has started.
				ctx = s.ctx
			}
			return object{"accepted": true}, s.transmission.Control(ctx, action, hash)
		})
	}
	s.route("GET /api/downloads/tmdb/search", 200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		query := r.URL.Query().Get("query")
		var year int
		if q := r.URL.Query().Get("year"); q != "" {
			n, err := strconv.Atoi(q)
			if err != nil || n < 1888 || n > 3000 {
				return nil, invalidRequest()
			}
			year = n
		}
		if query == "" || len(utf16.Encode([]rune(query))) > 200 {
			return nil, invalidRequest()
		}
		if s.tmdb == nil {
			return nil, tmdbNotConfigured()
		}
		candidates, err := s.tmdb.candidates(r.Context(), query, year)
		return object{"candidates": candidates}, err
	})
	s.route("GET /api/downloads/tmdb/{id}", 200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		if s.tmdb == nil {
			return nil, tmdbNotConfigured()
		}
		movie, err := s.tmdb.details(r.Context(), id)
		return object{"candidate": movie.candidate()}, err
	})
}

func (s *Server) lockDownload(hash string) bool {
	s.activeMu.Lock()
	defer s.activeMu.Unlock()
	if s.activeDownloads[hash] {
		return false
	}
	s.activeDownloads[hash] = true
	return true
}
func (s *Server) unlockDownload(hash string) {
	s.activeMu.Lock()
	defer s.activeMu.Unlock()
	delete(s.activeDownloads, hash)
}
func downloadInProgress() error {
	return &HTTPError{"DOWNLOAD_ACTION_IN_PROGRESS", "Дождитесь завершения текущего действия с загрузкой.", 409}
}

func validHash(hash string) (string, error) {
	if !hashPattern.MatchString(hash) {
		return "", invalidRequest()
	}
	return strings.ToLower(hash), nil
}

func transmissionNotConfigured() error {
	return &HTTPError{"TRANSMISSION_NOT_CONFIGURED", "Подключение Transmission не настроено.", 503}
}

func (s *Server) addTorrent(w http.ResponseWriter, r *http.Request) (any, error) {
	data, fields, err := readTorrentForm(w, r)
	if err != nil {
		return nil, err
	}
	year, err := strconv.Atoi(fields["releaseYear"])
	if err != nil {
		return nil, &HTTPError{"MOVIE_YEAR_INVALID", "Укажите корректный год выпуска фильма.", 400}
	}
	index, err := strconv.Atoi(fields["selectedFileIndex"])
	if err != nil {
		return nil, &HTTPError{"TORRENT_FILE_SELECTION_INVALID", "Выберите видеофайл из содержимого торрента.", 400}
	}
	var tmdb *int64
	if raw := fields["tmdbId"]; raw != "" {
		n, err := positiveID(raw)
		if err != nil {
			return nil, &HTTPError{"TMDB_ID_INVALID", "Укажите корректный TMDB ID.", 400}
		}
		tmdb = &n
	}
	if s.transmission == nil {
		return nil, transmissionNotConfigured()
	}
	hash := fields["infoHash"]
	if !s.lockDownload(hash) {
		return nil, downloadInProgress()
	}
	defer s.unlockDownload(hash)
	return s.transmission.Add(r.Context(), downloads.AddDownload{Hash: hash, Title: fields["originalTitle"], Year: year, Index: index, TMDB: tmdb, Torrent: data})
}

func readTorrentForm(w http.ResponseWriter, r *http.Request) ([]byte, map[string]string, error) {
	const limit = 10 * 1024 * 1024
	r.Body = http.MaxBytesReader(w, r.Body, limit+256*1024)
	reader, err := r.MultipartReader()
	if err != nil {
		if isRequestTooLarge(err) {
			return nil, nil, requestTooLarge()
		}
		return nil, nil, &HTTPError{"TORRENT_FILE_INVALID", "Выберите файл с расширением .torrent.", 400}
	}
	fields := make(map[string]string)
	var data []byte
	for n := 0; n < 16; n++ {
		part, err := reader.NextPart()
		if err == io.EOF {
			if data == nil {
				return nil, nil, &HTTPError{"TORRENT_FILE_INVALID", "Выберите файл с расширением .torrent.", 400}
			}
			return data, fields, nil
		}
		if err != nil {
			if isRequestTooLarge(err) {
				return nil, nil, requestTooLarge()
			}
			return nil, nil, invalidRequest()
		}
		if name := part.FileName(); name != "" {
			if data != nil || !strings.HasSuffix(strings.ToLower(name), ".torrent") {
				return nil, nil, &HTTPError{"TORRENT_FILE_INVALID", "Выберите файл с расширением .torrent.", 400}
			}
			data, err = io.ReadAll(io.LimitReader(part, limit+1))
			if err != nil {
				if isRequestTooLarge(err) {
					return nil, nil, requestTooLarge()
				}
				return nil, nil, invalidRequest()
			}
			if len(data) > limit {
				return nil, nil, &HTTPError{"HTTP_413", fmt.Sprintf("Размер torrent-файла превышает %d МиБ.", limit/(1024*1024)), 413}
			}
		} else {
			value, err := io.ReadAll(io.LimitReader(part, 4097))
			if err != nil {
				if isRequestTooLarge(err) {
					return nil, nil, requestTooLarge()
				}
				return nil, nil, invalidRequest()
			}
			if len(value) > 4096 {
				return nil, nil, invalidRequest()
			}
			fields[part.FormName()] = strings.TrimSpace(string(value))
		}
	}
	return nil, nil, invalidRequest()
}
