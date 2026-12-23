import { Type, type Static } from '@sinclair/typebox';
import { Value } from '@sinclair/typebox/value';
import { TmdbCandidateSchema } from './library/metadata.js';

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
