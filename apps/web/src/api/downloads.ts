import { isDownloadsState, type DownloadsState } from '@reelshelf/contracts';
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

  return 'Не удалось выполнить действие с загрузкой.';
}

export async function loadDownloads(): Promise<DownloadsState> {
  const response = await fetch('/api/downloads');
  const payload: unknown = await response.json();

  if (!response.ok) {
    throw new Error(readErrorMessage(payload));
  }

  if (!isDownloadsState(payload)) {
    throw new Error('Сервер вернул неизвестный формат загрузок.');
  }

  return payload;
}

export async function changeTorrentState(
  hash: string,
  action: 'remove' | 'start' | 'stop',
): Promise<void> {
  const auth = useAuthState();

  if (!auth.csrfToken) {
    throw new Error('Отсутствует защитный токен сессии.');
  }

  const response = await fetch(`/api/downloads/${hash}/${action}`, {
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
    payload.accepted !== true
  ) {
    throw new Error('Сервер не подтвердил действие с загрузкой.');
  }
}

export async function addTorrent(
  torrent: File,
  originalTitle: string,
  releaseYear: number,
): Promise<void> {
  const auth = useAuthState();

  if (!auth.csrfToken) {
    throw new Error('Отсутствует защитный токен сессии.');
  }

  const body = new FormData();
  body.append('originalTitle', originalTitle);
  body.append('releaseYear', String(releaseYear));
  body.append('torrent', torrent);
  const response = await fetch('/api/downloads', {
    body,
    headers: {
      'x-csrf-token': auth.csrfToken,
    },
    method: 'POST',
  });
  const payload: unknown = await response.json();

  if (!response.ok) {
    throw new Error(readErrorMessage(payload));
  }
}
