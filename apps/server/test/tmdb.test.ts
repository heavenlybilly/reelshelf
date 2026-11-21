import { describe, expect, it, vi } from 'vitest';
import { openDatabase } from '../src/db/index.js';
import { MovieMetadataMatcher, TmdbClient } from '../src/tmdb.js';

function insertMovie(
  sqlite: ReturnType<typeof openDatabase>['sqlite'],
  originalTitle: string,
  releaseYear: number,
): number {
  const result = sqlite
    .prepare(
      `
      INSERT INTO movies
        (original_title, release_year, created_at, updated_at)
      VALUES (?, ?, ?, ?)
    `,
    )
    .run(originalTitle, releaseYear, Date.now(), Date.now());

  return Number(result.lastInsertRowid);
}

function createClient(request: typeof fetch): TmdbClient {
  return new TmdbClient(
    {
      apiToken: 'private-test-token',
      language: 'ru-RU',
      timeoutMs: 1000,
    },
    request,
  );
}

describe('TMDB metadata matching', () => {
  it('automatically saves one exact title and year match with IMDb ID', async () => {
    const connection = openDatabase(':memory:');
    const request = vi
      .fn<typeof fetch>()
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            results: [
              {
                id: 603,
                original_language: 'en',
                original_title: 'The Matrix',
                release_date: '1999-03-30',
                title: 'Матрица',
              },
            ],
          }),
          {
            status: 200,
          },
        ),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            backdrop_path: '/matrix-backdrop.jpg',
            imdb_id: 'tt0133093',
            original_language: 'en',
            original_title: 'The Matrix',
            overview: 'A computer hacker learns the truth.',
            poster_path: '/matrix.jpg',
            runtime: 136,
            title: 'Матрица',
            vote_average: 8.2,
          }),
          {
            status: 200,
          },
        ),
      );
    const matcher = new MovieMetadataMatcher(
      connection.sqlite,
      createClient(request),
    );

    try {
      const movieId = insertMovie(connection.sqlite, 'The Matrix', 1999);
      const result = await matcher.search(movieId);
      expect(result.status).toBe('matched');
      expect(result.movie).toMatchObject({
        localizedTitle: 'Матрица',
        imdbId: 'tt0133093',
        metadataMatchLocked: false,
        metadataMatchStatus: 'matched',
        posterPath: '/matrix.jpg',
        runtimeMinutes: 136,
        tmdbId: 603,
      });
      expect(request).toHaveBeenCalledTimes(2);
      const searchUrl = String(request.mock.calls[0]?.[0]);
      expect(searchUrl).toContain('/search/movie');
      expect(searchUrl).toContain('query=The+Matrix');
      expect(searchUrl).toContain('year=1999');
      const headers = request.mock.calls[0]?.[1]?.headers as Record<
        string,
        string
      >;
      expect(headers.authorization).toBe('Bearer private-test-token');
    } finally {
      connection.sqlite.close();
    }
  });

  it('keeps ambiguous candidates for review and locks a manual choice', async () => {
    const connection = openDatabase(':memory:');
    const request = vi
      .fn<typeof fetch>()
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            results: [
              {
                id: 10,
                original_language: 'en',
                original_title: 'Example',
                release_date: '2000-01-01',
                title: 'Example',
              },
              {
                id: 11,
                original_language: 'fr',
                original_title: 'Example',
                release_date: '2000-02-01',
                title: 'Example',
              },
            ],
          }),
          {
            status: 200,
          },
        ),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            backdrop_path: null,
            imdb_id: 'tt1234567',
            original_language: 'fr',
            original_title: 'Example',
            overview: '',
            poster_path: '/example.jpg',
            runtime: 95,
            title: 'Пример',
            vote_average: 7.1,
          }),
          {
            status: 200,
          },
        ),
      );
    const matcher = new MovieMetadataMatcher(
      connection.sqlite,
      createClient(request),
    );

    try {
      const movieId = insertMovie(connection.sqlite, 'Example', 2000);
      const result = await matcher.search(movieId);
      expect(result.status).toBe('needs_review');
      expect(result.candidates).toHaveLength(2);
      const selected = await matcher.select(movieId, 11);
      expect(selected).toMatchObject({
        localizedTitle: 'Пример',
        imdbId: 'tt1234567',
        metadataMatchLocked: true,
        metadataMatchStatus: 'matched',
        posterPath: '/example.jpg',
        tmdbId: 11,
      });
      const repeated = await matcher.search(movieId);
      expect(repeated.candidates).toEqual([]);
      expect(request).toHaveBeenCalledTimes(2);
    } finally {
      connection.sqlite.close();
    }
  });

  it('records an external service error without losing the movie', async () => {
    const connection = openDatabase(':memory:');
    const request = vi.fn<typeof fetch>().mockResolvedValue(
      new Response('{}', {
        status: 503,
      }),
    );
    const matcher = new MovieMetadataMatcher(
      connection.sqlite,
      createClient(request),
    );

    try {
      const movieId = insertMovie(connection.sqlite, 'Unavailable', 2020);
      await expect(matcher.search(movieId)).rejects.toMatchObject({
        code: 'TMDB_UNAVAILABLE',
      });
      expect(matcher.readMovie(movieId)).toMatchObject({
        metadataMatchStatus: 'error',
        originalTitle: 'Unavailable',
      });
      expect(request).toHaveBeenCalledTimes(2);
    } finally {
      connection.sqlite.close();
    }
  });
});
