import {
  isDownloadMovieSearchResult,
  isDownloadMovieTmdbResult,
  isDownloadsState,
  isTorrentPreview,
  type DownloadMovieSearchResult,
  type DownloadsState,
  type TmdbCandidate,
  type TorrentFile,
  type TorrentPreview,
} from '@reelshelf/contracts';
import { useAuthState } from './auth';
import { apiFetch } from './client';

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
  const response = await apiFetch('/api/downloads');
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
  action:
    | 'finish'
    | 'keep-seeding'
    | 'move-and-seed'
    | 'delete-download'
    | 'recover-orphan'
    | 'delete-orphan'
    | 'dismiss-missing'
    | 'reannounce'
    | 'remove'
    | 'retry-import'
    | 'start'
    | 'stop'
    | 'verify',
): Promise<void> {
  const auth = useAuthState();

  if (!auth.csrfToken) {
    throw new Error('Отсутствует защитный токен сессии.');
  }

  const response = await apiFetch(`/api/downloads/${hash}/${action}`, {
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

export async function loadTorrentFiles(hash: string): Promise<TorrentFile[]> {
  const response = await apiFetch(`/api/downloads/${hash}/files`);
  const payload: unknown = await response.json();

  if (!response.ok) {
    throw new Error(readErrorMessage(payload));
  }

  if (!Array.isArray(payload)) {
    throw new Error('Сервер вернул неизвестный список файлов.');
  }

  return payload as TorrentFile[];
}

export async function addTorrent(
  torrent: File,
  movie: {
    infoHash: string;
    originalTitle: string;
    releaseYear: number;
    selectedFileIndex: number;
    tmdbId?: number;
  },
): Promise<void> {
  const auth = useAuthState();

  if (!auth.csrfToken) {
    throw new Error('Отсутствует защитный токен сессии.');
  }

  const body = new FormData();

  body.append('infoHash', movie.infoHash);
  body.append('originalTitle', movie.originalTitle);
  body.append('releaseYear', String(movie.releaseYear));
  body.append('selectedFileIndex', String(movie.selectedFileIndex));

  if (movie.tmdbId) {
    body.append('tmdbId', String(movie.tmdbId));
  }
  body.append('torrent', torrent);
  const response = await apiFetch('/api/downloads', {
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

export async function previewTorrent(torrent: File): Promise<TorrentPreview> {
  const auth = useAuthState();

  if (!auth.csrfToken) {
    throw new Error('Отсутствует защитный токен сессии.');
  }

  const body = new FormData();
  body.append('torrent', torrent);
  const response = await apiFetch('/api/downloads/preview', {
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

  if (!isTorrentPreview(payload)) {
    throw new Error('Сервер вернул неизвестное содержимое torrent-файла.');
  }

  return payload;
}

export async function loadDownloadMovieByTmdbId(
  tmdbId: number,
): Promise<TmdbCandidate> {
  const response = await apiFetch(`/api/downloads/tmdb/${tmdbId}`);
  const payload: unknown = await response.json();

  if (!response.ok) {
    throw new Error(readErrorMessage(payload));
  }

  if (!isDownloadMovieTmdbResult(payload)) {
    throw new Error('Сервер вернул неизвестный фильм TMDB.');
  }

  return payload.candidate;
}

export async function searchDownloadMovie(
  query: string,
  year?: number,
): Promise<DownloadMovieSearchResult> {
  const parameters = new URLSearchParams({
    query,
  });

  if (year !== undefined) {
    parameters.set('year', String(year));
  }

  const response = await apiFetch(`/api/downloads/tmdb/search?${parameters}`);
  const payload: unknown = await response.json();

  if (!response.ok) {
    throw new Error(readErrorMessage(payload));
  }

  if (!isDownloadMovieSearchResult(payload)) {
    throw new Error('Сервер вернул неизвестный результат поиска TMDB.');
  }

  return payload;
}
