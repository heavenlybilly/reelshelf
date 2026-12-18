import { Type, type Static } from '@sinclair/typebox';
import { Value } from '@sinclair/typebox/value';
import { TmdbCandidateSchema } from './library/metadata.js';

export const DownloadConnectionStatusSchema = Type.Union([
  Type.Literal('not_configured'),
  Type.Literal('connected'),
  Type.Literal('unavailable'),
]);
export type DownloadConnectionStatus = Static<
  typeof DownloadConnectionStatusSchema
>;

export const TorrentDownloadSchema = Type.Object({
  activityAt: Type.Union([Type.String(), Type.Null()]),
  addedAt: Type.Union([Type.String(), Type.Null()]),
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
  importError: Type.Union([Type.String(), Type.Null()]),
  importAttemptCount: Type.Integer({
    minimum: 0,
  }),
  importStatus: Type.Union([
    Type.Literal('downloading'),
    Type.Literal('ready'),
    Type.Literal('seeding'),
    Type.Literal('seeding_library'),
    Type.Literal('orphaned'),
    Type.Literal('importing'),
    Type.Literal('completed'),
    Type.Literal('error'),
    Type.Null(),
  ]),
  isStalled: Type.Boolean(),
  leftUntilDoneBytes: Type.Integer({
    minimum: 0,
  }),
  nextImportAttemptAt: Type.Union([Type.String(), Type.Null()]),
  name: Type.String(),
  peersConnected: Type.Integer({
    minimum: 0,
  }),
  peersSendingToUs: Type.Integer({
    minimum: 0,
  }),
  progress: Type.Number({
    maximum: 1,
    minimum: 0,
  }),
  ratio: Type.Number({
    minimum: 0,
  }),
  queuePosition: Type.Integer({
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
  transmissionError: Type.String(),
  uploadSpeedBytes: Type.Integer({
    minimum: 0,
  }),
});
export type TorrentDownload = Static<typeof TorrentDownloadSchema>;

export const TorrentFileSchema = Type.Object({
  downloadedBytes: Type.Integer({
    minimum: 0,
  }),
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
    freeSpaceBytes: Type.Optional(
      Type.Union([
        Type.Integer({
          minimum: 0,
        }),
        Type.Null(),
      ]),
    ),
    message: Type.String(),
    staleSince: Type.Union([Type.String(), Type.Null()]),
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

export const TorrentPreviewFileSchema = Type.Object({
  index: Type.Integer({
    minimum: 0,
  }),
  isVideo: Type.Boolean(),
  name: Type.String(),
  sizeBytes: Type.Integer({
    minimum: 0,
  }),
});
export type TorrentPreviewFile = Static<typeof TorrentPreviewFileSchema>;

export const TorrentPreviewSchema = Type.Object({
  files: Type.Array(TorrentPreviewFileSchema),
  infoHash: Type.String({
    pattern: '^[a-f0-9]{40}$',
  }),
  name: Type.String(),
  suggestedFileIndex: Type.Union([
    Type.Integer({
      minimum: 0,
    }),
    Type.Null(),
  ]),
  totalSizeBytes: Type.Integer({
    minimum: 0,
  }),
});
export type TorrentPreview = Static<typeof TorrentPreviewSchema>;

export function isTorrentPreview(payload: unknown): payload is TorrentPreview {
  return Value.Check(TorrentPreviewSchema, payload);
}

export const DownloadMovieSearchQuerySchema = Type.Object({
  query: Type.String({
    maxLength: 200,
    minLength: 1,
  }),
  year: Type.Optional(
    Type.Integer({
      maximum: 3000,
      minimum: 1888,
    }),
  ),
});
export type DownloadMovieSearchQuery = Static<
  typeof DownloadMovieSearchQuerySchema
>;

export const DownloadMovieSearchResultSchema = Type.Object({
  candidates: Type.Array(TmdbCandidateSchema),
});
export type DownloadMovieSearchResult = Static<
  typeof DownloadMovieSearchResultSchema
>;

export function isDownloadMovieSearchResult(
  payload: unknown,
): payload is DownloadMovieSearchResult {
  return Value.Check(DownloadMovieSearchResultSchema, payload);
}

export const DownloadMovieTmdbParamsSchema = Type.Object({
  tmdbId: Type.Integer({
    minimum: 1,
  }),
});
export type DownloadMovieTmdbParams = Static<
  typeof DownloadMovieTmdbParamsSchema
>;

export const DownloadMovieTmdbResultSchema = Type.Object({
  candidate: TmdbCandidateSchema,
});
export type DownloadMovieTmdbResult = Static<
  typeof DownloadMovieTmdbResultSchema
>;

export function isDownloadMovieTmdbResult(
  payload: unknown,
): payload is DownloadMovieTmdbResult {
  return Value.Check(DownloadMovieTmdbResultSchema, payload);
}
