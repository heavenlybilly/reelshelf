import { opendir, realpath, stat } from 'node:fs/promises';
import { basename, extname, relative, resolve, sep } from 'node:path';
import type Database from 'better-sqlite3';
import type { FastifyInstance } from 'fastify';
import {
  ApiErrorSchema,
  LibraryScanStartedSchema,
  LibraryStateSchema,
  type LibraryScan,
  type LibraryState,
  type MediaFile,
} from '@reelshelf/contracts';
import { AppError } from './errors.js';
import type { Lifecycle } from './lifecycle.js';
import type { SettingsStore } from './settings.js';

const VIDEO_EXTENSIONS = new Set([
  '.3gp',
  '.avi',
  '.flv',
  '.m2ts',
  '.m4v',
  '.mkv',
  '.mov',
  '.mp4',
  '.mpeg',
  '.mpg',
  '.mts',
  '.ogv',
  '.ts',
  '.webm',
  '.wmv',
]);

const SCAN_ERROR_LIMIT = 100;

interface StoredFileRow {
  id: number;
  relativePath: string;
  displayName: string;
  sizeBytes: number;
  modifiedAt: number;
}

interface ScanRow {
  id: number;
  status: LibraryScan['status'];
  trigger: LibraryScan['trigger'];
  startedAt: number;
  completedAt: number | null;
  addedFiles: number;
  changedFiles: number;
  removedFiles: number;
  discoveredFiles: number;
  errorCount: number;
  errorMessage: string | null;
}

interface ScanErrorRow {
  relativePath: string;
  code: string;
  message: string;
}

interface DiscoveredFile {
  relativePath: string;
  displayName: string;
  sizeBytes: number;
  modifiedAt: number;
}

interface ScanFailure {
  relativePath: string;
  code: string;
  message: string;
}

function toIso(value: number): string {
  return new Date(value).toISOString();
}

function normalizeRelativePath(root: string, target: string): string {
  return relative(root, target).split(sep).join('/');
}

function isInsideRoot(root: string, target: string): boolean {
  const relativePath = relative(root, target);

  return (
    relativePath.length > 0 &&
    relativePath !== '..' &&
    !relativePath.startsWith(`..${sep}`) &&
    !resolve(root, relativePath).startsWith(`..${sep}`)
  );
}

function errorCode(error: unknown): string {
  if (
    typeof error === 'object' &&
    error !== null &&
    'code' in error &&
    typeof error.code === 'string'
  ) {
    return error.code;
  }

  return 'SCAN_FILE_UNAVAILABLE';
}

function safeErrorMessage(error: unknown): string {
  if (error instanceof Error && error.message.trim()) {
    return error.message;
  }

  return 'Не удалось прочитать файл или каталог.';
}

/**
 * Сканер является единственным владельцем операции обхода. Повторный ручной
 * запрос возвращает уже запущенное сканирование, поэтому два обхода не могут
 * одновременно менять каталог. Символические ссылки намеренно не читаются:
 * это исключает выход за пределы корня и циклы в дереве каталогов.
 */
export class LibraryService {
  private currentScan?: Promise<void>;
  private currentScanId?: number;
  private periodicTimer?: NodeJS.Timeout;

  constructor(
    private readonly sqlite: Database.Database,
    private readonly mediaRoot: string,
    private readonly lifecycle: Lifecycle,
  ) {
    /*
     * Запись running могла остаться только после аварийной остановки процесса.
     * Она не должна навсегда блокировать кнопку и создавать ложное ощущение,
     * что обход продолжается после перезапуска.
     */
    this.sqlite
      .prepare(
        `
        UPDATE library_scans
        SET status = 'failed', completed_at = ?, error_count = error_count + 1,
          error_message = 'Сканирование прервано перезапуском сервера.'
        WHERE status = 'running'
      `,
      )
      .run(Date.now());
  }

  readState(): LibraryState {
    const rows = this.sqlite
      .prepare(
        `
        SELECT id, relative_path AS relativePath,
          display_name AS displayName, size_bytes AS sizeBytes,
          modified_at AS modifiedAt
        FROM media_files
        ORDER BY display_name COLLATE NOCASE, relative_path COLLATE NOCASE
      `,
      )
      .all() as StoredFileRow[];

    return {
      files: rows.map((row) => this.mapFile(row)),
      scan: this.readLatestScan(),
    };
  }

  startScan(trigger: LibraryScan['trigger']): number {
    if (this.currentScan && this.currentScanId !== undefined) {
      return this.currentScanId;
    }

    const startedAt = Date.now();
    const result = this.sqlite
      .prepare(
        `
        INSERT INTO library_scans
          (status, trigger, started_at, completed_at, added_files,
            changed_files, removed_files, discovered_files, error_count,
            error_message)
        VALUES ('running', ?, ?, NULL, 0, 0, 0, 0, 0, NULL)
      `,
      )
      .run(trigger, startedAt);
    const scanId = Number(result.lastInsertRowid);
    this.currentScanId = scanId;
    this.currentScan = this.lifecycle.run((signal) =>
      this.performScan(scanId, signal),
    );

    void this.currentScan.then(
      () => {
        this.clearCurrentScan(scanId);
      },
      () => {
        this.clearCurrentScan(scanId);
      },
    );

    return scanId;
  }

