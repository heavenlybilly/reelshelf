import { describe, expect, it, vi } from 'vitest';
import { TransmissionClient } from '../src/downloads.js';

function rpc(argumentsValue: Record<string, unknown>): Response {
  return new Response(
    JSON.stringify({
      arguments: argumentsValue,
      result: 'success',
    }),
  );
}

function createClient(request: typeof fetch): TransmissionClient {
  return new TransmissionClient(
    {
      baseUrl: 'http://transmission:9091/transmission/rpc',
      password: 'private-password',
      timeoutMs: 1000,
      username: 'reelshelf',
    },
    request,
  );
}

describe('Transmission adapter', () => {
  it('negotiates the RPC session and reads ReelShelf torrents', async () => {
    const request = vi
      .fn<typeof fetch>()
      .mockResolvedValueOnce(
        new Response('', {
          headers: {
            'x-transmission-session-id': 'session-id',
          },
          status: 409,
        }),
      )
      .mockResolvedValueOnce(
        rpc({
          version: '4.0.6',
        }),
      )
      .mockResolvedValueOnce(
        rpc({
          torrents: [
            {
              download_dir: '/downloads/Example (2026)',
              downloaded_ever: 500,
              eta: 90,
              hash_string: 'a'.repeat(40),
              labels: ['reelshelf'],
              name: 'Example (2026)',
              peers_connected: 8,
              percent_complete: 0.5,
              rate_download: 1024,
              rate_upload: 32,
              status: 4,
              total_size: 1000,
              tracker_stats: [
                {
                  seeder_count: 14,
                },
              ],
              upload_ratio: 0.1,
            },
          ],
        }),
      );

    const state = await createClient(request).readState();

    expect(state.connection.version).toBe('4.0.6');
    expect(state.torrents[0]).toMatchObject({
      name: 'Example (2026)',
      peersConnected: 8,
      progress: 0.5,
      seedsAvailable: 14,
      state: 'downloading',
    });
    const headers = new Headers(request.mock.calls[1]?.[1]?.headers);
    expect(headers.get('x-transmission-session-id')).toBe('session-id');
    expect(headers.get('authorization')).toMatch(/^Basic /);
  });

  it('adds one video paused, renames it and starts the download', async () => {
    const request = vi
      .fn<typeof fetch>()
      .mockResolvedValueOnce(
        rpc({
          torrent_added: {
            hash_string: 'b'.repeat(40),
            name: 'release-name',
          },
        }),
      )
      .mockResolvedValueOnce(
        rpc({
          torrents: [
            {
              file_stats: [
                {
                  bytes_completed: 0,
                  priority: 0,
                },
              ],
              files: [
                {
                  bytes_completed: 0,
                  length: 2048,
                  name: 'release.mkv',
                },
              ],
            },
          ],
        }),
      )
      .mockResolvedValueOnce(
        rpc({
          accepted: true,
        }),
      )
      .mockResolvedValueOnce(
        rpc({
          accepted: true,
        }),
      );

    const result = await createClient(request).add({
      originalTitle: 'Example',
      releaseYear: 2026,
      torrent: Buffer.from('d4:infode'),
    });

    expect(result.name).toBe('Example (2026)');
    const addBody = JSON.parse(String(request.mock.calls[0]?.[1]?.body));
    expect(addBody.arguments).toMatchObject({
      download_dir: '/downloads/Example (2026)',
      labels: ['reelshelf'],
      paused: true,
    });
    const renameBody = JSON.parse(String(request.mock.calls[2]?.[1]?.body));
    expect(renameBody).toMatchObject({
      arguments: {
        name: 'Example (2026).mkv',
        path: 'release.mkv',
      },
      method: 'torrent-rename-path',
    });
    const startBody = JSON.parse(String(request.mock.calls[3]?.[1]?.body));
    expect(startBody.method).toBe('torrent-start');
  });
});
