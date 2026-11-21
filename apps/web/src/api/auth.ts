import { reactive, readonly } from 'vue';
import { isAuthState, type AuthState } from '@reelshelf/contracts';

interface Credentials {
  password: string;
  username: string;
}

interface SetupCredentials extends Credentials {
  setupToken: string;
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
  if (!state.csrfToken) {
    throw new Error('Отсутствует защитный токен сессии.');
  }

  const response = await fetch('/api/auth/logout', {
    headers: {
      'x-csrf-token': state.csrfToken,
    },
    method: 'POST',
  });

  if (!response.ok) {
    throw new Error('Не удалось завершить сессию.');
  }

  Object.assign(state, {
    authenticated: false,
    csrfToken: undefined,
    setupRequired: false,
    user: undefined,
  });
}

export function useAuthState(): Readonly<AuthState> {
  return readonly(state);
}
