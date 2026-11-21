import {
  isLibraryState,
  type LibraryScanStarted,
  type LibraryState,
} from '@reelshelf/contracts';
import { useAuthState } from './auth';

function readErrorMessage(payload: unknown): string {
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

  return 'Не удалось получить данные библиотеки.';
}

export async function loadLibrary(): Promise<LibraryState> {
  const response = await fetch('/api/library');
  const payload: unknown = await response.json();

  if (!response.ok) {
    throw new Error(readErrorMessage(payload));
  }

  if (!isLibraryState(payload)) {
    throw new Error('Сервер вернул неизвестный формат библиотеки.');
  }

  return payload;
}

export async function startLibraryScan(): Promise<LibraryScanStarted> {
  const auth = useAuthState();

  if (!auth.csrfToken) {
    throw new Error('Отсутствует защитный токен сессии.');
  }

  const response = await fetch('/api/library/scan', {
    headers: {
      'x-csrf-token': auth.csrfToken,
    },
    method: 'POST',
  });
  const payload: unknown = await response.json();

  if (!response.ok) {
    throw new Error(readErrorMessage(payload));
  }

  if (
    typeof payload !== 'object' ||
    payload === null ||
    !('accepted' in payload) ||
    payload.accepted !== true ||
    !('scanId' in payload) ||
    !Number.isInteger(payload.scanId)
  ) {
    throw new Error('Сервер не подтвердил запуск сканирования.');
  }

  return payload as LibraryScanStarted;
}
