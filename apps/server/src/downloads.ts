import type { FastifyInstance } from 'fastify';
import {
  ApiErrorSchema,
  TorrentActionResultSchema,
  TorrentAddResultSchema,
  TorrentFilesSchema,
  TorrentParamsSchema,
  type DownloadsState,
  type TorrentDownload,
  type TorrentFile,
  type TorrentParams,
} from '@reelshelf/contracts';
import { AppError } from './errors.js';

interface TransmissionOptions {
  baseUrl: string;
  password?: string;
  timeoutMs: number;
  username?: string;
}

interface TransmissionResponse {
  arguments?: Record<string, unknown>;
  result?: string;
}

interface AddTorrentInput {
  originalTitle: string;
  releaseYear: number;
  torrent: Buffer;
}

interface AddedTorrent {
  hash: string;
  name: string;
}

interface TorrentClient {
  add(input: AddTorrentInput): Promise<AddedTorrent>;
  readFiles(hash: string): Promise<TorrentFile[]>;
  readState(): Promise<DownloadsState>;
  remove(hash: string): Promise<void>;
  start(hash: string): Promise<void>;
  stop(hash: string): Promise<void>;
}

const VIDEO_EXTENSIONS = new Set([
  '.avi',
  '.m4v',
  '.mkv',
  '.mov',
  '.mp4',
  '.mpeg',
  '.mpg',
  '.webm',
  '.wmv',
]);
const EMPTY_RPC_ARGUMENTS: Record<string, unknown> = Object.create(null);

function readNumber(
  record: Record<string, unknown>,
  ...keys: string[]
): number {
  for (const key of keys) {
    const value = record[key];

    if (typeof value === 'number' && Number.isFinite(value)) {
      return value;
    }
  }

  return 0;
}

function readString(
  record: Record<string, unknown>,
  ...keys: string[]
): string {
  for (const key of keys) {
    const value = record[key];

    if (typeof value === 'string') {
      return value;
    }
  }

  return '';
}

function readArray(
  record: Record<string, unknown>,
  ...keys: string[]
): unknown[] {
  for (const key of keys) {
    const value = record[key];

    if (Array.isArray(value)) {
      return value;
    }
  }

  return [];
}

function transmissionState(status: number): string {
  const states: Record<number, string> = {
    0: 'stopped',
    1: 'checkingQueued',
    2: 'checking',
    3: 'downloadQueued',
    4: 'downloading',
    5: 'seedQueued',
    6: 'uploading',
  };

  return states[status] ?? 'unknown';
}

function parseTorrent(value: unknown): TorrentDownload | null {
  if (typeof value !== 'object' || value === null) {
    return null;
  }

  const record = value as Record<string, unknown>;
  const hash = readString(record, 'hash_string', 'hashString');
  const name = readString(record, 'name');

  if (!hash || !name) {
    return null;
  }

  const trackers = readArray(record, 'tracker_stats', 'trackerStats');
  const seedsAvailable = trackers.reduce<number>((maximum, tracker) => {
    if (typeof tracker !== 'object' || tracker === null) {
      return maximum;
    }

    return Math.max(
      maximum,
      readNumber(
        tracker as Record<string, unknown>,
        'seeder_count',
        'seederCount',
      ),
    );
  }, 0);
  const labels = readArray(record, 'labels').filter(
    (label): label is string => typeof label === 'string',
  );

  return {
    category: labels.includes('reelshelf') ? 'reelshelf' : '',
    downloadSpeedBytes: Math.max(
      0,
      Math.trunc(readNumber(record, 'rate_download', 'rateDownload')),
    ),
    downloadedBytes: Math.max(
      0,
      Math.trunc(readNumber(record, 'downloaded_ever', 'downloadedEver')),
    ),
    etaSeconds: Math.max(0, Math.trunc(readNumber(record, 'eta'))),
    hash,
    name,
    peersConnected: Math.max(
      0,
      Math.trunc(readNumber(record, 'peers_connected', 'peersConnected')),
    ),
    progress: Math.min(
      1,
      Math.max(0, readNumber(record, 'percent_complete', 'percentComplete')),
    ),
    ratio: Math.max(0, readNumber(record, 'upload_ratio', 'uploadRatio')),
    savePath: readString(record, 'download_dir', 'downloadDir'),
    seedsAvailable: Math.max(0, Math.trunc(seedsAvailable)),
    sizeBytes: Math.max(
      0,
      Math.trunc(readNumber(record, 'total_size', 'totalSize')),
    ),
    state: transmissionState(readNumber(record, 'status')),
    uploadSpeedBytes: Math.max(
      0,
      Math.trunc(readNumber(record, 'rate_upload', 'rateUpload')),
    ),
  };
}

