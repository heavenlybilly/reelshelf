import { Type, type Static } from '@sinclair/typebox';
import { Value } from '@sinclair/typebox/value';

export const HealthSchema = Type.Object({
  status: Type.Literal('ok'),
  service: Type.Literal('reelshelf'),
  database: Type.Literal('ok'),
});
export type Health = Static<typeof HealthSchema>;

/** Проверяет внешние данные по общей схеме состояния сервиса. */
export function isHealth(payload: unknown): payload is Health {
  return Value.Check(HealthSchema, payload);
}

export const ApiErrorSchema = Type.Object({
  error: Type.Object({
    code: Type.String(),
    message: Type.String(),
    requestId: Type.String(),
  }),
});

export const MediaCheckSchema = Type.Object({
  status: Type.Union([Type.Literal('ok'), Type.Literal('error')]),
  code: Type.String(),
  message: Type.String(),
});
export type MediaCheck = Static<typeof MediaCheckSchema>;

export const ReadinessSchema = Type.Object({
  status: Type.Union([Type.Literal('ready'), Type.Literal('not_ready')]),
  database: Type.Union([Type.Literal('ok'), Type.Literal('error')]),
  media: MediaCheckSchema,
  shuttingDown: Type.Boolean(),
});
export type Readiness = Static<typeof ReadinessSchema>;

export function isReadiness(payload: unknown): payload is Readiness {
  return Value.Check(ReadinessSchema, payload);
}

export const SettingsSchema = Type.Object({
  mediaPath: Type.Union([Type.String(), Type.Null()]),
  schemaVersion: Type.Literal(1),
  revision: Type.Integer({
    minimum: 1,
  }),
  scanIntervalSeconds: Type.Integer({
    minimum: 0,
    maximum: 86400,
  }),
});
export type Settings = Static<typeof SettingsSchema>;

export function isSettings(payload: unknown): payload is Settings {
  return Value.Check(SettingsSchema, payload);
}

export const MediaPathInputSchema = Type.Object({
  mediaPath: Type.String({
    maxLength: 4096,
    minLength: 1,
  }),
  revision: Type.Integer({
    minimum: 1,
  }),
});
export type MediaPathInput = Static<typeof MediaPathInputSchema>;

export const LivenessSchema = Type.Object({
  status: Type.Literal('alive'),
});

export const AuthUserSchema = Type.Object({
  id: Type.Integer(),
  username: Type.String(),
});
export type AuthUser = Static<typeof AuthUserSchema>;

export const AuthStateSchema = Type.Object({
  authenticated: Type.Boolean(),
  setupRequired: Type.Boolean(),
  csrfToken: Type.Optional(Type.String()),
  user: Type.Optional(AuthUserSchema),
});
export type AuthState = Static<typeof AuthStateSchema>;

export const AuthCredentialsSchema = Type.Object({
  username: Type.String({
    minLength: 3,
    maxLength: 64,
    pattern: '^[a-zA-Z0-9._-]+$',
  }),
  password: Type.String({
    minLength: 12,
    maxLength: 256,
  }),
});
export type AuthCredentials = Static<typeof AuthCredentialsSchema>;

export const AuthSetupSchema = Type.Intersect([
  AuthCredentialsSchema,
  Type.Object({
    setupToken: Type.String({
      minLength: 24,
      maxLength: 512,
    }),
  }),
]);
export type AuthSetup = Static<typeof AuthSetupSchema>;

export function isAuthState(payload: unknown): payload is AuthState {
  return Value.Check(AuthStateSchema, payload);
}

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

export const MediaStructureStatusSchema = Type.Union([
  Type.Literal('valid'),
  Type.Literal('invalid'),
  Type.Literal('unmatched'),
]);
export type MediaStructureStatus = Static<typeof MediaStructureStatusSchema>;

export const MediaFileSchema = Type.Object({
  id: Type.Integer(),
  relativePath: Type.String(),
  displayName: Type.String(),
  originalFileName: Type.String(),
  extension: Type.String(),
  structureStatus: MediaStructureStatusSchema,
  movie: Type.Union([MovieSchema, Type.Null()]),
  sizeBytes: Type.Integer({
    minimum: 0,
  }),
  modifiedAt: Type.String(),
});
export type MediaFile = Static<typeof MediaFileSchema>;

