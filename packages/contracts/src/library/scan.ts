import { Type, type Static } from '@sinclair/typebox';
import { Value } from '@sinclair/typebox/value';

import { MediaFileSchema } from './media-file.js';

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
