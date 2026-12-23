import {
  isTorrentAccepted,
  isTorrentPreview,
  isTorrentRemovalPreview,
  isTorrentTask,
  isTorrentTaskFiles,
  isTorrentTasks,
  type TorrentRemoval,
} from '@reelshelf/contracts';
import { csrfHeaders, requestJson } from './client';

export type TorrentControl = 'start' | 'stop' | 'verify' | 'reannounce';

export function loadTorrentTasks(signal?: AbortSignal) {
  return requestJson('/api/torrents', isTorrentTasks, {
    signal,
  });
}

export function loadTaskFiles(id: number, signal?: AbortSignal) {
  return requestJson(`/api/torrents/${id}/files`, isTorrentTaskFiles, {
    signal,
  });
}

export function previewTorrentTask(file: File, signal?: AbortSignal) {
  const body = new FormData();
  body.append('torrent', file);

  return requestJson('/api/torrents/preview', isTorrentPreview, {
    method: 'POST',
    headers: csrfHeaders(),
    body,
    signal,
  });
}

export function addTorrentTask(
  file: File,
  hash: string,
  selected: number[],
  comment: string,
  auto: boolean,
) {
  const body = new FormData();
  body.append('torrent', file);
  body.append('infoHash', hash);
  body.append('selectedFileIndices', JSON.stringify(selected));
  body.append('comment', comment.trim());
  body.append('autoRemoveAfterComplete', String(auto));

  return requestJson('/api/torrents', isTorrentTask, {
    method: 'POST',
    headers: csrfHeaders(),
    body,
  });
}

function jsonMutation(method: 'POST' | 'PATCH', body: unknown): RequestInit {
  return {
    method,
    headers: {
      ...csrfHeaders(),
      'content-type': 'application/json',
    },
    body: JSON.stringify(body),
  };
}

export function editTorrentTask(
  id: number,
  revision: number,
  comment: string,
  auto: boolean,
) {
  return requestJson(
    `/api/torrents/${id}`,
    isTorrentTask,
    jsonMutation('PATCH', {
      revision,
      comment: comment.trim(),
      autoRemoveAfterComplete: auto,
    }),
  );
}

export function controlTorrentTask(
  id: number,
  revision: number,
  action: TorrentControl,
) {
  return requestJson(
    `/api/torrents/${id}/control`,
    isTorrentAccepted,
    jsonMutation('POST', {
      revision,
      action,
    }),
  );
}

export function previewTorrentRemoval(id: number, signal?: AbortSignal) {
  return requestJson(
    `/api/torrents/${id}/remove-preview`,
    isTorrentRemovalPreview,
    {
      signal,
    },
  );
}

export function removeTorrentTask(id: number, confirmation: TorrentRemoval) {
  return requestJson(
    `/api/torrents/${id}/remove`,
    isTorrentAccepted,
    jsonMutation('POST', confirmation),
  );
}
