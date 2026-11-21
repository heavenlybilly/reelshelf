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

export const ApiErrorSchema = Type.Object({
  error: Type.Object({
    code: Type.String(),
    message: Type.String(),
    requestId: Type.String(),
  }),
});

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

export const SettingsSchema = Type.Object({
  schemaVersion: Type.Literal(1),
  revision: Type.Integer({
    minimum: 1,
  }),
  scanIntervalSeconds: Type.Integer({
    minimum: 0,
    maximum: 86400,
  }),
});
export type Settings = Static<typeof SettingsSchema>;

export const LivenessSchema = Type.Object({
  status: Type.Literal('alive'),
});

export const AuthUserSchema = Type.Object({
  id: Type.Integer(),
  username: Type.String(),
});
export type AuthUser = Static<typeof AuthUserSchema>;

export const AuthStateSchema = Type.Object({
  authenticated: Type.Boolean(),
  setupRequired: Type.Boolean(),
  csrfToken: Type.Optional(Type.String()),
  user: Type.Optional(AuthUserSchema),
});
export type AuthState = Static<typeof AuthStateSchema>;

export const AuthCredentialsSchema = Type.Object({
  username: Type.String({
    minLength: 3,
    maxLength: 64,
    pattern: '^[a-zA-Z0-9._-]+$',
  }),
  password: Type.String({
    minLength: 12,
    maxLength: 256,
  }),
});
export type AuthCredentials = Static<typeof AuthCredentialsSchema>;

export const AuthSetupSchema = Type.Intersect([
  AuthCredentialsSchema,
  Type.Object({
    setupToken: Type.String({
      minLength: 24,
      maxLength: 512,
    }),
  }),
]);
export type AuthSetup = Static<typeof AuthSetupSchema>;

export function isAuthState(payload: unknown): payload is AuthState {
  return Value.Check(AuthStateSchema, payload);
}
