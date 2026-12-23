import {
  clearAuthState,
  loadAuthState,
  useAuthState,
} from './auth';

let unauthorizedHandler: (() => void) | undefined;
let refreshPromise: Promise<void> | null = null;

export function setUnauthorizedHandler(handler: () => void): void {
  unauthorizedHandler = handler;
}

function readPayloadError(payload: unknown): {
  code?: string;
  message?: string;
} {
  if (
    typeof payload !== 'object' ||
    payload === null ||
    !('error' in payload) ||
    typeof payload.error !== 'object' ||
    payload.error === null
  ) {
    return {
      code: undefined,
      message: undefined,
    };
  }

  const code =
    'code' in payload.error && typeof payload.error.code === 'string'
      ? payload.error.code
      : undefined;
  const message =
    'message' in payload.error && typeof payload.error.message === 'string'
      ? payload.error.message
      : undefined;

  return {
    code,
    message,
  };
}

/**
 * Единая обработка истечения сессии и CSRF для всех API-запросов.
 * Изменяющие запросы никогда не повторяются автоматически: после 401
 * очищается локальное состояние и открывается вход, а после 403
 * CSRF_INVALID только перечитывается GET /api/auth/status.
 */
export async function apiFetch(
  input: RequestInfo | URL,
  init?: RequestInit,
): Promise<Response> {
  const response = await fetch(input, init);

  if (response.status === 401) {
    clearAuthState();
    unauthorizedHandler?.();

    return response;
  }

  if (response.status === 403 && typeof response.clone === 'function') {
    let payload: unknown;

    try {
      payload = await response.clone().json();
    } catch {
      payload = undefined;
    }

    if (readPayloadError(payload).code === 'CSRF_INVALID') {
      if (!refreshPromise) {
        refreshPromise = loadAuthState()
          .then(() => undefined)
          .catch(() => {
            clearAuthState();
            unauthorizedHandler?.();
          })
          .finally(() => {
            refreshPromise = null;
          });
      }

      await refreshPromise;

      if (!useAuthState().authenticated) {
        unauthorizedHandler?.();
      }
    }
  }

  return response;
}

export function csrfHeaders(): Record<string, string> {
  const token = useAuthState().csrfToken;

  if (!token) {
    throw new Error('Отсутствует защитный токен сессии.');
  }

  return {
    'x-csrf-token': token,
  };
}

export async function requestJson<T>(
  path: string,
  validate: (value: unknown) => value is T,
  init?: RequestInit,
): Promise<T> {
  const response = await apiFetch(path, init);
  const payload: unknown = await response.json().catch(() => undefined);

  if (!response.ok) {
    throw new Error(
      readPayloadError(payload).message || 'Не удалось выполнить запрос.',
    );
  }

  if (!validate(payload)) {
    throw new Error('Сервер вернул неизвестный формат ответа.');
  }

  return payload;
}
