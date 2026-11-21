import type Database from 'better-sqlite3';
import type {
  MetadataMatchStatus,
  Movie,
  TmdbCandidate,
  TmdbSearchResult,
} from '@reelshelf/contracts';
import { AppError } from './errors.js';

interface TmdbOptions {
  apiToken: string;
  language: string;
  timeoutMs: number;
}

interface TmdbSearchPayload {
  results?: unknown;
}

interface TmdbMovieDetails {
  backdropPath: string | null;
  imdbId: string | null;
  localizedTitle: string;
  originalLanguage: string;
  originalTitle: string;
  overview: string | null;
  posterPath: string | null;
  runtimeMinutes: number | null;
  voteAverage: number | null;
}

interface MovieRow {
  backdropPath: string | null;
  id: number;
  imdbId: string | null;
  localizedTitle: string | null;
  metadataCheckedAt: number | null;
  metadataError: string | null;
  metadataMatchLocked: number;
  metadataMatchStatus: MetadataMatchStatus;
  originalLanguage: string | null;
  originalTitle: string;
  overview: string | null;
  posterPath: string | null;
  releaseYear: number;
  runtimeMinutes: number | null;
  tmdbId: number | null;
  voteAverage: number | null;
}

function normalizeTitle(value: string): string {
  return value
    .normalize('NFKD')
    .toLocaleLowerCase('en-US')
    .replace(/[^\p{L}\p{N}]+/gu, ' ')
    .trim();
}

function parseYear(value: unknown): number | null {
  if (typeof value !== 'string') {
    return null;
  }

  const match = /^(\d{4})-/.exec(value);

  return match ? Number(match[1]) : null;
}

function parseCandidate(value: unknown): TmdbCandidate | null {
  if (typeof value !== 'object' || value === null) {
    return null;
  }

  const record = value as Record<string, unknown>;

  if (
    !Number.isInteger(record.id) ||
    typeof record.original_title !== 'string' ||
    typeof record.title !== 'string' ||
    typeof record.original_language !== 'string'
  ) {
    return null;
  }

  return {
    originalLanguage: record.original_language,
    tmdbId: record.id as number,
    originalTitle: record.original_title,
    posterPath:
      typeof record.poster_path === 'string' ? record.poster_path : null,
    title: record.title,
    releaseYear: parseYear(record.release_date),
  };
}

function parseMovieDetails(value: unknown): TmdbMovieDetails {
  if (typeof value !== 'object' || value === null) {
    throw new AppError(
      'TMDB_RESPONSE_INVALID',
      'TMDB вернул неизвестный формат фильма.',
      502,
    );
  }

  const record = value as Record<string, unknown>;

  if (
    typeof record.original_title !== 'string' ||
    typeof record.title !== 'string' ||
    typeof record.original_language !== 'string'
  ) {
    throw new AppError(
      'TMDB_RESPONSE_INVALID',
      'TMDB вернул неполные сведения о фильме.',
      502,
    );
  }

  return {
    backdropPath:
      typeof record.backdrop_path === 'string' ? record.backdrop_path : null,
    imdbId: typeof record.imdb_id === 'string' ? record.imdb_id : null,
    localizedTitle: record.title,
    originalLanguage: record.original_language,
    originalTitle: record.original_title,
    overview:
      typeof record.overview === 'string' && record.overview.trim()
        ? record.overview
        : null,
    posterPath:
      typeof record.poster_path === 'string' ? record.poster_path : null,
    runtimeMinutes: Number.isInteger(record.runtime)
      ? (record.runtime as number)
      : null,
    voteAverage:
      typeof record.vote_average === 'number' ? record.vote_average : null,
  };
}

/**
 * Адаптер инкапсулирует протокол TMDB и никогда не передаёт токен браузеру.
 * Тайм-аут объединяется с сигналом остановки сервера. Повтор допускается
 * только для безопасных GET-запросов и временных ответов внешнего сервиса.
 */
export class TmdbClient {
  constructor(
    private readonly options: TmdbOptions,
    private readonly request: typeof fetch = fetch,
  ) {}

  async searchMovie(
    originalTitle: string,
    releaseYear: number,
    signal?: AbortSignal,
  ): Promise<TmdbCandidate[]> {
    const url = new URL('https://api.themoviedb.org/3/search/movie');
    url.searchParams.set('query', originalTitle);
    url.searchParams.set('year', String(releaseYear));
    url.searchParams.set('include_adult', 'false');
    url.searchParams.set('language', this.options.language);
    url.searchParams.set('page', '1');
    const payload = (await this.getJson(url, signal)) as TmdbSearchPayload;
    const results = Array.isArray(payload.results) ? payload.results : [];

    return results
      .map((result) => parseCandidate(result))
      .filter((candidate): candidate is TmdbCandidate => candidate !== null)
      .slice(0, 10);
  }

