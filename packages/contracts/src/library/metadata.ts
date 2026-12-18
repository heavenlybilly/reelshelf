import { Type, type Static } from '@sinclair/typebox';
import { Value } from '@sinclair/typebox/value';

import { MetadataMatchStatusSchema, MovieSchema } from './movie.js';

export const TmdbCandidateSchema = Type.Object({
  originalLanguage: Type.String(),
  tmdbId: Type.Integer(),
  originalTitle: Type.String(),
  posterPath: Type.Union([Type.String(), Type.Null()]),
  title: Type.String(),
  releaseYear: Type.Union([Type.Integer(), Type.Null()]),
});
export type TmdbCandidate = Static<typeof TmdbCandidateSchema>;

export const TmdbSearchResultSchema = Type.Object({
  status: MetadataMatchStatusSchema,
  candidates: Type.Array(TmdbCandidateSchema),
  movie: MovieSchema,
});
export type TmdbSearchResult = Static<typeof TmdbSearchResultSchema>;

export function isTmdbSearchResult(
  payload: unknown,
): payload is TmdbSearchResult {
  return Value.Check(TmdbSearchResultSchema, payload);
}

export const TmdbMatchInputSchema = Type.Object({
  tmdbId: Type.Integer({
    minimum: 1,
  }),
});
export type TmdbMatchInput = Static<typeof TmdbMatchInputSchema>;