function fileExtension(name: string): string {
  const dotIndex = name.lastIndexOf('.');

  return dotIndex >= 0 ? name.slice(dotIndex).toLowerCase() : '';
}

function hasForbiddenPathCharacter(value: string): boolean {
  return [...value].some((character) => {
    const code = character.charCodeAt(0);

    return character === '/' || character === '\\' || code < 32 || code === 127;
  });
}

/**
 * Transmission используется только как внутренний торрент-движок. Адаптер
 * инкапсулирует RPC session-id, Basic Auth и имена полей протокола, чтобы
 * браузер никогда не обращался к daemon напрямую и не получал его пароль.
 */
export class TransmissionClient implements TorrentClient {
  private sessionId?: string;

  constructor(
    private readonly options: TransmissionOptions,
    private readonly request: typeof fetch = fetch,
  ) {}

  async readState(): Promise<DownloadsState> {
    const session = await this.call('session-get');
    const result = await this.call('torrent-get', {
      fields: [
        'download_dir',
        'downloaded_ever',
        'eta',
        'hash_string',
        'labels',
        'name',
        'peers_connected',
        'percent_complete',
        'rate_download',
        'rate_upload',
        'status',
        'total_size',
        'tracker_stats',
        'upload_ratio',
      ],
    });
    const torrents = readArray(result, 'torrents')
      .map((torrent) => parseTorrent(torrent))
      .filter((torrent): torrent is TorrentDownload => {
        return torrent !== null && torrent.category === 'reelshelf';
      });

    return {
      connection: {
        message: 'Transmission подключён.',
        status: 'connected',
        version: readString(session, 'version') || null,
      },
      torrents,
    };
  }

  async readFiles(hash: string): Promise<TorrentFile[]> {
    const result = await this.call('torrent-get', {
      fields: ['files', 'file_stats'],
      ids: [hash],
    });
    const torrent = readArray(result, 'torrents')[0];

    if (typeof torrent !== 'object' || torrent === null) {
      return [];
    }

    const record = torrent as Record<string, unknown>;
    const files = readArray(record, 'files');
    const stats = readArray(record, 'file_stats', 'fileStats');

    return files.flatMap((value, index) => {
      if (typeof value !== 'object' || value === null) {
        return [];
      }

      const file = value as Record<string, unknown>;
      const stat =
        typeof stats[index] === 'object' && stats[index] !== null
          ? (stats[index] as Record<string, unknown>)
          : Object.create(null);
      const sizeBytes = Math.max(0, readNumber(file, 'length'));
      const downloadedBytes = Math.max(
        0,
        readNumber(file, 'bytes_completed', 'bytesCompleted'),
      );

      return [
        {
          index,
          name: readString(file, 'name'),
          priority: Math.max(0, readNumber(stat, 'priority') + 1),
          progress:
            sizeBytes === 0 ? 0 : Math.min(1, downloadedBytes / sizeBytes),
          sizeBytes,
        },
      ];
    });
  }

