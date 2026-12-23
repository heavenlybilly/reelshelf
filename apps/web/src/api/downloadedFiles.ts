import {
  isDownloadedFile,
  isDownloadedFileDeleted,
  isDownloadedFileOperationPreview,
  isDownloadedFilesScanStarted,
  isDownloadedFilesState,
  isDownloadedFilesTrash,
  type DownloadedFileOperation,
  type DownloadedFileOperationPreview,
  type DownloadedFileOperationConfirmation,
  type DownloadedFilesListQuery,
} from '@reelshelf/contracts';
import { csrfHeaders, requestJson } from './client';

export function loadDownloadedFiles(
  query: DownloadedFilesListQuery,
  signal?: AbortSignal,
) {
  const params = new URLSearchParams();

  for (const [key, value] of Object.entries(query)) {
    if (value !== undefined && value !== '') {
      params.set(key, String(value));
    }
  }

  return requestJson(
    `/api/downloaded-files?${params}`,
    isDownloadedFilesState,
    {
      signal,
    },
  );
}

export function loadDownloadedTrash(signal?: AbortSignal) {
  return requestJson('/api/downloaded-files/trash', isDownloadedFilesTrash, {
    signal,
  });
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

export function startDownloadedScan() {
  return requestJson(
    '/api/downloaded-files/scan',
    isDownloadedFilesScanStarted,
    post(),
  );
}

export function previewDownloadedOperation(
  id: number,
  operation: DownloadedFileOperation,
  name?: string,
  signal?: AbortSignal,
) {
  const body =
    operation === 'rename'
      ? {
          name,
        }
      : undefined;

  return requestJson(
    `/api/downloaded-files/${id}/${operation}-preview`,
    isDownloadedFileOperationPreview,
    post(body, signal),
  );
}

export function confirmDownloadedOperation(
  preview: DownloadedFileOperationPreview,
  name?: string,
) {
  const body: DownloadedFileOperationConfirmation & { name?: string } = {
    expectedVersion: preview.expectedVersion,
    fileIdentity: preview.fileIdentity,
    rootIdentity: preview.rootIdentity,
  };

  if (preview.operation === 'rename') {
    body.name = name;
  }
  const url = `/api/downloaded-files/${preview.id}/${preview.operation}`;

  if (preview.operation === 'delete') {
    return requestJson(url, isDownloadedFileDeleted, post(body));
  }

  return requestJson(url, isDownloadedFile, post(body));
}