  startPeriodic(intervalSeconds: number): void {
    if (intervalSeconds <= 0) {
      return;
    }

    this.periodicTimer = setInterval(() => {
      if (!this.currentScan) {
        this.startScan('scheduled');
      }
    }, intervalSeconds * 1000);
    this.periodicTimer.unref();
  }

  stopPeriodic(): void {
    if (this.periodicTimer) {
      clearInterval(this.periodicTimer);
      this.periodicTimer = undefined;
    }
  }

  private clearCurrentScan(scanId: number): void {
    if (this.currentScanId === scanId) {
      this.currentScan = undefined;
      this.currentScanId = undefined;
    }
  }

  private async performScan(
    scanId: number,
    signal: AbortSignal,
  ): Promise<void> {
    const discovered = new Map<string, DiscoveredFile>();
    const failures: ScanFailure[] = [];

    try {
      const root = await realpath(this.mediaRoot);
      await this.walkDirectory(root, root, discovered, failures, signal);
      this.reconcile(scanId, discovered, failures);
    } catch (error) {
      const stopping = signal.aborted;
      const message = stopping
        ? 'Сканирование остановлено вместе с сервером.'
        : 'Каталог медиатеки недоступен. Существующие записи сохранены.';

      this.sqlite
        .prepare(
          `
          UPDATE library_scans
          SET status = 'failed', completed_at = ?, error_count = 1,
            error_message = ?
          WHERE id = ?
        `,
        )
        .run(Date.now(), message, scanId);

      if (!stopping) {
        this.insertScanError(scanId, {
          relativePath: '.',
          code: errorCode(error),
          message: safeErrorMessage(error),
        });
      }
    }
  }

  private async walkDirectory(
    root: string,
    directory: string,
    discovered: Map<string, DiscoveredFile>,
    failures: ScanFailure[],
    signal: AbortSignal,
  ): Promise<void> {
    if (signal.aborted) {
      throw new AppError('SERVER_STOPPING', 'Сервер завершает работу.', 503);
    }

    let handle;

    try {
      handle = await opendir(directory);
    } catch (error) {
      failures.push({
        relativePath: normalizeRelativePath(root, directory) || '.',
        code: errorCode(error),
        message: safeErrorMessage(error),
      });

      return;
    }

    for await (const entry of handle) {
      if (signal.aborted) {
        throw new AppError('SERVER_STOPPING', 'Сервер завершает работу.', 503);
      }

      if (entry.isSymbolicLink() || entry.name === '.reelshelf-trash') {
        continue;
      }

      const absolutePath = resolve(directory, entry.name);

      if (!isInsideRoot(root, absolutePath)) {
        failures.push({
          relativePath: entry.name,
          code: 'PATH_OUTSIDE_MEDIA_ROOT',
          message: 'Путь выходит за пределы корня медиатеки.',
        });
        continue;
      }

      if (entry.isDirectory()) {
        await this.walkDirectory(
          root,
          absolutePath,
          discovered,
          failures,
          signal,
        );
        continue;
      }

      if (
        !entry.isFile() ||
        !VIDEO_EXTENSIONS.has(extname(entry.name).toLowerCase())
      ) {
        continue;
      }

      try {
        const canonicalPath = await realpath(absolutePath);

        if (!isInsideRoot(root, canonicalPath)) {
          throw new AppError(
            'PATH_OUTSIDE_MEDIA_ROOT',
            'Путь выходит за пределы корня медиатеки.',
            400,
          );
        }

        const fileStat = await stat(canonicalPath);

        if (!fileStat.isFile()) {
          continue;
        }

        const relativePath = normalizeRelativePath(root, absolutePath);
        discovered.set(relativePath, {
          relativePath,
          displayName: basename(entry.name, extname(entry.name)),
          sizeBytes: fileStat.size,
          modifiedAt: fileStat.mtimeMs,
        });
      } catch (error) {
        failures.push({
          relativePath: normalizeRelativePath(root, absolutePath),
          code: errorCode(error),
          message: safeErrorMessage(error),
        });
      }
    }
  }