export function isMediaFile(payload: unknown): payload is MediaFile {
  return Value.Check(MediaFileSchema, payload);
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

export const MovieParamsSchema = Type.Object({
  movieId: Type.Integer({
    minimum: 1,
  }),
});
export type MovieParams = Static<typeof MovieParamsSchema>;

export const MediaFileParamsSchema = Type.Object({
  fileId: Type.Integer({
    minimum: 1,
  }),
});
export type MediaFileParams = Static<typeof MediaFileParamsSchema>;

export const FileRenameInputSchema = Type.Object({
  originalTitle: Type.String({
    minLength: 1,
    maxLength: 200,
    pattern: '^[^/\\\\\\u0000-\\u001F\\u007F]+$',
  }),
  releaseYear: Type.Integer({
    minimum: 1888,
    maximum: 3000,
  }),
});
export type FileRenameInput = Static<typeof FileRenameInputSchema>;

export const FileRenamePreviewSchema = Type.Object({
  conflict: Type.Boolean(),
  currentPath: Type.String(),
  targetPath: Type.String(),
});
export type FileRenamePreview = Static<typeof FileRenamePreviewSchema>;

export function isFileRenamePreview(
  payload: unknown,
): payload is FileRenamePreview {
  return Value.Check(FileRenamePreviewSchema, payload);
}

export const TrashedMediaFileSchema = Type.Object({
  displayName: Type.String(),
  id: Type.Integer(),
  originalRelativePath: Type.String(),
  sizeBytes: Type.Integer({
    minimum: 0,
  }),
  trashedAt: Type.String(),
});
export type TrashedMediaFile = Static<typeof TrashedMediaFileSchema>;

export const TrashStateSchema = Type.Object({
  files: Type.Array(TrashedMediaFileSchema),
});
export type TrashState = Static<typeof TrashStateSchema>;

export function isTrashState(payload: unknown): payload is TrashState {
  return Value.Check(TrashStateSchema, payload);
}

export const DeleteResultSchema = Type.Object({
  deleted: Type.Literal(true),
});

export const DownloadConnectionStatusSchema = Type.Union([
  Type.Literal('not_configured'),
  Type.Literal('connected'),
  Type.Literal('unavailable'),
]);
export type DownloadConnectionStatus = Static<
  typeof DownloadConnectionStatusSchema
>;

export const TorrentDownloadSchema = Type.Object({
  category: Type.String(),
  downloadSpeedBytes: Type.Integer({
    minimum: 0,
  }),
  downloadedBytes: Type.Integer({
    minimum: 0,
  }),
  etaSeconds: Type.Integer({
    minimum: 0,
  }),
  hash: Type.String(),
  name: Type.String(),
  peersConnected: Type.Integer({
    minimum: 0,
  }),
  progress: Type.Number({
    maximum: 1,
    minimum: 0,
  }),
  ratio: Type.Number({
    minimum: 0,
  }),
  savePath: Type.String(),
  seedsAvailable: Type.Integer({
    minimum: 0,
  }),
  sizeBytes: Type.Integer({
    minimum: 0,
  }),
  state: Type.String(),
  uploadSpeedBytes: Type.Integer({
    minimum: 0,
  }),
});
export type TorrentDownload = Static<typeof TorrentDownloadSchema>;

export const TorrentFileSchema = Type.Object({
  index: Type.Integer({
    minimum: 0,
  }),
  name: Type.String(),
  priority: Type.Integer({
    minimum: 0,
  }),
  progress: Type.Number({
    minimum: 0,
    maximum: 1,
  }),
  sizeBytes: Type.Integer({
    minimum: 0,
  }),
});
export type TorrentFile = Static<typeof TorrentFileSchema>;

export const TorrentFilesSchema = Type.Array(TorrentFileSchema);

export const DownloadsStateSchema = Type.Object({
  connection: Type.Object({
    message: Type.String(),
    status: DownloadConnectionStatusSchema,
    version: Type.Union([Type.String(), Type.Null()]),
  }),
  torrents: Type.Array(TorrentDownloadSchema),
});
export type DownloadsState = Static<typeof DownloadsStateSchema>;

export function isDownloadsState(payload: unknown): payload is DownloadsState {
  return Value.Check(DownloadsStateSchema, payload);
}

export const TorrentParamsSchema = Type.Object({
  hash: Type.String({
    pattern: '^[a-fA-F0-9]{40}(?:[a-fA-F0-9]{24})?$',
  }),
});
export type TorrentParams = Static<typeof TorrentParamsSchema>;

export const TorrentActionResultSchema = Type.Object({
  accepted: Type.Literal(true),
});

export const TorrentAddResultSchema = Type.Object({
  hash: Type.String(),
  name: Type.String(),
});
export type TorrentAddResult = Static<typeof TorrentAddResultSchema>;

export const LibraryScanErrorSchema = Type.Object({
  relativePath: Type.String(),
  code: Type.String(),
  message: Type.String(),
});
export type LibraryScanError = Static<typeof LibraryScanErrorSchema>;

export const LibraryScanSchema = Type.Object({
  id: Type.Integer(),
  status: Type.Union([
    Type.Literal('running'),
    Type.Literal('completed'),
    Type.Literal('completed_with_errors'),
    Type.Literal('failed'),
  ]),
  trigger: Type.Union([Type.Literal('manual'), Type.Literal('scheduled')]),
  startedAt: Type.String(),
  completedAt: Type.Union([Type.String(), Type.Null()]),
  addedFiles: Type.Integer({
    minimum: 0,
  }),
  changedFiles: Type.Integer({
    minimum: 0,
  }),
  removedFiles: Type.Integer({
    minimum: 0,
  }),
  discoveredFiles: Type.Integer({
    minimum: 0,
  }),
  errorCount: Type.Integer({
    minimum: 0,
  }),
  errorMessage: Type.Union([Type.String(), Type.Null()]),
  errors: Type.Array(LibraryScanErrorSchema),
});
export type LibraryScan = Static<typeof LibraryScanSchema>;

export const LibraryStateSchema = Type.Object({
  files: Type.Array(MediaFileSchema),
  mediaConfigured: Type.Boolean(),
  scan: Type.Union([LibraryScanSchema, Type.Null()]),
  tmdbConfigured: Type.Boolean(),
});
export type LibraryState = Static<typeof LibraryStateSchema>;

export const LibraryScanStartedSchema = Type.Object({
  accepted: Type.Literal(true),
  scanId: Type.Integer(),
});
export type LibraryScanStarted = Static<typeof LibraryScanStartedSchema>;

export function isLibraryState(payload: unknown): payload is LibraryState {
  return Value.Check(LibraryStateSchema, payload);
}
