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

export const OperationHistorySchema = Type.Object({
  operations: Type.Array(OperationHistoryItemSchema),
});

export type OperationHistoryItem = Static<typeof OperationHistoryItemSchema>;
export type OperationHistory = Static<typeof OperationHistorySchema>;

export function isOperationHistory(value: unknown): value is OperationHistory {
  return Value.Check(OperationHistorySchema, value);
}