  private reconcile(
    scanId: number,
    discovered: Map<string, DiscoveredFile>,
    failures: ScanFailure[],
  ): void {
    const existingRows = this.sqlite
      .prepare(
        `
        SELECT id, relative_path AS relativePath,
          display_name AS displayName, size_bytes AS sizeBytes,
          modified_at AS modifiedAt
        FROM media_files
      `,
      )
      .all() as StoredFileRow[];
    const existing = new Map(
      existingRows.map((row) => [row.relativePath, row]),
    );
    const now = Date.now();
    let addedFiles = 0;
    let changedFiles = 0;
    let removedFiles = 0;

    const transaction = this.sqlite.transaction(() => {
      for (const file of discovered.values()) {
        const previous = existing.get(file.relativePath);

        if (!previous) {
          this.sqlite
            .prepare(
              `
              INSERT INTO media_files
                (relative_path, display_name, size_bytes, modified_at,
                  discovered_at, last_seen_at)
              VALUES (?, ?, ?, ?, ?, ?)
            `,
            )
            .run(
              file.relativePath,
              file.displayName,
              file.sizeBytes,
              file.modifiedAt,
              now,
              now,
            );
          addedFiles += 1;
          continue;
        }

        const changed =
          previous.sizeBytes !== file.sizeBytes ||
          previous.modifiedAt !== file.modifiedAt;
        this.sqlite
          .prepare(
            `
            UPDATE media_files
            SET display_name = ?, size_bytes = ?, modified_at = ?,
              last_seen_at = ?
            WHERE id = ?
          `,
          )
          .run(
            file.displayName,
            file.sizeBytes,
            file.modifiedAt,
            now,
            previous.id,
          );

        if (changed) {
          changedFiles += 1;
        }
      }

      /*
       * При любой локальной ошибке отсутствующие записи сохраняются. Иначе
       * временный отказ чтения подкаталога выглядел бы как массовое удаление.
       * Следующий полностью успешный обход безопасно выполнит сверку.
       */
      if (failures.length === 0) {
        for (const previous of existing.values()) {
          if (!discovered.has(previous.relativePath)) {
            this.sqlite
              .prepare('DELETE FROM media_files WHERE id = ?')
              .run(previous.id);
            removedFiles += 1;
          }
        }
      }

      for (const failure of failures.slice(0, SCAN_ERROR_LIMIT)) {
        this.insertScanError(scanId, failure);
      }

      this.sqlite
        .prepare(
          `
          UPDATE library_scans
          SET status = ?, completed_at = ?, added_files = ?,
            changed_files = ?, removed_files = ?, discovered_files = ?,
            error_count = ?, error_message = NULL
          WHERE id = ?
        `,
        )
        .run(
          failures.length === 0 ? 'completed' : 'completed_with_errors',
          now,
          addedFiles,
          changedFiles,
          removedFiles,
          discovered.size,
          failures.length,
          scanId,
        );
    });
    transaction();
  }

  private insertScanError(scanId: number, failure: ScanFailure): void {
    this.sqlite
      .prepare(
        `
        INSERT INTO library_scan_errors
          (scan_id, relative_path, code, message)
        VALUES (?, ?, ?, ?)
      `,
      )
      .run(scanId, failure.relativePath, failure.code, failure.message);
  }

  private readLatestScan(): LibraryScan | null {
    const row = this.sqlite
      .prepare(
        `
        SELECT id, status, trigger, started_at AS startedAt,
          completed_at AS completedAt, added_files AS addedFiles,
          changed_files AS changedFiles, removed_files AS removedFiles,
          discovered_files AS discoveredFiles, error_count AS errorCount,
          error_message AS errorMessage
        FROM library_scans
        ORDER BY id DESC
        LIMIT 1
      `,
      )
      .get() as ScanRow | undefined;

    if (!row) {
      return null;
    }

    const errors = this.sqlite
      .prepare(
        `
        SELECT relative_path AS relativePath, code, message
        FROM library_scan_errors
        WHERE scan_id = ?
        ORDER BY id
        LIMIT ?
      `,
      )
      .all(row.id, SCAN_ERROR_LIMIT) as ScanErrorRow[];

    return {
      ...row,
      startedAt: toIso(row.startedAt),
      completedAt: row.completedAt === null ? null : toIso(row.completedAt),
      errors,
    };
  }

  private mapFile(row: StoredFileRow): MediaFile {
    return {
      id: row.id,
      relativePath: row.relativePath,
      displayName: row.displayName,
      sizeBytes: row.sizeBytes,
      modifiedAt: toIso(row.modifiedAt),
    };
  }
}

export function registerLibrary(
  app: FastifyInstance,
  sqlite: Database.Database,
  mediaRoot: string,
  lifecycle: Lifecycle,
  settings: SettingsStore,
): LibraryService {
  const library = new LibraryService(sqlite, mediaRoot, lifecycle);

  app.addHook('preClose', async () => {
    library.stopPeriodic();
  });

  app.get(
    '/api/library',
    {
      schema: {
        response: {
          200: LibraryStateSchema,
          500: ApiErrorSchema,
        },
      },
    },
    async () => {
      return library.readState();
    },
  );

  app.post(
    '/api/library/scan',
    {
      schema: {
        response: {
          202: LibraryScanStartedSchema,
          500: ApiErrorSchema,
        },
      },
    },
    async (_request, reply) => {
      const scanId = library.startScan('manual');

      return reply.code(202).send({
        accepted: true as const,
        scanId,
      });
    },
  );

  library.startPeriodic(settings.read().scanIntervalSeconds);

  return library;
}
