import { Type, type Static } from '@sinclair/typebox';
import { Value } from '@sinclair/typebox/value';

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
    minLength: 1,
  }),
});
export type AuthCredentials = Static<typeof AuthCredentialsSchema>;

export const AuthSetupSchema = AuthCredentialsSchema;
export type AuthSetup = Static<typeof AuthSetupSchema>;

export function isAuthState(payload: unknown): payload is AuthState {
  return Value.Check(AuthStateSchema, payload);
}
