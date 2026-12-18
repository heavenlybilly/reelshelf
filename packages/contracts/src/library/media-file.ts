import { Type, type Static } from '@sinclair/typebox';
import { Value } from '@sinclair/typebox/value';

import { MovieSchema } from './movie.js';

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
