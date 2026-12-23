import { Type, type Static } from '@sinclair/typebox';
import { Value } from '@sinclair/typebox/value';

export const DownloadedFileAvailabilitySchema = Type.Union([
  Type.Literal('present'),
  Type.Literal('missing'),
  Type.Literal('storage_unavailable'),
  Type.Literal('trashed'),
]);
export type DownloadedFileAvailability = Static<
  typeof DownloadedFileAvailabilitySchema
>;

export const DownloadedFileCompletenessSchema = Type.Union([
  Type.Literal('confirmed_complete'),
  Type.Literal('known_partial'),
  Type.Literal('unverified'),
]);
export type DownloadedFileCompleteness = Static<
  typeof DownloadedFileCompletenessSchema
>;

export const DownloadedFileUsageSchema = Type.Union([
  Type.Literal('free'),
  Type.Literal('torrent_linked'),
  Type.Literal('unknown'),
  Type.Literal('operation_in_progress'),
  Type.Literal('recovery_required'),
]);
export type DownloadedFileUsage = Static<typeof DownloadedFileUsageSchema>;

export const DownloadedFileTypeSchema = Type.Union([
  Type.Literal('video'),
  Type.Literal('other'),
  Type.Literal('directory'),
]);
export type DownloadedFileType = Static<typeof DownloadedFileTypeSchema>;

export const LinkedTorrentSchema = Type.Object({
  taskId: Type.Union([
    Type.Integer({
      minimum: 1,
    }),
    Type.Null(),
  ]),
  infoHash: Type.String(),
  taskName: Type.Union([Type.String(), Type.Null()]),
  fileIndex: Type.Union([
    Type.Integer({
      minimum: 0,
    }),
    Type.Null(),
  ]),
  relativePath: Type.String(),
  linkKind: Type.Union([
    Type.Literal('path'),
    Type.Literal('hardlink'),
    Type.Literal('expected_path'),
  ]),
  confidence: Type.Union([
    Type.Literal('confirmed'),
    Type.Literal('expected'),
    Type.Literal('ambiguous'),
  ]),
  observedAt: Type.String(),
});
export type LinkedTorrent = Static<typeof LinkedTorrentSchema>;

export const DownloadedFileMovieHintSchema = Type.Object({
  title: Type.Union([Type.String(), Type.Null()]),
  year: Type.Union([Type.Integer(), Type.Null()]),
  tmdbId: Type.Union([
    Type.Integer({
      minimum: 1,
    }),
    Type.Null(),
  ]),
});
export type DownloadedFileMovieHint = Static<
  typeof DownloadedFileMovieHintSchema
>;

export const DownloadedFileSchema = Type.Object({
  id: Type.Integer({
    minimum: 1,
  }),
  relativePath: Type.String(),
  name: Type.String(),
  fileType: DownloadedFileTypeSchema,
  extension: Type.String(),
  sizeBytes: Type.Integer({
    minimum: 0,
  }),
  modifiedAt: Type.String(),
  comment: Type.Union([Type.String(), Type.Null()]),
  availability: DownloadedFileAvailabilitySchema,
  completeness: DownloadedFileCompletenessSchema,
  usage: DownloadedFileUsageSchema,
  operationsAvailable: Type.Boolean(),
  blockingReasons: Type.Array(Type.String()),
  linkedTorrents: Type.Array(LinkedTorrentSchema),
  movieHint: Type.Union([DownloadedFileMovieHintSchema, Type.Null()]),
  firstSeenAt: Type.String(),
  lastSeenAt: Type.String(),
  version: Type.Integer({
    minimum: 1,
  }),
});
export type DownloadedFile = Static<typeof DownloadedFileSchema>;

export const DownloadScanErrorSchema = Type.Object({
  relativePath: Type.String(),
  code: Type.String(),
  message: Type.String(),
});
export type DownloadScanError = Static<typeof DownloadScanErrorSchema>;

export const DownloadScanSchema = Type.Object({
  id: Type.Integer({
    minimum: 1,
  }),
  status: Type.Union([
    Type.Literal('running'),
    Type.Literal('completed'),
    Type.Literal('completed_with_errors'),
    Type.Literal('failed'),
  ]),
  trigger: Type.Union([Type.Literal('manual'), Type.Literal('scheduled')]),
  startedAt: Type.String(),
  completedAt: Type.Union([Type.String(), Type.Null()]),
  discoveredFiles: Type.Integer({
    minimum: 0,
  }),
  addedFiles: Type.Integer({
    minimum: 0,
  }),
  changedFiles: Type.Integer({
    minimum: 0,
  }),
  missingFiles: Type.Integer({
    minimum: 0,
  }),
  errorCount: Type.Integer({
    minimum: 0,
  }),
  errorMessage: Type.Union([Type.String(), Type.Null()]),
  errors: Type.Array(DownloadScanErrorSchema),
});
export type DownloadScan = Static<typeof DownloadScanSchema>;

export const DownloadedFilesSortSchema = Type.Union([
  Type.Literal('name'),
  Type.Literal('name_desc'),
  Type.Literal('size_asc'),
  Type.Literal('size_desc'),
  Type.Literal('modified_asc'),
  Type.Literal('modified_desc'),
]);
export type DownloadedFilesSort = Static<typeof DownloadedFilesSortSchema>;

