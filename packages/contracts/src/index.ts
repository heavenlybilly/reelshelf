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
