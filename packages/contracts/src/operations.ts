import { Type, type Static } from '@sinclair/typebox';
import { Value } from '@sinclair/typebox/value';

export const OperationHistoryItemSchema = Type.Object({
  completedAt: Type.Union([Type.String(), Type.Null()]),
  createdAt: Type.String(),
  errorMessage: Type.Union([Type.String(), Type.Null()]),
  id: Type.Integer(),
  status: Type.Union([
    Type.Literal('running'),
    Type.Literal('completed'),
    Type.Literal('error'),
    Type.Literal('partial'),
  ]),
  target: Type.Union([Type.String(), Type.Null()]),
  title: Type.String(),
  type: Type.Union([
    Type.Literal('scan'),
    Type.Literal('download_scan'),
    Type.Literal('import'),
    Type.Literal('downloaded_import'),
    Type.Literal('rename'),
    Type.Literal('trash'),
    Type.Literal('restore'),
    Type.Literal('delete'),
    Type.Literal('downloaded_rename'),
    Type.Literal('downloaded_trash'),
    Type.Literal('downloaded_restore'),
    Type.Literal('downloaded_delete'),
    Type.Literal('torrent_remove'),
  ]),
});

export const LegacyDownloadsSchema = Type.Object({
  totalJobs: Type.Integer({
    minimum: 0,
  }),
  files: Type.Integer({
    minimum: 0,
  }),
  imports: Type.Integer({
    minimum: 0,
  }),
  unresolvedCount: Type.Integer({
    minimum: 0,
  }),
  jobs: Type.Array(
    Type.Object({
      hash: Type.String(),
      title: Type.String(),
      year: Type.Integer(),
      status: Type.String(),
      addPending: Type.Boolean(),
    }),
  ),
});
export type LegacyDownloads = Static<typeof LegacyDownloadsSchema>;

export const OperationHistorySchema = Type.Object({
  operations: Type.Array(OperationHistoryItemSchema),
  legacyDownloads: Type.Optional(LegacyDownloadsSchema),
});

export type OperationHistoryItem = Static<typeof OperationHistoryItemSchema>;
export type OperationHistory = Static<typeof OperationHistorySchema>;

export function isOperationHistory(value: unknown): value is OperationHistory {
  return Value.Check(OperationHistorySchema, value);
}