  async readMovie(
    tmdbId: number,
    signal?: AbortSignal,
  ): Promise<TmdbMovieDetails> {
    const url = new URL(`https://api.themoviedb.org/3/movie/${tmdbId}`);
    url.searchParams.set('language', this.options.language);
    const payload = await this.getJson(url, signal);

    return parseMovieDetails(payload);
  }

  private async getJson(url: URL, signal?: AbortSignal): Promise<unknown> {
    for (let attempt = 1; attempt <= 2; attempt += 1) {
      const timeoutSignal = AbortSignal.timeout(this.options.timeoutMs);
      const combinedSignal = signal
        ? AbortSignal.any([signal, timeoutSignal])
        : timeoutSignal;

      try {
        const response = await this.request(url, {
          headers: {
            accept: 'application/json',
            authorization: `Bearer ${this.options.apiToken}`,
          },
          method: 'GET',
          signal: combinedSignal,
        });

        if (response.ok) {
          return await response.json();
        }

        const temporary = response.status === 429 || response.status >= 500;

        if (temporary && attempt < 2) {
          continue;
        }

        throw new AppError(
          'TMDB_UNAVAILABLE',
          'TMDB отклонил запрос. Проверьте токен или повторите позже.',
          502,
        );
      } catch (error) {
        if (error instanceof AppError) {
          throw error;
        }

        if (signal?.aborted) {
          throw error;
        }

        if (attempt === 2) {
          throw new AppError(
            'TMDB_UNAVAILABLE',
            'Не удалось получить ответ от TMDB.',
            502,
          );
        }
      }
    }

    throw new AppError('TMDB_UNAVAILABLE', 'TMDB недоступен.', 502);
  }
}

/**
 * Сервис хранит только идентификаторы и состояние сопоставления. Кандидаты
 * возвращаются интерфейсу, но не превращаются в подробные метаданные фильма.
 * Автоматически выбирается только единственное точное совпадение названия и
 * года; ручной выбор блокирует последующую автоматическую замену.
 */
export class MovieMetadataMatcher {
  constructor(
    private readonly sqlite: Database.Database,
    private readonly client: TmdbClient,
  ) {}

  async search(
    movieId: number,
    signal?: AbortSignal,
    manual: boolean = false,
  ): Promise<TmdbSearchResult> {
    const movie = this.requireMovie(movieId);

    if (movie.metadataMatchLocked && !manual) {
      return {
        candidates: [],
        movie,
        status: movie.metadataMatchStatus,
      };
    }

    this.updateStatus(movieId, 'searching', null);

    try {
      const candidates = await this.client.searchMovie(
        movie.originalTitle,
        movie.releaseYear,
        signal,
      );
      const exactCandidates = candidates.filter((candidate) => {
        const titleMatches =
          normalizeTitle(candidate.originalTitle) ===
            normalizeTitle(movie.originalTitle) ||
          normalizeTitle(candidate.title) ===
            normalizeTitle(movie.originalTitle);

        return titleMatches && candidate.releaseYear === movie.releaseYear;
      });

      if (exactCandidates.length === 1) {
        const matched = await this.select(
          movieId,
          exactCandidates[0]!.tmdbId,
          manual,
          signal,
        );

        return {
          candidates,
          movie: matched,
          status: 'matched',
        };
      }

      const status: MetadataMatchStatus =
        candidates.length === 0 ? 'not_found' : 'needs_review';
      this.updateStatus(movieId, status, null);

      return {
        candidates,
        movie: this.requireMovie(movieId),
        status,
      };
    } catch (error) {
      this.updateStatus(movieId, 'error', 'Не удалось выполнить поиск в TMDB.');
      throw error;
    }
  }

