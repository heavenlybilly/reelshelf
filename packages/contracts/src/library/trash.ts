import { Type, type Static } from '@sinclair/typebox';
import { Value } from '@sinclair/typebox/value';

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
