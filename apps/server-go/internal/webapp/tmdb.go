package webapp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
	"reelshelf/server/internal/fileimports"
)

type metadata struct {
	db              *sql.DB
	http            *http.Client
	token, language string
}

type tmdbMovie struct {
	ID       int64    `json:"id"`
	Original *string  `json:"original_title"`
	Title    *string  `json:"title"`
	Language *string  `json:"original_language"`
	Release  *string  `json:"release_date"`
	Poster   *string  `json:"poster_path"`
	Backdrop *string  `json:"backdrop_path"`
	IMDB     *string  `json:"imdb_id"`
	Overview *string  `json:"overview"`
	Runtime  *int     `json:"runtime"`
	Vote     *float64 `json:"vote_average"`
}

type candidate struct {
	ID       int64   `json:"tmdbId"`
	Original string  `json:"originalTitle"`
	Title    string  `json:"title"`
	Language string  `json:"originalLanguage"`
	Year     *int    `json:"releaseYear"`
	Poster   *string `json:"posterPath"`
}

func (m tmdbMovie) valid() bool {
	return m.Original != nil && m.Title != nil && m.Language != nil
}
func (m tmdbMovie) candidate() candidate {
	if !m.valid() {
		return candidate{}
	}
	var year *int
	if m.Release != nil && len(*m.Release) >= 5 && (*m.Release)[4] == '-' {
		if n, err := strconv.Atoi((*m.Release)[:4]); err == nil {
			year = &n
		}
	}
	return candidate{m.ID, *m.Original, *m.Title, *m.Language, year, m.Poster}
}

func tmdbNotConfigured() error {
	return &HTTPError{"TMDB_NOT_CONFIGURED", "Добавьте TMDB_API_TOKEN в настройки окружения.", 503}
}

func (m *metadata) get(ctx context.Context, path string, params url.Values, target any) error {
	params.Set("language", m.language)
	for retry := 0; retry < 2; retry++ {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.themoviedb.org/3/"+path+"?"+params.Encode(), nil)
		if err != nil {
			return err
		}
		request.Header.Set("Accept", "application/json")
		request.Header.Set("Authorization", "Bearer "+m.token)
		response, err := m.http.Do(request)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		if response.StatusCode == 200 {
			err = json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(target)
			response.Body.Close()
			if err == nil {
				return nil
			}
			continue
		}
		response.Body.Close()
		if response.StatusCode != 429 && response.StatusCode < 500 || retry == 1 {
			return &HTTPError{"TMDB_UNAVAILABLE", "TMDB отклонил запрос. Проверьте токен или повторите позже.", 502}
		}
	}
	return &HTTPError{"TMDB_UNAVAILABLE", "Не удалось получить ответ от TMDB.", 502}
}

func (m *metadata) candidates(ctx context.Context, query string, year int) ([]candidate, error) {
	params := url.Values{"query": {query}, "include_adult": {"false"}, "page": {"1"}}
	if year != 0 {
		params.Set("year", strconv.Itoa(year))
	}
	var result struct {
		Results []tmdbMovie `json:"results"`
	}
	if err := m.get(ctx, "search/movie", params, &result); err != nil {
		return nil, err
	}
	candidates := []candidate{}
	for _, movie := range result.Results {
		if movie.ID > 0 && movie.valid() {
			candidates = append(candidates, movie.candidate())
		}
		if len(candidates) == 10 {
			break
		}
	}
	return candidates, nil
}
func (m *metadata) details(ctx context.Context, id int64) (tmdbMovie, error) {
	var movie tmdbMovie
	if err := m.get(ctx, "movie/"+strconv.FormatInt(id, 10), make(url.Values), &movie); err != nil {
		return movie, err
	}
	if !movie.valid() || movie.ID != id {
		return movie, &HTTPError{"TMDB_RESPONSE_INVALID", "TMDB вернул неполные сведения о фильме.", 502}
	}
	if movie.Overview != nil && strings.TrimSpace(*movie.Overview) == "" {
		movie.Overview = nil
	}
	return movie, nil
}

// importMovie fetches verified metadata without creating or changing a card.
func (m *metadata) importMovie(ctx context.Context, id int64) (fileimports.Movie, error) {
	details, err := m.details(ctx, id)
	if err != nil {
		return fileimports.Movie{}, err
	}
	if details.IMDB != nil && strings.TrimSpace(*details.IMDB) == "" {
		details.IMDB = nil
	}
	candidate := details.candidate()
	year := 0
	if candidate.Year != nil {
		year = *candidate.Year
	}
	return fileimports.Movie{OriginalTitle: candidate.Original, ReleaseYear: year, TMDBID: &details.ID, IMDbID: details.IMDB, LocalizedTitle: details.Title, OriginalLanguage: details.Language, Overview: details.Overview, PosterPath: details.Poster, BackdropPath: details.Backdrop, RuntimeMinutes: details.Runtime, VoteAverage: details.Vote}, nil
}

type metadataRecord struct {
	title, status string
	year          int
	locked        bool
	payload       json.RawMessage
}

