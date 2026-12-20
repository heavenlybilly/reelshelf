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

const AuthUsernameSchema = Type.String({
  maxLength: 64,
  minLength: 3,
  pattern: '^[a-zA-Z0-9._-]+$',
});

export const AuthCredentialsSchema = Type.Object({
  password: Type.String({
    maxLength: 4096,
    minLength: 1,
  }),
  username: AuthUsernameSchema,
});
export type AuthCredentials = Static<typeof AuthCredentialsSchema>;

export const AuthSetupSchema = Type.Object({
  password: Type.String({
    maxLength: 1024,
    minLength: 12,
  }),
  setupSecret: Type.String({
    maxLength: 4096,
    minLength: 1,
  }),
  username: AuthUsernameSchema,
});
export type AuthSetup = Static<typeof AuthSetupSchema>;

export function isAuthState(payload: unknown): payload is AuthState {
  return Value.Check(AuthStateSchema, payload);
}
