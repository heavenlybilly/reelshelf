import { Type, type Static } from '@sinclair/typebox';
import { Value } from '@sinclair/typebox/value';
import { DownloadedFileCompletenessSchema } from './downloaded-files.js';

export const TorrentTaskSchema = Type.Object({
  id: Type.Integer({
    minimum: 1,
  }),
  infoHash: Type.String(),
  name: Type.String(),
  downloadDir: Type.String(),
  comment: Type.String({
    maxLength: 500,
  }),
  autoRemoveAfterComplete: Type.Boolean(),
  technicalState: Type.Union([
    Type.Literal('downloading'),
    Type.Literal('queued'),
    Type.Literal('verifying'),
    Type.Literal('seeding'),
    Type.Literal('stopped'),
    Type.Literal('error'),
    Type.Literal('unknown'),
  ]),
  operationState: Type.Union([
    Type.Literal('active'),
    Type.Literal('pending_add'),
    Type.Literal('removal_pending'),
    Type.Literal('removed'),
    Type.Literal('reconcile_required'),
  ]),
  revision: Type.Integer({
    minimum: 1,
  }),
  errorMessage: Type.String(),
  downloadSpeedBytes: Type.Integer({
    minimum: 0,
  }),
  uploadSpeedBytes: Type.Integer({
    minimum: 0,
  }),
  totalSizeBytes: Type.Integer({
    minimum: 0,
  }),
  downloadedBytes: Type.Integer({
    minimum: 0,
  }),
});
export const TorrentTasksSchema = Type.Object({
  tasks: Type.Array(TorrentTaskSchema),
  configured: Type.Boolean(),
});
export const TorrentTaskFileSchema = Type.Object({
  index: Type.Integer({
    minimum: 0,
  }),
  relativePath: Type.String(),
  sizeBytes: Type.Integer({
    minimum: 0,
  }),
  wanted: Type.Boolean(),
  downloadedBytes: Type.Integer({
    minimum: 0,
  }),
  completeness: DownloadedFileCompletenessSchema,
});
export const TorrentRemovalSchema = Type.Object({
  revision: Type.Integer({
    minimum: 1,
  }),
  mode: Type.Union([Type.Literal('keep_files'), Type.Literal('delete_files')]),
  token: Type.Optional(Type.String()),
});
export type TorrentTask = Static<typeof TorrentTaskSchema>;
export type TorrentTaskFile = Static<typeof TorrentTaskFileSchema>;
export type TorrentRemoval = Static<typeof TorrentRemovalSchema>;

export const TorrentRemovalPreviewSchema = Type.Object({
  files: Type.Array(
    Type.Object({
      relativePath: Type.String(),
      identity: Type.String(),
      sizeBytes: Type.Integer({
        minimum: 0,
      }),
      completeness: DownloadedFileCompletenessSchema,
    }),
  ),
  token: Type.String({
    minLength: 1,
  }),
  revision: Type.Integer({
    minimum: 1,
  }),
});
export type TorrentTasks = Static<typeof TorrentTasksSchema>;
export type TorrentRemovalPreview = Static<typeof TorrentRemovalPreviewSchema>;
const TorrentTaskFilesSchema = Type.Array(TorrentTaskFileSchema);
const TorrentAcceptedSchema = Type.Object({
  accepted: Type.Literal(true),
});
export function isTorrentTasks(value: unknown): value is TorrentTasks {
  return Value.Check(TorrentTasksSchema, value);
}
export function isTorrentTask(value: unknown): value is TorrentTask {
  return Value.Check(TorrentTaskSchema, value);
}
export function isTorrentTaskFiles(value: unknown): value is TorrentTaskFile[] {
  return Value.Check(TorrentTaskFilesSchema, value);
}
export function isTorrentRemovalPreview(
  value: unknown,
): value is TorrentRemovalPreview {
  return Value.Check(TorrentRemovalPreviewSchema, value);
}
export function isTorrentAccepted(value: unknown): value is { accepted: true } {
  return Value.Check(TorrentAcceptedSchema, value);
}