  async add(input: AddTorrentInput): Promise<AddedTorrent> {
    const canonicalName = `${input.originalTitle} (${input.releaseYear})`;
    const result = await this.call('torrent-add', {
      download_dir: `/downloads/${canonicalName}`,
      labels: ['reelshelf'],
      metainfo: input.torrent.toString('base64'),
      paused: true,
    });
    const added = result.torrent_added ?? result['torrent-added'];

    if (typeof added !== 'object' || added === null) {
      if (result.torrent_duplicate || result['torrent-duplicate']) {
        throw new AppError(
          'TORRENT_DUPLICATE',
          'Этот торрент уже добавлен.',
          409,
        );
      }

      throw new AppError(
        'TORRENT_ADD_FAILED',
        'Transmission не подтвердил добавление торрента.',
        503,
      );
    }

    const record = added as Record<string, unknown>;
    const hash = readString(record, 'hash_string', 'hashString');

    try {
      const files = await this.readFiles(hash);
      const videoFiles = files.filter((file) => {
        return VIDEO_EXTENSIONS.has(fileExtension(file.name));
      });

      const selectedFile = videoFiles[0];

      if (
        videoFiles.length !== 1 ||
        !selectedFile ||
        selectedFile.name.includes('/') ||
        selectedFile.name.includes('\\')
      ) {
        throw new AppError(
          'TORRENT_CONTENT_UNSUPPORTED',
          'Сейчас поддерживается торрент с одним видеофайлом без вложенных каталогов.',
          400,
        );
      }

      const unwantedFiles = files
        .filter((file) => file.index !== selectedFile.index)
        .map((file) => file.index);

      if (unwantedFiles.length > 0) {
        await this.call('torrent-set', {
          files_unwanted: unwantedFiles,
          ids: [hash],
        });
      }

      await this.call('torrent-rename-path', {
        ids: [hash],
        name: `${canonicalName}${fileExtension(selectedFile.name)}`,
        path: selectedFile.name,
      });
      await this.start(hash);

      return {
        hash,
        name: canonicalName,
      };
    } catch (error) {
      await this.remove(hash);
      throw error;
    }
  }

  async stop(hash: string): Promise<void> {
    await this.call('torrent-stop', {
      ids: [hash],
    });
  }

  async start(hash: string): Promise<void> {
    await this.call('torrent-start', {
      ids: [hash],
    });
  }

  async remove(hash: string): Promise<void> {
    await this.call('torrent-remove', {
      delete_local_data: false,
      ids: [hash],
    });
  }

  private async call(
    method: string,
    rpcArguments: Record<string, unknown> = EMPTY_RPC_ARGUMENTS,
    retried: boolean = false,
  ): Promise<Record<string, unknown>> {
    const headers = new Headers({
      accept: 'application/json',
      'content-type': 'application/json',
    });

    if (this.sessionId) {
      headers.set('x-transmission-session-id', this.sessionId);
    }

    if (this.options.username && this.options.password) {
      headers.set(
        'authorization',
        `Basic ${Buffer.from(`${this.options.username}:${this.options.password}`).toString('base64')}`,
      );
    }

    let response: Response;

    try {
      response = await this.request(this.options.baseUrl, {
        body: JSON.stringify({
          arguments: rpcArguments,
          method,
        }),
        headers,
        method: 'POST',
        signal: AbortSignal.timeout(this.options.timeoutMs),
      });
    } catch {
      throw new AppError(
        'TRANSMISSION_UNAVAILABLE',
        'Не удалось подключиться к Transmission.',
        503,
      );
    }

    if (response.status === 409 && !retried) {
      const sessionId = response.headers.get('x-transmission-session-id');

      if (sessionId) {
        this.sessionId = sessionId;

        return this.call(method, rpcArguments, true);
      }
    }

    if (!response.ok) {
      throw new AppError(
        'TRANSMISSION_REJECTED',
        'Transmission отклонил запрос. Проверьте подключение и пароль.',
        503,
      );
    }

    const payload = (await response.json()) as TransmissionResponse;

    if (payload.result !== 'success' || !payload.arguments) {
      throw new AppError(
        'TRANSMISSION_RESPONSE_INVALID',
        'Transmission вернул ошибку выполнения запроса.',
        503,
      );
    }

    return payload.arguments;
  }
}

function readUploadField(value: unknown): string {
  return typeof value === 'string' ? value.trim() : '';
}

