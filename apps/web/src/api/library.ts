import {
  isLibraryState,
  isFileRenamePreview,
  isMediaFile,
  isMovie,
  isTrashState,
  isTmdbSearchResult,
  type FileRenameInput,
  type FileRenamePreview,
  type LibraryScanStarted,
  type LibraryState,
  type MediaFile,
  type Movie,
  type MovieInput,
  type TmdbSearchResult,
  type TrashState,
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

  return 'Не удалось получить данные библиотеки.';
}

export async function loadLibrary(): Promise<LibraryState> {
  const response = await apiFetch('/api/library');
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

  const response = await apiFetch('/api/library/scan', {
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

export async function saveFileMovie(
  fileId: number,
  input: MovieInput,
): Promise<MediaFile> {
  const auth = useAuthState();

  if (!auth.csrfToken) {
    throw new Error('Отсутствует защитный токен сессии.');
  }

  const response = await apiFetch(`/api/library/files/${fileId}/movie`, {
    body: JSON.stringify(input),
    headers: {
      'content-type': 'application/json',
      'x-csrf-token': auth.csrfToken,
    },
    method: 'PUT',
  });
  const payload: unknown = await response.json();

  if (!response.ok) {
    throw new Error(readErrorMessage(payload));
  }

  if (!isMediaFile(payload) || payload.id !== fileId) {
    throw new Error('Сервер вернул неизвестный формат файла.');
  }

  return payload;
}

export async function searchMovieOnTmdb(
  movieId: number,
): Promise<TmdbSearchResult> {
  const payload = await protectedJsonRequest(
    `/api/library/movies/${movieId}/tmdb/search`,
    'POST',
  );

  if (!isTmdbSearchResult(payload)) {
    throw new Error('Сервер вернул неизвестный результат поиска TMDB.');
  }

  return payload;
}

export async function selectTmdbCandidate(
  movieId: number,
  tmdbId: number,
): Promise<Movie> {
  const payload = await protectedJsonRequest(
    `/api/library/movies/${movieId}/tmdb/match`,
    'PUT',
    {
      tmdbId,
    },
  );

  if (!isMovie(payload)) {
    throw new Error('Сервер вернул неизвестный формат фильма.');
  }

  return payload;
}

export async function previewFileRename(
  fileId: number,
  input: FileRenameInput,
): Promise<FileRenamePreview> {
  const payload = await protectedJsonRequest(
    `/api/library/files/${fileId}/rename/preview`,
    'POST',
    input,
  );

  if (!isFileRenamePreview(payload)) {
    throw new Error('Сервер вернул неизвестный предпросмотр имени.');
  }

  return payload;
}

export async function renameMediaFile(
  fileId: number,
  input: FileRenameInput,
): Promise<MediaFile> {
  const payload = await protectedJsonRequest(
    `/api/library/files/${fileId}/rename`,
    'PUT',
    input,
  );

  if (!isMediaFile(payload)) {
    throw new Error('Сервер вернул неизвестный формат переименованного файла.');
  }

  return payload;
}

export async function moveMediaFileToTrash(
  fileId: number,
): Promise<TrashState> {
  const payload = await protectedJsonRequest(
    `/api/library/files/${fileId}`,
    'DELETE',
  );

  if (!isTrashState(payload)) {
    throw new Error('Сервер вернул неизвестное состояние корзины.');
  }

  return payload;
}

export async function loadTrash(): Promise<TrashState> {
  const response = await apiFetch('/api/library/trash');
  const payload: unknown = await response.json();

  if (!response.ok) {
    throw new Error(readErrorMessage(payload));
  }

  if (!isTrashState(payload)) {
    throw new Error('Сервер вернул неизвестное состояние корзины.');
  }

  return payload;
}

export async function restoreMediaFile(fileId: number): Promise<MediaFile> {
  const payload = await protectedJsonRequest(
    `/api/library/trash/${fileId}/restore`,
    'POST',
  );

  if (!isMediaFile(payload)) {
    throw new Error('Сервер вернул неизвестный формат восстановленного файла.');
  }

  return payload;
}

export async function permanentlyDeleteMediaFile(
  fileId: number,
): Promise<void> {
  const payload = await protectedJsonRequest(
    `/api/library/trash/${fileId}`,
    'DELETE',
  );

  if (
    typeof payload !== 'object' ||
    payload === null ||
    !('deleted' in payload) ||
    payload.deleted !== true
  ) {
    throw new Error('Сервер не подтвердил окончательное удаление файла.');
  }
}

async function protectedJsonRequest(
  url: string,
  method: 'DELETE' | 'POST' | 'PUT',
  body?: unknown,
): Promise<unknown> {
  const auth = useAuthState();

  if (!auth.csrfToken) {
    throw new Error('Отсутствует защитный токен сессии.');
  }

  const headers: Record<string, string> = {
    'x-csrf-token': auth.csrfToken,
  };

  if (body !== undefined) {
    headers['content-type'] = 'application/json';
  }

  const response = await apiFetch(url, {
    body: body === undefined ? undefined : JSON.stringify(body),
    headers,
    method,
  });
  const payload: unknown = await response.json();

  if (!response.ok) {
    throw new Error(readErrorMessage(payload));
  }

  return payload;
}
