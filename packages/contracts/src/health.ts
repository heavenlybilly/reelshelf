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

export const MediaCheckSchema = Type.Object({
  status: Type.Union([Type.Literal('ok'), Type.Literal('error')]),
  code: Type.String(),
  message: Type.String(),
});
export type MediaCheck = Static<typeof MediaCheckSchema>;

export const ReadinessSchema = Type.Object({
  status: Type.Union([Type.Literal('ready'), Type.Literal('not_ready')]),
  database: Type.Union([Type.Literal('ok'), Type.Literal('error')]),
  media: MediaCheckSchema,
  shuttingDown: Type.Boolean(),
});
export type Readiness = Static<typeof ReadinessSchema>;

export function isReadiness(payload: unknown): payload is Readiness {
  return Value.Check(ReadinessSchema, payload);
}

export const LivenessSchema = Type.Object({
  status: Type.Literal('alive'),
});
