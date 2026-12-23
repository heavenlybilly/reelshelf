package webapp

import (
	"net/http"
	"strconv"
	"unicode/utf16"

	"reelshelf/server/internal/fileimports"
)

func (s *Server) registerFileImports() {
	s.route("POST /api/downloaded-files/{id}/import", 202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		var input fileimports.ImportRequest
		if err = decode(w, r, &input); err != nil {
			return nil, err
		}
		return s.imports.Enqueue(r.Context(), id, input)
	})
	s.route("GET /api/file-imports", 200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		jobs, err := s.imports.ListJobs(r.Context())
		return object{"imports": jobs}, err
	})
	s.route("POST /api/file-imports/{id}/retry", 202, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return s.imports.Retry(r.Context(), id)
	})
	s.route("GET /api/file-imports/attempts/{id}", 200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		attempts, err := s.imports.Attempts(r.Context(), id)
		return object{"attempts": attempts}, err
	})
	s.route("GET /api/file-imports/{id}", 200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return s.imports.GetJob(r.Context(), id)
	})
	s.route("GET /api/file-imports/tmdb/search", 200, s.searchTMDB)
	s.route("GET /api/file-imports/tmdb/{id}", 200, s.detailTMDB)
	s.route("GET /api/file-imports/movies", 200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var year int
		var err error
		if raw := r.URL.Query().Get("year"); raw != "" {
			year, err = strconv.Atoi(raw)
			if err != nil || year < 1888 || year > 3000 {
				return nil, invalidRequest()
			}
		}
		movies, err := s.imports.SearchMovies(r.Context(), r.URL.Query().Get("query"), year)
		if err != nil {
			return nil, err
		}
		return object{"movies": movies}, nil
	})
	s.route("POST /api/downloaded-files/{id}/import-preview", 200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		var input fileimports.MovieSelection
		if err = decode(w, r, &input); err != nil {
			return nil, err
		}
		return s.imports.Preview(r.Context(), id, input)
	})
}

func (s *Server) searchTMDB(_ http.ResponseWriter, r *http.Request) (any, error) {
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
}

func (s *Server) detailTMDB(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := positiveID(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	if s.tmdb == nil {
		return nil, tmdbNotConfigured()
	}
	movie, err := s.tmdb.details(r.Context(), id)
	return object{"candidate": movie.candidate()}, err
}
