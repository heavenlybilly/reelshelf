import { isSettings, type Settings } from '@reelshelf/contracts';
import { useAuthState } from './auth';
import { apiFetch } from './client';

function readError(payload: unknown): string {
  if (
    typeof payload === 'object' &&
    payload !== null &&
    'error' in payload &&
    typeof payload.error === 'object' &&
    payload.error !== null &&
    'message' in payload.error &&
    typeof payload.error.message === 'string'
  ) {
    return payload.error.message;
  }

  return 'Не удалось сохранить настройки.';
}

async function readSettingsResponse(response: Response): Promise<Settings> {
  const payload: unknown = await response.json();

  if (!response.ok) {
    throw new Error(readError(payload));
  }

  if (!isSettings(payload)) {
    throw new Error('Сервер вернул неизвестный формат настроек.');
  }

  return payload;
}

export async function loadSettings(): Promise<Settings> {
  return readSettingsResponse(await apiFetch('/api/settings'));
}

export async function saveMediaPath(
  mediaPath: string,
  revision: number,
): Promise<Settings> {
  const auth = useAuthState();

  if (!auth.csrfToken) {
    throw new Error('Отсутствует защитный токен сессии.');
  }

  return readSettingsResponse(
    await apiFetch('/api/settings/media-path', {
      body: JSON.stringify({
        mediaPath,
        revision,
      }),
      headers: {
        'content-type': 'application/json',
        'x-csrf-token': auth.csrfToken,
      },
      method: 'PUT',
    }),
  );
}

export async function saveDownloadsPath(
  downloadsPath: string,
  revision: number,
): Promise<Settings> {
  const auth = useAuthState();

  if (!auth.csrfToken) {
    throw new Error('Отсутствует защитный токен сессии.');
  }

  return readSettingsResponse(
    await apiFetch('/api/settings/downloads-path', {
      body: JSON.stringify({
        downloadsPath,
        revision,
      }),
      headers: {
        'content-type': 'application/json',
        'x-csrf-token': auth.csrfToken,
      },
      method: 'PUT',
    }),
  );
}