export const DownloadedFilesListQuerySchema = Type.Object({
  query: Type.Optional(
    Type.String({
      maxLength: 200,
    }),
  ),
  fileType: Type.Optional(DownloadedFileTypeSchema),
  completeness: Type.Optional(DownloadedFileCompletenessSchema),
  sort: Type.Optional(DownloadedFilesSortSchema),
  limit: Type.Optional(
    Type.Integer({
      maximum: 500,
      minimum: 1,
    }),
  ),
  offset: Type.Optional(
    Type.Integer({
      minimum: 0,
    }),
  ),
});
export type DownloadedFilesListQuery = Static<
  typeof DownloadedFilesListQuerySchema
>;

export const DownloadedFilesStateSchema = Type.Object({
  files: Type.Array(DownloadedFileSchema),
  downloadsConfigured: Type.Boolean(),
  scan: Type.Union([DownloadScanSchema, Type.Null()]),
  limit: Type.Integer({
    maximum: 500,
    minimum: 1,
  }),
  offset: Type.Integer({
    minimum: 0,
  }),
  total: Type.Integer({
    minimum: 0,
  }),
  hasMore: Type.Boolean(),
});
export type DownloadedFilesState = Static<typeof DownloadedFilesStateSchema>;

export const DownloadedFilesScanStartedSchema = Type.Object({
  accepted: Type.Literal(true),
  scanId: Type.Integer({
    minimum: 1,
  }),
});
export type DownloadedFilesScanStarted = Static<
  typeof DownloadedFilesScanStartedSchema
>;

export const DownloadedFileOperationSchema = Type.Union([
  Type.Literal('rename'),
  Type.Literal('trash'),
  Type.Literal('restore'),
  Type.Literal('delete'),
]);
export type DownloadedFileOperation = Static<
  typeof DownloadedFileOperationSchema
>;

export const DownloadedFileOperationPreviewSchema = Type.Object({
  id: Type.Integer({
    minimum: 1,
  }),
  operation: DownloadedFileOperationSchema,
  sourcePath: Type.String(),
  targetPath: Type.Union([Type.String(), Type.Null()]),
  expectedVersion: Type.Integer({
    minimum: 1,
  }),
  fileIdentity: Type.String(),
  rootIdentity: Type.String(),
});
export type DownloadedFileOperationPreview = Static<
  typeof DownloadedFileOperationPreviewSchema
>;

export const DownloadedFileOperationConfirmationSchema = Type.Object({
  expectedVersion: Type.Integer({
    minimum: 1,
  }),
  fileIdentity: Type.String({
    minLength: 1,
  }),
  rootIdentity: Type.String({
    minLength: 1,
  }),
});
export type DownloadedFileOperationConfirmation = Static<
  typeof DownloadedFileOperationConfirmationSchema
>;

export const DownloadedFileRenameInputSchema = Type.Object({
  name: Type.String({
    maxLength: 255,
    minLength: 1,
  }),
  expectedVersion: Type.Integer({
    minimum: 1,
  }),
  fileIdentity: Type.String({
    minLength: 1,
  }),
  rootIdentity: Type.String({
    minLength: 1,
  }),
});
export type DownloadedFileRenameInput = Static<
  typeof DownloadedFileRenameInputSchema
>;

export const DownloadedFileTrashEntrySchema = Type.Object({
  id: Type.Integer({
    minimum: 1,
  }),
  originalRelativePath: Type.String(),
  trashRelativePath: Type.String(),
  name: Type.String(),
  fileType: DownloadedFileTypeSchema,
  extension: Type.String(),
  sizeBytes: Type.Integer({
    minimum: 0,
  }),
  comment: Type.Union([Type.String(), Type.Null()]),
  completeness: DownloadedFileCompletenessSchema,
  availability: DownloadedFileAvailabilitySchema,
  trashedAt: Type.String(),
  version: Type.Integer({
    minimum: 1,
  }),
});
export type DownloadedFileTrashEntry = Static<
  typeof DownloadedFileTrashEntrySchema
>;

export const DownloadedFilesTrashSchema = Type.Object({
  files: Type.Array(DownloadedFileTrashEntrySchema),
});
export type DownloadedFilesTrash = Static<typeof DownloadedFilesTrashSchema>;

export const DownloadedFileDeletedSchema = Type.Object({
  deleted: Type.Literal(true),
  id: Type.Integer({
    minimum: 1,
  }),
});
export type DownloadedFileDeleted = Static<typeof DownloadedFileDeletedSchema>;

export function isDownloadedFilesState(
  payload: unknown,
): payload is DownloadedFilesState {
  return Value.Check(DownloadedFilesStateSchema, payload);
}

export function isDownloadedFile(payload: unknown): payload is DownloadedFile {
  return Value.Check(DownloadedFileSchema, payload);
}

export function isDownloadedFilesScanStarted(
  payload: unknown,
): payload is DownloadedFilesScanStarted {
  return Value.Check(DownloadedFilesScanStartedSchema, payload);
}

export function isDownloadedFileOperationPreview(
  payload: unknown,
): payload is DownloadedFileOperationPreview {
  return Value.Check(DownloadedFileOperationPreviewSchema, payload);
}

export function isDownloadedFilesTrash(
  payload: unknown,
): payload is DownloadedFilesTrash {
  return Value.Check(DownloadedFilesTrashSchema, payload);
}

export function isDownloadedFileDeleted(
  payload: unknown,
): payload is DownloadedFileDeleted {
  return Value.Check(DownloadedFileDeletedSchema, payload);
}