  async select(
    movieId: number,
    tmdbId: number,
    lock: boolean = true,
    signal?: AbortSignal,
  ): Promise<Movie> {
    this.requireMovie(movieId);
    const details = await this.client.readMovie(tmdbId, signal);
    const now = Date.now();

    try {
      this.sqlite
        .prepare(
          `
          UPDATE movies
          SET backdrop_path = ?, imdb_id = ?, localized_title = ?,
            metadata_match_status = 'matched', metadata_match_locked = ?,
            metadata_checked_at = ?, metadata_error = NULL,
            original_language = ?, overview = ?, poster_path = ?,
            runtime_minutes = ?, tmdb_id = ?, updated_at = ?, vote_average = ?
          WHERE id = ?
        `,
        )
        .run(
          details.backdropPath,
          details.imdbId,
          details.localizedTitle,
          lock ? 1 : 0,
          now,
          details.originalLanguage,
          details.overview,
          details.posterPath,
          details.runtimeMinutes,
          tmdbId,
          now,
          details.voteAverage,
          movieId,
        );
    } catch {
      throw new AppError(
        'MOVIE_CONFLICT',
        'Этот TMDB или IMDb ID уже связан с другим фильмом.',
        409,
      );
    }

    return this.requireMovie(movieId);
  }

  async matchPending(signal?: AbortSignal): Promise<void> {
    const rows = this.sqlite
      .prepare(
        `
        SELECT id, tmdb_id AS tmdbId, metadata_match_locked AS locked
        FROM movies
        WHERE (metadata_match_status = 'not_requested'
            AND metadata_match_locked = 0)
          OR (tmdb_id IS NOT NULL AND poster_path IS NULL)
        ORDER BY id
      `,
      )
      .all() as { id: number; locked: number; tmdbId: number | null }[];

    for (const row of rows) {
      if (signal?.aborted) {
        return;
      }

      try {
        /*
         * Фильмы, сопоставленные до появления расширенных метаданных, уже
         * имеют TMDB ID. Повторный поиск по названию для них не нужен:
         * обновляем карточку напрямую и сохраняем ручную блокировку выбора.
         */
        if (row.tmdbId !== null) {
          await this.select(row.id, row.tmdbId, Boolean(row.locked), signal);
        } else {
          await this.search(row.id, signal, false);
        }
      } catch {
        /*
         * Один недоступный ответ TMDB не должен останавливать заполнение
         * остальных карточек. Ошибку сохраняем на конкретном фильме, чтобы
         * интерфейс не показывал устаревшее состояние успешного обновления.
         */
        this.updateStatus(
          row.id,
          'error',
          'Не удалось обновить метаданные из TMDB.',
        );
      }
    }
  }

  readMovie(movieId: number): Movie {
    return this.requireMovie(movieId);
  }

  private requireMovie(movieId: number): Movie {
    const row = this.sqlite
      .prepare(
        `
        SELECT id, original_title AS originalTitle,
          release_year AS releaseYear, backdrop_path AS backdropPath,
          imdb_id AS imdbId, localized_title AS localizedTitle,
          metadata_match_status AS metadataMatchStatus,
          metadata_match_locked AS metadataMatchLocked,
          metadata_checked_at AS metadataCheckedAt,
          metadata_error AS metadataError,
          original_language AS originalLanguage, overview,
          poster_path AS posterPath, runtime_minutes AS runtimeMinutes,
          tmdb_id AS tmdbId, vote_average AS voteAverage
        FROM movies WHERE id = ?
      `,
      )
      .get(movieId) as MovieRow | undefined;

    if (!row) {
      throw new AppError('MOVIE_NOT_FOUND', 'Фильм не найден.', 404);
    }

    return {
      backdropPath: row.backdropPath,
      id: row.id,
      imdbId: row.imdbId,
      localizedTitle: row.localizedTitle,
      metadataCheckedAt:
        row.metadataCheckedAt === null
          ? null
          : new Date(row.metadataCheckedAt).toISOString(),
      metadataError: row.metadataError,
      metadataMatchLocked: Boolean(row.metadataMatchLocked),
      metadataMatchStatus: row.metadataMatchStatus,
      originalLanguage: row.originalLanguage,
      originalTitle: row.originalTitle,
      overview: row.overview,
      posterPath: row.posterPath,
      releaseYear: row.releaseYear,
      runtimeMinutes: row.runtimeMinutes,
      tmdbId: row.tmdbId,
      voteAverage: row.voteAverage,
    };
  }

  private updateStatus(
    movieId: number,
    status: MetadataMatchStatus,
    error: string | null,
  ): void {
    this.sqlite
      .prepare(
        `
        UPDATE movies
        SET metadata_match_status = ?, metadata_checked_at = ?,
          metadata_error = ?, updated_at = ?
        WHERE id = ?
      `,
      )
      .run(status, Date.now(), error, Date.now(), movieId);
  }
}
