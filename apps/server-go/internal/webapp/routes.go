package webapp

import (
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf16"

	"reelshelf/server/internal/library"
)

var imdbPattern = regexp.MustCompile(`^tt[0-9]{7,10}$`)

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

// Old clients must refresh before performing any download action. The old
// hash-based endpoints deliberately never dispatch to numeric-ID tasks.
func (s *Server) registerRetiredDownloads() {
	retired := func(_ http.ResponseWriter, _ *http.Request) (any, error) {
		return nil, &HTTPError{"DOWNLOAD_API_RETIRED", "Обновите страницу. Используйте разделы «Загрузки» и «Скачанные файлы».", http.StatusGone}
	}
	s.route("/api/downloads", 200, retired)
	s.route("/api/downloads/", 200, retired)
}

func transmissionNotConfigured() error {
	return &HTTPError{"TRANSMISSION_NOT_CONFIGURED", "Подключение Transmission не настроено.", 503}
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
