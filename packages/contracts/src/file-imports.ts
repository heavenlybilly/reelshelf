import { Type, type Static } from '@sinclair/typebox';
import { Value } from '@sinclair/typebox/value';
import { DownloadedFileCompletenessSchema } from './downloaded-files.js';

const PositiveIdSchema = Type.Integer({
  minimum: 1,
});
const OptionalTitleSchema = Type.String({
  maxLength: 200,
});
const ReleaseYearSchema = Type.Integer({
  minimum: 1888,
  maximum: 3000,
});

export const ImportMovieSelectionSchema = Type.Union([
  Type.Object({
    mode: Type.Literal('existing'),
    movieId: PositiveIdSchema,
  }),
  Type.Object({
    mode: Type.Literal('manual'),
    originalTitle: Type.String({
      minLength: 1,
      maxLength: 200,
    }),
    releaseYear: ReleaseYearSchema,
    imdbId: Type.Optional(
      Type.String({
        pattern: '^tt[0-9]{7,10}$',
      }),
    ),
  }),
  Type.Object({
    mode: Type.Literal('tmdb'),
    tmdbId: PositiveIdSchema,
    originalTitle: Type.Optional(OptionalTitleSchema),
    releaseYear: Type.Optional(ReleaseYearSchema),
  }),
]);
export type ImportMovieSelection = Static<typeof ImportMovieSelectionSchema>;

export const ImportMovieSchema = Type.Object({
  id: Type.Union([PositiveIdSchema, Type.Null()]),
  originalTitle: Type.String(),
  releaseYear: Type.Integer(),
  tmdbId: Type.Union([PositiveIdSchema, Type.Null()]),
  imdbId: Type.Union([Type.String(), Type.Null()]),
  localizedTitle: Type.Union([Type.String(), Type.Null()]),
  originalLanguage: Type.Union([Type.String(), Type.Null()]),
  overview: Type.Union([Type.String(), Type.Null()]),
  posterPath: Type.Union([Type.String(), Type.Null()]),
  backdropPath: Type.Union([Type.String(), Type.Null()]),
  runtimeMinutes: Type.Union([Type.Integer(), Type.Null()]),
  voteAverage: Type.Union([Type.Number(), Type.Null()]),
  updatedAt: Type.Union([Type.Integer(), Type.Null()]),
});
export type ImportMovie = Static<typeof ImportMovieSchema>;

export const ImportSourceSchema = Type.Object({
  id: PositiveIdSchema,
  relativePath: Type.String(),
  sizeBytes: Type.Integer({
    minimum: 1,
  }),
  version: Type.Integer({
    minimum: 1,
  }),
  fileIdentity: Type.String(),
  rootIdentity: Type.String(),
  completeness: DownloadedFileCompletenessSchema,
  comment: Type.Union([Type.String(), Type.Null()]),
});
export const FileImportPreviewSchema = Type.Object({
  source: ImportSourceSchema,
  movie: ImportMovieSchema,
  movieAction: Type.Union([Type.Literal('create'), Type.Literal('link')]),
  selectedTmdb: Type.Union([ImportMovieSchema, Type.Null()]),
  targetPath: Type.String(),
  targetRootIdentity: Type.String(),
  requiresCompletenessConfirmation: Type.Boolean(),
  token: Type.String(),
});
export type FileImportPreview = Static<typeof FileImportPreviewSchema>;

export const ImportMoviesSchema = Type.Object({
  movies: Type.Array(ImportMovieSchema),
});
export type ImportMovies = Static<typeof ImportMoviesSchema>;

export function isFileImportPreview(
  value: unknown,
): value is FileImportPreview {
  return Value.Check(FileImportPreviewSchema, value);
}

export function isImportMovies(value: unknown): value is ImportMovies {
  return Value.Check(ImportMoviesSchema, value);
}

export const FileImportRequestSchema = Type.Object({
  selection: ImportMovieSelectionSchema,
  token: Type.String({
    minLength: 1,
  }),
  confirmCompleteness: Type.Boolean(),
});
export type FileImportRequest = Static<typeof FileImportRequestSchema>;

export const FileImportJobSchema = Type.Object({
  id: PositiveIdSchema,
  sourceId: Type.Union([PositiveIdSchema, Type.Null()]),
  targetPath: Type.String(),
  state: Type.Union([
    Type.Literal('queued'),
    Type.Literal('running'),
    Type.Literal('completed'),
    Type.Literal('error'),
    Type.Literal('partial'),
    Type.Literal('recovery_required'),
    Type.Literal('cancelled'),
  ]),
  phase: Type.String(),
  progressPercent: Type.Integer({
    minimum: 0,
    maximum: 100,
  }),
  attemptCount: Type.Integer({
    minimum: 0,
  }),
  errorMessage: Type.Union([Type.String(), Type.Null()]),
  operationHistoryId: Type.Integer(),
  createdAt: Type.Integer(),
  updatedAt: Type.Integer(),
  completedAt: Type.Union([Type.Integer(), Type.Null()]),
});
export type FileImportJob = Static<typeof FileImportJobSchema>;
export const FileImportJobsSchema = Type.Object({
  imports: Type.Array(FileImportJobSchema),
});
export type FileImportJobs = Static<typeof FileImportJobsSchema>;
export function isFileImportJob(value: unknown): value is FileImportJob {
  return Value.Check(FileImportJobSchema, value);
}
export function isFileImportJobs(value: unknown): value is FileImportJobs {
  return Value.Check(FileImportJobsSchema, value);
}

export const FileImportAttemptSchema = Type.Object({
  attempt: PositiveIdSchema,
  startedAt: Type.Integer(),
  completedAt: Type.Union([Type.Integer(), Type.Null()]),
  state: Type.Union([
    Type.Literal('running'),
    Type.Literal('completed'),
    Type.Literal('error'),
    Type.Literal('interrupted'),
  ]),
  errorMessage: Type.Union([Type.String(), Type.Null()]),
});
export const FileImportAttemptsSchema = Type.Object({
  attempts: Type.Array(FileImportAttemptSchema),
});
export type FileImportAttempts = Static<typeof FileImportAttemptsSchema>;

export function isFileImportAttempts(
  value: unknown,
): value is FileImportAttempts {
  return Value.Check(FileImportAttemptsSchema, value);
}
