import {
  isDownloadMovieSearchResult,
  isImportMovies,
  isFileImportPreview,
  isFileImportJob,
  isFileImportJobs,
  isFileImportAttempts,
  type FileImportRequest,
  type ImportMovieSelection,
} from '@reelshelf/contracts';
import { csrfHeaders, requestJson } from './client';

function searchParams(query: string, year?: number): string {
  const params = new URLSearchParams({
    query,
  });

  if (year !== undefined) {
    params.set('year', String(year));
  }

  return params.toString();
}
function post(body?: unknown, signal?: AbortSignal): RequestInit {
  return {
    method: 'POST',
    headers: {
      ...csrfHeaders(),
      'content-type': 'application/json',
    },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal,
  };
}
export function searchImportTMDB(
  query: string,
  year?: number,
  signal?: AbortSignal,
) {
  return requestJson(
    `/api/file-imports/tmdb/search?${searchParams(query, year)}`,
    isDownloadMovieSearchResult,
    {
      signal,
    },
  );
}
export function searchImportMovies(
  query: string,
  year?: number,
  signal?: AbortSignal,
) {
  return requestJson(
    `/api/file-imports/movies?${searchParams(query, year)}`,
    isImportMovies,
    {
      signal,
    },
  );
}
export function previewFileImport(
  id: number,
  selection: ImportMovieSelection,
  signal?: AbortSignal,
) {
  return requestJson(
    `/api/downloaded-files/${id}/import-preview`,
    isFileImportPreview,
    post(selection, signal),
  );
}
export function enqueueFileImport(id: number, input: FileImportRequest) {
  return requestJson(
    `/api/downloaded-files/${id}/import`,
    isFileImportJob,
    post(input),
  );
}
export function loadImportJobs(signal?: AbortSignal) {
  return requestJson('/api/file-imports', isFileImportJobs, {
    signal,
  });
}
export function loadImportJob(id: number, signal?: AbortSignal) {
  return requestJson(`/api/file-imports/${id}`, isFileImportJob, {
    signal,
  });
}
export function loadImportAttempts(id: number, signal?: AbortSignal) {
  return requestJson(`/api/file-imports/attempts/${id}`, isFileImportAttempts, {
    signal,
  });
}
export function retryFileImport(id: number) {
  return requestJson(`/api/file-imports/${id}/retry`, isFileImportJob, post());
}
