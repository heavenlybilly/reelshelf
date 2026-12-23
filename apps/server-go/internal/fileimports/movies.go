package fileimports

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"reelshelf/server/internal/library"
)

// MovieSelection is an explicit choice of an existing card, manual metadata,
// or a server-verified TMDB record. A TMDB title/year override is optional.
type MovieSelection struct {
	Mode          string  `json:"mode"`
	MovieID       *int64  `json:"movieId,omitempty"`
	OriginalTitle string  `json:"originalTitle,omitempty"`
	ReleaseYear   int     `json:"releaseYear,omitempty"`
	TMDBID        *int64  `json:"tmdbId,omitempty"`
	IMDbID        *string `json:"imdbId,omitempty"`
}

type Movie struct {
	ID               *int64   `json:"id"`
	OriginalTitle    string   `json:"originalTitle"`
	ReleaseYear      int      `json:"releaseYear"`
	TMDBID           *int64   `json:"tmdbId"`
	IMDbID           *string  `json:"imdbId"`
	LocalizedTitle   *string  `json:"localizedTitle"`
	OriginalLanguage *string  `json:"originalLanguage"`
	Overview         *string  `json:"overview"`
	PosterPath       *string  `json:"posterPath"`
	BackdropPath     *string  `json:"backdropPath"`
	RuntimeMinutes   *int     `json:"runtimeMinutes"`
	VoteAverage      *float64 `json:"voteAverage"`
	UpdatedAt        *int64   `json:"updatedAt"`
}

const movieColumns = `id, original_title, release_year, tmdb_id, imdb_id, localized_title, original_language, overview, poster_path, backdrop_path, runtime_minutes, vote_average, updated_at`

var imdbPattern = regexp.MustCompile(`^tt[0-9]{7,10}$`)

func scanMovie(row interface{ Scan(...any) error }) (Movie, error) {
	var movie Movie
	err := row.Scan(&movie.ID, &movie.OriginalTitle, &movie.ReleaseYear, &movie.TMDBID, &movie.IMDbID, &movie.LocalizedTitle, &movie.OriginalLanguage, &movie.Overview, &movie.PosterPath, &movie.BackdropPath, &movie.RuntimeMinutes, &movie.VoteAverage, &movie.UpdatedAt)
	return movie, err
}

func validateMovie(movie *Movie) error {
	input := library.MovieInput{Title: movie.OriginalTitle, Year: movie.ReleaseYear, TMDBID: movie.TMDBID, IMDbID: movie.IMDbID}
	if err := input.Normalize(); err != nil {
		return err
	}
	movie.OriginalTitle = input.Title
	if !utf8.ValidString(input.Title) || utf8.RuneCountInString(input.Title) > 200 || strings.ContainsAny(input.Title, "\u2028\u2029") || strings.HasPrefix(strings.ToLower(input.Title), ".reelshelf-") {
		return apiError("MOVIE_TITLE_INVALID", "Укажите допустимое оригинальное название фильма.", 400)
	}
	if movie.TMDBID != nil && *movie.TMDBID <= 0 {
		return apiError("TMDB_ID_INVALID", "Укажите корректный TMDB ID.", 400)
	}
	if movie.IMDbID != nil && !imdbPattern.MatchString(*movie.IMDbID) {
		return apiError("IMDB_ID_INVALID", "Укажите корректный IMDb ID.", 400)
	}
	return nil
}