func (m *metadata) movie(id int64) (metadataRecord, error) {
	var movie metadataRecord
	var payload string
	err := m.db.QueryRow(`SELECT original_title,release_year,metadata_match_status,metadata_match_locked,
		json_object('id',id,'originalTitle',original_title,'releaseYear',release_year,'tmdbId',tmdb_id,'imdbId',imdb_id,
			'localizedTitle',localized_title,'originalLanguage',original_language,'overview',overview,'posterPath',poster_path,
			'backdropPath',backdrop_path,'runtimeMinutes',runtime_minutes,'voteAverage',vote_average,
			'metadataMatchLocked',json(CASE WHEN metadata_match_locked!=0 THEN 'true' ELSE 'false' END),
			'metadataMatchStatus',metadata_match_status,'metadataError',metadata_error,
			'metadataCheckedAt',strftime('%Y-%m-%dT%H:%M:%fZ',metadata_checked_at/1000.0,'unixepoch'))
		FROM movies WHERE id=?`, id).Scan(&movie.title, &movie.year, &movie.status, &movie.locked, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return movie, &HTTPError{"MOVIE_NOT_FOUND", "Фильм не найден.", 404}
	}
	movie.payload = json.RawMessage(payload)
	return movie, err
}
func (m *metadata) fileMovie(fileID int64) (int64, string, error) {
	var id int64
	var status string
	err := m.db.QueryRow(`SELECT m.id,m.metadata_match_status FROM movies m JOIN media_files f ON f.movie_id=m.id
		WHERE f.id=? AND f.trashed_at IS NULL`, fileID).Scan(&id, &status)
	return id, status, err
}
func (m *metadata) status(id int64, status string, message any) error {
	now := time.Now().UnixMilli()
	_, err := m.db.Exec("UPDATE movies SET metadata_match_status=?, metadata_checked_at=?, metadata_error=?, updated_at=? WHERE id=?", status, now, message, now, id)
	return err
}

func normalizeTitle(value string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(norm.NFKD.String(value)), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}), " ")
}

func (m *metadata) search(ctx context.Context, id int64, manual bool) (any, error) {
	movie, err := m.movie(id)
	if err != nil {
		return nil, err
	}
	if movie.locked && !manual {
		return object{"candidates": []candidate{}, "movie": movie.payload, "status": movie.status}, nil
	}
	if err = m.status(id, "searching", nil); err != nil {
		return nil, err
	}
	candidates, err := m.candidates(ctx, movie.title, movie.year)
	if err == nil {
		title := normalizeTitle(movie.title)
		var exact []int64
		for _, candidate := range candidates {
			if candidate.Year != nil && *candidate.Year == movie.year &&
				(normalizeTitle(candidate.Original) == title || normalizeTitle(candidate.Title) == title) {
				exact = append(exact, candidate.ID)
			}
		}
		if len(exact) == 1 {
			var matched json.RawMessage
			matched, err = m.selectMovie(ctx, id, exact[0], manual)
			if err == nil {
				return object{"candidates": candidates, "movie": matched, "status": "matched"}, nil
			}
		} else {
			status := "needs_review"
			if len(candidates) == 0 {
				status = "not_found"
			}
			if err = m.status(id, status, nil); err != nil {
				return nil, err
			}
			movie, err = m.movie(id)
			return object{"candidates": candidates, "movie": movie.payload, "status": status}, err
		}
	}
	_ = m.status(id, "error", "Не удалось выполнить поиск в TMDB.")
	return nil, err
}

func (m *metadata) selectMovie(ctx context.Context, id, external int64, locked bool) (json.RawMessage, error) {
	if _, err := m.movie(id); err != nil {
		return nil, err
	}
	details, err := m.details(ctx, external)
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	_, err = m.db.Exec(`UPDATE movies SET backdrop_path=?, imdb_id=?, localized_title=?,
		metadata_match_status='matched',metadata_match_locked=?,metadata_checked_at=?,metadata_error=NULL,
		original_language=?, overview=?, poster_path=?, runtime_minutes=?, tmdb_id=?,updated_at=?,vote_average=? WHERE id=?`,
		details.Backdrop, details.IMDB, details.Title, locked, now, details.Language, details.Overview, details.Poster, details.Runtime, external, now, details.Vote, id)
	if err != nil {
		return nil, &HTTPError{"MOVIE_CONFLICT", "Этот TMDB или IMDb ID уже связан с другим фильмом.", 409}
	}
	movie, err := m.movie(id)
	return movie.payload, err
}

func (m *metadata) matchPending(ctx context.Context) {
	rows, err := m.db.Query(`SELECT id,tmdb_id,metadata_match_locked FROM movies WHERE
		(metadata_match_status='not_requested' AND metadata_match_locked=0) OR (tmdb_id IS NOT NULL AND poster_path IS NULL) ORDER BY id`)
	if err != nil {
		return
	}
	type pending struct {
		id       int64
		external sql.NullInt64
		locked   bool
	}
	var list []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.external, &p.locked); err == nil {
			list = append(list, p)
		}
	}
	rows.Close()
	for _, p := range list {
		if ctx.Err() != nil {
			return
		}
		if p.external.Valid {
			_, err = m.selectMovie(ctx, p.id, p.external.Int64, p.locked)
		} else {
			_, err = m.search(ctx, p.id, false)
		}
		if err != nil {
			_ = m.status(p.id, "error", "Не удалось обновить метаданные из TMDB.")
		}
	}
}
