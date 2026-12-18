import { Type, type Static } from '@sinclair/typebox';
import { Value } from '@sinclair/typebox/value';

export const MetadataMatchStatusSchema = Type.Union([
  Type.Literal('not_requested'),
  Type.Literal('searching'),
  Type.Literal('matched'),
  Type.Literal('needs_review'),
  Type.Literal('not_found'),
  Type.Literal('error'),
]);
export type MetadataMatchStatus = Static<typeof MetadataMatchStatusSchema>;

export const MovieSchema = Type.Object({
  backdropPath: Type.Union([Type.String(), Type.Null()]),
  id: Type.Integer(),
  imdbId: Type.Union([Type.String(), Type.Null()]),
  localizedTitle: Type.Union([Type.String(), Type.Null()]),
  metadataCheckedAt: Type.Union([Type.String(), Type.Null()]),
  metadataError: Type.Union([Type.String(), Type.Null()]),
  metadataMatchLocked: Type.Boolean(),
  metadataMatchStatus: MetadataMatchStatusSchema,
  originalLanguage: Type.Union([Type.String(), Type.Null()]),
  originalTitle: Type.String(),
  overview: Type.Union([Type.String(), Type.Null()]),
  posterPath: Type.Union([Type.String(), Type.Null()]),
  releaseYear: Type.Integer(),
  runtimeMinutes: Type.Union([Type.Integer(), Type.Null()]),
  tmdbId: Type.Union([Type.Integer(), Type.Null()]),
  voteAverage: Type.Union([Type.Number(), Type.Null()]),
});
export type Movie = Static<typeof MovieSchema>;

export function isMovie(payload: unknown): payload is Movie {
  return Value.Check(MovieSchema, payload);
}

export const MovieInputSchema = Type.Object({
  originalTitle: Type.String({
    minLength: 1,
    maxLength: 200,
    pattern: '^[^/\\\\\\u0000-\\u001F\\u007F]+$',
  }),
  releaseYear: Type.Integer({
    minimum: 1888,
    maximum: 3000,
  }),
  tmdbId: Type.Optional(
    Type.Union([
      Type.Integer({
        minimum: 1,
      }),
      Type.Null(),
    ]),
  ),
  imdbId: Type.Optional(
    Type.Union([
      Type.String({
        pattern: '^tt[0-9]{7,10}$',
      }),
      Type.Null(),
    ]),
  ),
});
export type MovieInput = Static<typeof MovieInputSchema>;

export const MovieParamsSchema = Type.Object({
  movieId: Type.Integer({
    minimum: 1,
  }),
});
export type MovieParams = Static<typeof MovieParamsSchema>;
