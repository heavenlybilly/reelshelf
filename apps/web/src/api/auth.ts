import { reactive, readonly } from 'vue';
import { isAuthState, type AuthState } from '@reelshelf/contracts';

interface Credentials {
  password: string;
  username: string;
}

interface SetupCredentials extends Credentials {
  setupSecret: string;
}

const state = reactive<AuthState>({
  authenticated: false,
  setupRequired: false,
});

function applyAuthState(authState: AuthState): void {
  state.authenticated = authState.authenticated;
  state.setupRequired = authState.setupRequired;
  state.csrfToken = authState.csrfToken;
  state.user = authState.user;
}

export function clearAuthState(): void {
  state.authenticated = false;
  state.csrfToken = undefined;
  state.setupRequired = false;
  state.user = undefined;
}

async function readAuthResponse(response: Response): Promise<AuthState> {
  const payload: unknown = await response.json();

  if (!response.ok) {
    const message =
      typeof payload === 'object' &&
      payload !== null &&
      'error' in payload &&
      typeof payload.error === 'object' &&
      payload.error !== null &&
      'message' in payload.error &&
      typeof payload.error.message === 'string'
        ? payload.error.message
        : 'Не удалось выполнить запрос.';

    throw new Error(message);
  }

  if (!isAuthState(payload)) {
    throw new Error('Сервер вернул неизвестный формат авторизации.');
  }

  applyAuthState(payload);

  return payload;
}

export async function loadAuthState(): Promise<AuthState> {
  const response = await fetch('/api/auth/status');

  return readAuthResponse(response);
}

export async function login(credentials: Credentials): Promise<AuthState> {
  const response = await fetch('/api/auth/login', {
    body: JSON.stringify(credentials),
    headers: {
      'content-type': 'application/json',
    },
    method: 'POST',
  });

  return readAuthResponse(response);
}

export async function setup(credentials: SetupCredentials): Promise<AuthState> {
  const response = await fetch('/api/auth/setup', {
    body: JSON.stringify(credentials),
    headers: {
      'content-type': 'application/json',
    },
    method: 'POST',
  });

  return readAuthResponse(response);
}

export async function logout(): Promise<void> {
  const failureMessage = 'Не удалось подтвердить выход. Повторите попытку.';

  try {
    if (!state.csrfToken) {
      const current = await loadAuthState();

      if (!current.authenticated) {
        return;
      }
    }

    const response = await fetch('/api/auth/logout', {
      headers: {
        'x-csrf-token': state.csrfToken ?? '',
      },
      method: 'POST',
    });

    if (response.status === 401) {
      clearAuthState();

      return;
    }

    const payload: unknown = await response.json();

    if (
      response.ok &&
      typeof payload === 'object' &&
      payload !== null &&
      'success' in payload &&
      payload.success === true
    ) {
      clearAuthState();

      return;
    }

    if (
      response.status === 403 &&
      typeof payload === 'object' &&
      payload !== null &&
      'error' in payload &&
      typeof payload.error === 'object' &&
      payload.error !== null &&
      'code' in payload.error &&
      payload.error.code === 'CSRF_INVALID'
    ) {
      const current = await loadAuthState();

      if (!current.authenticated) {
        return;
      }
    }
  } catch {
    throw new Error(failureMessage);
  }

  throw new Error(failureMessage);
}

export function useAuthState(): Readonly<AuthState> {
  return readonly(state);
}