export function registerDownloads(
  app: FastifyInstance,
  client?: TorrentClient,
): void {
  app.get('/api/downloads', async () => {
    if (!client) {
      return {
        connection: {
          message: 'Подключение Transmission не настроено.',
          status: 'not_configured' as const,
          version: null,
        },
        torrents: [],
      };
    }

    try {
      return await client.readState();
    } catch {
      return {
        connection: {
          message: 'Transmission сейчас недоступен.',
          status: 'unavailable' as const,
          version: null,
        },
        torrents: [],
      };
    }
  });

  app.post(
    '/api/downloads',
    {
      schema: {
        response: {
          200: TorrentAddResultSchema,
          400: ApiErrorSchema,
          409: ApiErrorSchema,
          503: ApiErrorSchema,
        },
      },
    },
    async (request) => {
      if (!client) {
        throw new AppError(
          'TRANSMISSION_NOT_CONFIGURED',
          'Подключение Transmission не настроено.',
          503,
        );
      }

      let originalTitle = '';
      let releaseYearText = '';
      let torrent: Buffer | undefined;

      for await (const part of request.parts()) {
        if (part.type === 'file') {
          if (!part.filename.toLowerCase().endsWith('.torrent')) {
            throw new AppError(
              'TORRENT_FILE_INVALID',
              'Выберите файл с расширением .torrent.',
              400,
            );
          }

          torrent = await part.toBuffer();
        } else if (part.fieldname === 'originalTitle') {
          originalTitle = readUploadField(part.value);
        } else if (part.fieldname === 'releaseYear') {
          releaseYearText = readUploadField(part.value);
        }
      }

      const releaseYear = Number(releaseYearText);

      if (
        !originalTitle ||
        originalTitle.length > 200 ||
        hasForbiddenPathCharacter(originalTitle)
      ) {
        throw new AppError(
          'MOVIE_TITLE_INVALID',
          'Укажите корректное оригинальное название фильма.',
          400,
        );
      }

      if (
        !Number.isInteger(releaseYear) ||
        releaseYear < 1888 ||
        releaseYear > 3000
      ) {
        throw new AppError(
          'MOVIE_YEAR_INVALID',
          'Укажите корректный год выпуска фильма.',
          400,
        );
      }

      if (!torrent || torrent.length === 0 || torrent[0] !== 0x64) {
        throw new AppError(
          'TORRENT_FILE_INVALID',
          'Файл не похож на корректный .torrent.',
          400,
        );
      }

      return client.add({
        originalTitle,
        releaseYear,
        torrent,
      });
    },
  );

  app.get<{ Params: TorrentParams }>(
    '/api/downloads/:hash/files',
    {
      schema: {
        params: TorrentParamsSchema,
        response: {
          200: TorrentFilesSchema,
          400: ApiErrorSchema,
          503: ApiErrorSchema,
        },
      },
    },
    async (request) => {
      if (!client) {
        throw new AppError(
          'TRANSMISSION_NOT_CONFIGURED',
          'Подключение Transmission не настроено.',
          503,
        );
      }

      return client.readFiles(request.params.hash);
    },
  );

  const registerAction = (
    path: string,
    action: (activeClient: TorrentClient, hash: string) => Promise<void>,
  ): void => {
    app.post<{ Params: TorrentParams }>(
      path,
      {
        schema: {
          params: TorrentParamsSchema,
          response: {
            200: TorrentActionResultSchema,
            400: ApiErrorSchema,
            503: ApiErrorSchema,
          },
        },
      },
      async (request) => {
        if (!client) {
          throw new AppError(
            'TRANSMISSION_NOT_CONFIGURED',
            'Подключение Transmission не настроено.',
            503,
          );
        }

        await action(client, request.params.hash);

        return {
          accepted: true as const,
        };
      },
    );
  };

  registerAction('/api/downloads/:hash/stop', (activeClient, hash) => {
    return activeClient.stop(hash);
  });
  registerAction('/api/downloads/:hash/start', (activeClient, hash) => {
    return activeClient.start(hash);
  });
  registerAction('/api/downloads/:hash/remove', (activeClient, hash) => {
    return activeClient.remove(hash);
  });
}