func (s *Service) getMovie(ctx context.Context, id int64) (Movie, error) {
	if id <= 0 {
		return Movie{}, apiError("IMPORT_SELECTION_INVALID", "Выберите существующую карточку фильма.", 400)
	}
	movie, err := scanMovie(s.DB.QueryRowContext(ctx, "SELECT "+movieColumns+" FROM movies WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return Movie{}, apiError("MOVIE_NOT_FOUND", "Фильм не найден.", 404)
	}
	return movie, err
}

// candidateMovie fetches metadata before acquiring the filesystem gate. No
// card is created or modified by selection or by preview.
func (s *Service) candidateMovie(ctx context.Context, choice MovieSelection) (Movie, error) {
	switch choice.Mode {
	case "existing":
		if choice.MovieID == nil || choice.OriginalTitle != "" || choice.ReleaseYear != 0 || choice.TMDBID != nil || choice.IMDbID != nil {
			return Movie{}, apiError("IMPORT_SELECTION_INVALID", "Укажите только ID существующего фильма.", 400)
		}
		return Movie{}, nil
	case "manual":
		if choice.MovieID != nil || choice.TMDBID != nil {
			return Movie{}, apiError("IMPORT_SELECTION_INVALID", "Для ручного выбора укажите название и год.", 400)
		}
		movie := Movie{OriginalTitle: choice.OriginalTitle, ReleaseYear: choice.ReleaseYear, IMDbID: choice.IMDbID}
		if err := validateMovie(&movie); err != nil {
			return Movie{}, err
		}
		return movie, nil
	case "tmdb":
		if choice.MovieID != nil || choice.TMDBID == nil || *choice.TMDBID <= 0 || choice.IMDbID != nil {
			return Movie{}, apiError("IMPORT_SELECTION_INVALID", "Выберите фильм TMDB.", 400)
		}
		if s.TMDB == nil {
			return Movie{}, apiError("TMDB_NOT_CONFIGURED", "TMDB не настроен.", 503)
		}
		movie, err := s.TMDB(ctx, *choice.TMDBID)
		if err != nil {
			return Movie{}, err
		}
		if movie.TMDBID == nil || *movie.TMDBID != *choice.TMDBID || movie.ID != nil {
			return Movie{}, apiError("TMDB_RESPONSE_INVALID", "TMDB не подтвердил выбранный фильм.", 502)
		}
		if choice.OriginalTitle != "" {
			movie.OriginalTitle = choice.OriginalTitle
		}
		if choice.ReleaseYear != 0 {
			movie.ReleaseYear = choice.ReleaseYear
		}
		if err := validateMovie(&movie); err != nil {
			return Movie{}, err
		}
		return movie, nil
	default:
		return Movie{}, apiError("IMPORT_SELECTION_INVALID", "Выберите ручной ввод, TMDB или существующий фильм.", 400)
	}
}

func (s *Service) resolveMovie(ctx context.Context, choice MovieSelection, proposed Movie) (Movie, error) {
	if choice.Mode == "existing" {
		movie, err := s.getMovie(ctx, *choice.MovieID)
		if err != nil {
			return Movie{}, err
		}
		if err := validateMovie(&movie); err != nil {
			return Movie{}, err
		}
		return movie, nil
	}
	rows, err := s.DB.QueryContext(ctx, "SELECT "+movieColumns+` FROM movies WHERE release_year=? OR tmdb_id=? OR imdb_id=? ORDER BY id`, proposed.ReleaseYear, proposed.TMDBID, proposed.IMDbID)
	if err != nil {
		return Movie{}, err
	}
	defer rows.Close()
	var matches []Movie
	for rows.Next() {
		movie, err := scanMovie(rows)
		if err != nil {
			return Movie{}, err
		}
		titleMatches := movie.ReleaseYear == proposed.ReleaseYear && strings.EqualFold(movie.OriginalTitle, proposed.OriginalTitle)
		tmdbMatches := movie.TMDBID != nil && proposed.TMDBID != nil && *movie.TMDBID == *proposed.TMDBID
		imdbMatches := movie.IMDbID != nil && proposed.IMDbID != nil && *movie.IMDbID == *proposed.IMDbID
		if titleMatches || tmdbMatches || imdbMatches {
			matches = append(matches, movie)
		}
	}
	if err = rows.Err(); err != nil {
		return Movie{}, err
	}
	if len(matches) > 1 {
		return Movie{}, apiError("MOVIE_CONFLICT", "Название и внешние идентификаторы относятся к разным карточкам. Выберите существующий фильм явно.", 409)
	}
	if len(matches) == 0 {
		return proposed, nil
	}
	movie := matches[0]
	if proposed.TMDBID != nil && movie.TMDBID != nil && *proposed.TMDBID != *movie.TMDBID || proposed.IMDbID != nil && movie.IMDbID != nil && *proposed.IMDbID != *movie.IMDbID {
		return Movie{}, apiError("MOVIE_CONFLICT", "У существующей карточки другой внешний идентификатор. Выберите карточку явно.", 409)
	}
	// Preserve canonical naming and metadata of a card already in the library.
	if err := validateMovie(&movie); err != nil {
		return Movie{}, err
	}
	return movie, nil
}

func (s *Service) SearchMovies(ctx context.Context, query string, year int) ([]Movie, error) {
	query = strings.TrimSpace(query)
	if !utf8.ValidString(query) || utf8.RuneCountInString(query) > 200 || year != 0 && (year < 1888 || year > 3000) {
		return nil, apiError("IMPORT_SELECTION_INVALID", "Некорректные параметры поиска фильма.", 400)
	}
	search := strings.ToLower(query)
	sqlQuery := "SELECT " + movieColumns + ` FROM movies WHERE (?=0 OR release_year=?) ORDER BY original_title COLLATE NOCASE,release_year,id`
	if search == "" {
		sqlQuery += " LIMIT 50"
	}
	rows, err := s.DB.QueryContext(ctx, sqlQuery, year, year)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	movies := []Movie{}
	for rows.Next() {
		movie, err := scanMovie(rows)
		if err != nil {
			return nil, err
		}
		localized := ""
		if movie.LocalizedTitle != nil {
			localized = *movie.LocalizedTitle
		}
		if search != "" && !strings.Contains(strings.ToLower(movie.OriginalTitle), search) && !strings.Contains(strings.ToLower(localized), search) {
			continue
		}
		movies = append(movies, movie)
		if len(movies) == 50 {
			break
		}
	}
	return movies, rows.Err()
}
