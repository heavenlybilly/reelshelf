import {
  mkdir,
  opendir,
  realpath,
  rename,
  rm,
  rmdir,
  stat,
} from 'node:fs/promises';
import { basename, dirname, extname, relative, resolve, sep } from 'node:path';
import type Database from 'better-sqlite3';
import type { FastifyInstance } from 'fastify';
import {
  ApiErrorSchema,
  DeleteResultSchema,
  FileRenameInputSchema,
  FileRenamePreviewSchema,
  LibraryScanStartedSchema,
  LibraryStateSchema,
  MediaFileParamsSchema,
  MediaFileSchema,
  MovieInputSchema,
  MovieParamsSchema,
  MovieSchema,
  TmdbMatchInputSchema,
  TmdbSearchResultSchema,
  TrashStateSchema,
  type FileRenameInput,
  type FileRenamePreview,
  type LibraryScan,
  type LibraryState,
  type MediaFile,
  type MediaFileParams,
  type MediaStructureStatus,
  type MetadataMatchStatus,
  type MovieInput,
  type MovieParams,
  type TmdbMatchInput,
  type TrashState,
} from '@reelshelf/contracts';
import { AppError } from './errors.js';
import type { Lifecycle } from './lifecycle.js';
import type { SettingsStore } from './settings.js';
import type { MovieMetadataMatcher } from './tmdb.js';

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
  backdropPath: string | null;
  id: number;
  relativePath: string;
  displayName: string;
  originalFileName: string;
  extension: string;
  structureStatus: MediaStructureStatus;
  sizeBytes: number;
  modifiedAt: number;
  movieId: number | null;
  localizedTitle: string | null;
  originalTitle: string | null;
  releaseYear: number | null;
  tmdbId: number | null;
  imdbId: string | null;
  metadataMatchStatus: MetadataMatchStatus | null;
  metadataMatchLocked: number;
  metadataCheckedAt: number | null;
  metadataError: string | null;
  originalLanguage: string | null;
  overview: string | null;
  posterPath: string | null;
  runtimeMinutes: number | null;
  voteAverage: number | null;
  trashRelativePath: string | null;
  trashedAt: number | null;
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
  originalFileName: string;
  extension: string;
  structureStatus: MediaStructureStatus;
  canonicalTitle: string | null;
  canonicalYear: number | null;
  sizeBytes: number;
  modifiedAt: number;
}

interface CanonicalPathResult {
  status: MediaStructureStatus;
  title: string | null;
  year: number | null;
}

interface ScanFailure {
  relativePath: string;
  code: string;
  message: string;
}

interface FileOperationRow {
  displayName: string;
  extension: string;
  id: number;
  modifiedAt: number;
  movieId: number | null;
  originalRelativePath: string;
  relativePath: string;
  sizeBytes: number;
  trashRelativePath: string | null;
  trashedAt: number | null;
}

function toIso(value: number): string {
  return new Date(value).toISOString();
}

function normalizeRelativePath(root: string, target: string): string {
  return relative(root, target).split(sep).join('/');
}

/**
 * Каноническим считается только один видеофайл непосредственно внутри
 * каталога `Title (Year)`, причём основа имени файла обязана полностью
 * совпадать с именем каталога. Произвольные release-имена не разбираются.
 */
export function parseCanonicalMediaPath(
  relativePath: string,
): CanonicalPathResult {
  const parts = relativePath.split('/');

  if (parts.length !== 2) {
    return {
      status: 'unmatched',
      title: null,
      year: null,
    };
  }

  const directoryName = parts[0] as string;
  const fileName = parts[1] as string;
  const match = /^(.+) \((\d{4})\)$/.exec(directoryName);

  if (!match) {
    return {
      status: 'unmatched',
      title: null,
      year: null,
    };
  }

  const title = (match[1] as string).trim();
  const year = Number(match[2] as string);
  const maximumYear = new Date().getUTCFullYear() + 1;
  const fileBaseName = basename(fileName, extname(fileName));

  if (
    title.length === 0 ||
    year < 1888 ||
    year > maximumYear ||
    fileBaseName !== directoryName
  ) {
    return {
      status: 'invalid',
      title,
      year,
    };
  }

  return {
    status: 'valid',
    title,
    year,
  };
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

function hasUnsafeTitleCharacter(value: string): boolean {
  for (const character of value) {
    const code = character.codePointAt(0) ?? 0;

    if (character === '/' || character === '\\' || code < 32 || code === 127) {
      return true;
    }
  }

  return false;
}

function validateMovieIdentity(input: FileRenameInput): FileRenameInput {
  const originalTitle = input.originalTitle.trim();
  const maximumYear = new Date().getUTCFullYear() + 1;

  if (
    !originalTitle ||
    originalTitle === '.' ||
    originalTitle === '..' ||
    hasUnsafeTitleCharacter(originalTitle)
  ) {
    throw new AppError(
      'MOVIE_TITLE_INVALID',
      'Укажите допустимое оригинальное название фильма.',
      400,
    );
  }

  if (input.releaseYear < 1888 || input.releaseYear > maximumYear) {
    throw new AppError(
      'MOVIE_YEAR_INVALID',
      `Год выпуска должен быть от 1888 до ${maximumYear}.`,
      400,
    );
  }

  return {
    originalTitle,
    releaseYear: input.releaseYear,
  };
}

async function pathExists(path: string): Promise<boolean> {
  try {
    await stat(path);

    return true;
  } catch (error) {
    if (
      typeof error === 'object' &&
      error !== null &&
      'code' in error &&
      error.code === 'ENOENT'
    ) {
      return false;
    }

    throw error;
  }
}

function canonicalNameFromInput(input: FileRenameInput): string {
  return `${input.originalTitle} (${input.releaseYear})`;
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
    private mediaRoot: string,
    private readonly lifecycle: Lifecycle,
    private readonly metadataMatcher?: MovieMetadataMatcher,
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

  setMediaRoot(mediaRoot: string): void {
    this.mediaRoot = mediaRoot;
  }

  private async resolveMediaRoot(): Promise<string> {
    if (!this.mediaRoot) {
      throw new AppError(
        'MEDIA_NOT_CONFIGURED',
        'Каталог медиатеки не настроен. Укажите путь в настройках.',
        409,
      );
    }

    return realpath(this.mediaRoot);
  }

  readState(): LibraryState {
    const rows = this.sqlite
      .prepare(
        `
        SELECT f.id, f.relative_path AS relativePath,
          f.display_name AS displayName,
          f.original_file_name AS originalFileName,
          f.extension, f.structure_status AS structureStatus,
          f.size_bytes AS sizeBytes, f.modified_at AS modifiedAt,
          m.id AS movieId, m.original_title AS originalTitle,
          m.release_year AS releaseYear, m.backdrop_path AS backdropPath,
          m.imdb_id AS imdbId, m.localized_title AS localizedTitle,
          m.metadata_match_status AS metadataMatchStatus,
          m.metadata_match_locked AS metadataMatchLocked,
          m.metadata_checked_at AS metadataCheckedAt,
          m.metadata_error AS metadataError,
          m.original_language AS originalLanguage, m.overview,
          m.poster_path AS posterPath, m.runtime_minutes AS runtimeMinutes,
          m.tmdb_id AS tmdbId, m.vote_average AS voteAverage
        FROM media_files f
        LEFT JOIN movies m ON m.id = f.movie_id
        WHERE f.trashed_at IS NULL
        ORDER BY COALESCE(m.original_title, f.display_name) COLLATE NOCASE,
          f.relative_path COLLATE NOCASE
      `,
      )
      .all() as StoredFileRow[];

    return {
      files: rows.map((row) => this.mapFile(row)),
      mediaConfigured: Boolean(this.mediaRoot),
      scan: this.readLatestScan(),
      tmdbConfigured: this.metadataMatcher !== undefined,
    };
  }

  saveMovie(fileId: number, input: MovieInput): MediaFile {
    const title = input.originalTitle.trim();

    const maximumYear = new Date().getUTCFullYear() + 1;

    if (
      !title ||
      title === '.' ||
      title === '..' ||
      hasUnsafeTitleCharacter(title)
    ) {
      throw new AppError(
        'MOVIE_TITLE_INVALID',
        'Укажите допустимое оригинальное название фильма.',
        400,
      );
    }

    if (input.releaseYear < 1888 || input.releaseYear > maximumYear) {
      throw new AppError(
        'MOVIE_YEAR_INVALID',
        `Год выпуска должен быть от 1888 до ${maximumYear}.`,
        400,
      );
    }

    const file = this.sqlite
      .prepare('SELECT movie_id AS movieId FROM media_files WHERE id = ?')
      .get(fileId) as { movieId: number | null } | undefined;

    if (!file) {
      throw new AppError('MEDIA_FILE_NOT_FOUND', 'Файл не найден.', 404);
    }

    const now = Date.now();

    try {
      const transaction = this.sqlite.transaction(() => {
        let movieId = file.movieId;

        if (movieId === null) {
          const existing = this.sqlite
            .prepare(
              `
              SELECT id FROM movies
              WHERE original_title = ? COLLATE NOCASE AND release_year = ?
            `,
            )
            .get(title, input.releaseYear) as { id: number } | undefined;

          if (existing) {
            movieId = existing.id;
          } else {
            const result = this.sqlite
              .prepare(
                `
                INSERT INTO movies
                  (original_title, release_year, tmdb_id, imdb_id,
                    created_at, updated_at)
                VALUES (?, ?, ?, ?, ?, ?)
              `,
              )
              .run(
                title,
                input.releaseYear,
                input.tmdbId ?? null,
                input.imdbId ?? null,
                now,
                now,
              );
            movieId = Number(result.lastInsertRowid);
          }
        }

        this.sqlite
          .prepare(
            `
              UPDATE movies
            SET original_title = ?, release_year = ?, tmdb_id = ?,
                imdb_id = ?, metadata_match_status = ?,
                metadata_match_locked = ?, metadata_checked_at = ?,
                metadata_error = NULL, updated_at = ?
            WHERE id = ?
          `,
          )
          .run(
            title,
            input.releaseYear,
            input.tmdbId ?? null,
            input.imdbId ?? null,
            input.tmdbId || input.imdbId ? 'matched' : 'not_requested',
            input.tmdbId || input.imdbId ? 1 : 0,
            input.tmdbId || input.imdbId ? now : null,
            now,
            movieId,
          );

        this.sqlite
          .prepare('UPDATE media_files SET movie_id = ? WHERE id = ?')
          .run(movieId, fileId);
      });
      transaction();
    } catch (error) {
      if (error instanceof AppError) {
        throw error;
      }

      throw new AppError(
        'MOVIE_CONFLICT',
        'Фильм с такими названием, годом или внешним идентификатором уже существует.',
        409,
      );
    }

    const saved = this.readFile(fileId);

    if (!saved) {
      throw new AppError('MEDIA_FILE_NOT_FOUND', 'Файл не найден.', 404);
    }

    return saved;
  }

  async previewRename(
    fileId: number,
    input: FileRenameInput,
  ): Promise<FileRenamePreview> {
    const identity = validateMovieIdentity(input);
    const file = this.requireOperationFile(fileId, false);
    const canonicalName = canonicalNameFromInput(identity);
    const targetPath = `${canonicalName}/${canonicalName}${file.extension}`;
    const root = await this.resolveMediaRoot();
    const target = resolve(root, targetPath);
    const samePath = file.relativePath === targetPath;

    return {
      conflict: !samePath && (await pathExists(target)),
      currentPath: file.relativePath,
      targetPath,
    };
  }

  async renameFile(fileId: number, input: FileRenameInput): Promise<MediaFile> {
    const identity = validateMovieIdentity(input);
    const file = this.requireOperationFile(fileId, false);
    const preview = await this.previewRename(fileId, identity);

    if (preview.conflict) {
      throw new AppError(
        'MEDIA_FILE_CONFLICT',
        'Файл или каталог с итоговым именем уже существует.',
        409,
      );
    }

    const root = await this.resolveMediaRoot();
    const source = resolve(root, file.relativePath);
    const canonicalSource = await realpath(source);
    const target = resolve(root, preview.targetPath);

    if (!isInsideRoot(root, canonicalSource) || !isInsideRoot(root, target)) {
      throw new AppError(
        'PATH_OUTSIDE_MEDIA_ROOT',
        'Операция выходит за пределы медиатеки.',
        400,
      );
    }

    const sourceStat = await stat(canonicalSource);

    if (!sourceStat.isFile() || sourceStat.size !== file.sizeBytes) {
      throw new AppError(
        'MEDIA_FILE_CHANGED',
        'Файл изменился после сканирования. Запустите сканирование повторно.',
        409,
      );
    }

    const moved = file.relativePath !== preview.targetPath;

    if (moved) {
      await mkdir(dirname(target), {
        recursive: true,
      });
      await rename(canonicalSource, target);
    }

    try {
      const now = Date.now();
      const transaction = this.sqlite.transaction(() => {
        if (file.movieId === null) {
          throw new AppError(
            'MOVIE_NOT_FOUND',
            'Сначала создайте карточку фильма.',
            409,
          );
        }

        this.sqlite
          .prepare(
            `
            UPDATE movies
            SET original_title = ?, release_year = ?, updated_at = ?
            WHERE id = ?
          `,
          )
          .run(identity.originalTitle, identity.releaseYear, now, file.movieId);
        this.sqlite
          .prepare(
            `
            UPDATE media_files
            SET relative_path = ?, display_name = ?, original_file_name = ?,
              structure_status = 'valid', modified_at = ?, last_seen_at = ?
            WHERE id = ? AND trashed_at IS NULL
          `,
          )
          .run(
            preview.targetPath,
            canonicalNameFromInput(identity),
            basename(preview.targetPath),
            sourceStat.mtimeMs,
            now,
            fileId,
          );
      });
      transaction();
    } catch (error) {
      if (moved) {
        await mkdir(dirname(canonicalSource), {
          recursive: true,
        });
        await rename(target, canonicalSource);
      }

      if (error instanceof AppError) {
        throw error;
      }

      throw new AppError(
        'MEDIA_FILE_CONFLICT',
        'Не удалось сохранить новое имя: фильм с такими данными уже существует.',
        409,
      );
    }

    if (moved) {
      await this.removeEmptyParent(root, canonicalSource);
    }

    const saved = this.readFile(fileId);

    if (!saved) {
      throw new AppError('MEDIA_FILE_NOT_FOUND', 'Файл не найден.', 404);
    }

    return saved;
  }

  async moveToTrash(fileId: number): Promise<TrashState> {
    const file = this.requireOperationFile(fileId, false);
    const root = await this.resolveMediaRoot();
    const source = await realpath(resolve(root, file.relativePath));

    if (!isInsideRoot(root, source)) {
      throw new AppError(
        'PATH_OUTSIDE_MEDIA_ROOT',
        'Операция выходит за пределы медиатеки.',
        400,
      );
    }

    const sourceStat = await stat(source);

    if (!sourceStat.isFile() || sourceStat.size !== file.sizeBytes) {
      throw new AppError(
        'MEDIA_FILE_CHANGED',
        'Файл изменился после сканирования. Запустите сканирование повторно.',
        409,
      );
    }

    const trashedAt = Date.now();
    const trashRelativePath = `.reelshelf-trash/${file.id}-${trashedAt}/${basename(file.relativePath)}`;
    const target = resolve(root, trashRelativePath);
    await mkdir(dirname(target), {
      recursive: true,
    });
    await rename(source, target);

    try {
      this.sqlite
        .prepare(
          `
          UPDATE media_files
          SET original_relative_path = relative_path, relative_path = ?,
            trash_relative_path = ?, trashed_at = ?
          WHERE id = ? AND trashed_at IS NULL
        `,
        )
        .run(trashRelativePath, trashRelativePath, trashedAt, fileId);
    } catch (error) {
      await mkdir(dirname(source), {
        recursive: true,
      });
      await rename(target, source);
      throw error;
    }

    await this.removeEmptyParent(root, source);

    return this.readTrash();
  }

  readTrash(): TrashState {
    const rows = this.sqlite
      .prepare(
        `
        SELECT id, display_name AS displayName,
          original_relative_path AS originalRelativePath,
          size_bytes AS sizeBytes,
          trashed_at AS trashedAt
        FROM media_files
        WHERE trashed_at IS NOT NULL
        ORDER BY trashed_at DESC
      `,
      )
      .all() as Array<{
      displayName: string;
      id: number;
      originalRelativePath: string;
      sizeBytes: number;
      trashedAt: number;
    }>;

    return {
      files: rows.map((row) => {
        return {
          ...row,
          trashedAt: toIso(row.trashedAt),
        };
      }),
    };
  }

  async restoreFromTrash(fileId: number): Promise<MediaFile> {
    const file = this.requireOperationFile(fileId, true);

    if (!file.trashRelativePath) {
      throw new AppError(
        'TRASH_ITEM_NOT_FOUND',
        'Файл не найден в корзине.',
        404,
      );
    }

    const root = await this.resolveMediaRoot();
    const source = resolve(root, file.trashRelativePath);
    const target = resolve(root, file.originalRelativePath);

    if (await pathExists(target)) {
      throw new AppError(
        'MEDIA_FILE_CONFLICT',
        'Исходный путь уже занят. Освободите его перед восстановлением.',
        409,
      );
    }

    await mkdir(dirname(target), {
      recursive: true,
    });
    await rename(source, target);

    try {
      this.sqlite
        .prepare(
          `
          UPDATE media_files
          SET relative_path = original_relative_path,
            original_relative_path = NULL, trash_relative_path = NULL,
            trashed_at = NULL, last_seen_at = ?
          WHERE id = ? AND trashed_at IS NOT NULL
        `,
        )
        .run(Date.now(), fileId);
    } catch (error) {
      await mkdir(dirname(source), {
        recursive: true,
      });
      await rename(target, source);
      throw error;
    }

    await this.removeEmptyParent(root, source);

    const restored = this.readFile(fileId);

    if (!restored) {
      throw new AppError('MEDIA_FILE_NOT_FOUND', 'Файл не найден.', 404);
    }

    return restored;
  }

  async permanentlyDelete(fileId: number): Promise<void> {
    const file = this.requireOperationFile(fileId, true);

    if (!file.trashRelativePath) {
      throw new AppError(
        'TRASH_ITEM_NOT_FOUND',
        'Файл не найден в корзине.',
        404,
      );
    }

    const root = await this.resolveMediaRoot();
    const target = resolve(root, file.trashRelativePath);

    if (!isInsideRoot(resolve(root, '.reelshelf-trash'), target)) {
      throw new AppError(
        'PATH_OUTSIDE_TRASH',
        'Удаляемый файл находится за пределами корзины.',
        400,
      );
    }

    await rm(target, {
      force: false,
    });
    this.sqlite.prepare('DELETE FROM media_files WHERE id = ?').run(fileId);
    await this.removeEmptyParent(resolve(root, '.reelshelf-trash'), target);
  }

  startScan(trigger: LibraryScan['trigger']): number {
    if (!this.mediaRoot) {
      throw new AppError(
        'MEDIA_NOT_CONFIGURED',
        'Каталог медиатеки не настроен. Укажите путь в настройках.',
        409,
      );
    }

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
      if (!this.currentScan && this.mediaRoot) {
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
      const root = await this.resolveMediaRoot();
      await this.walkDirectory(root, root, discovered, failures, signal);
      this.reconcile(scanId, discovered, failures);

      if (this.metadataMatcher && !signal.aborted) {
        await this.metadataMatcher.matchPending(signal);
      }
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
        const canonical = parseCanonicalMediaPath(relativePath);
        const extension = extname(entry.name).toLowerCase();
        discovered.set(relativePath, {
          relativePath,
          displayName: basename(entry.name, extension),
          originalFileName: entry.name,
          extension,
          structureStatus: canonical.status,
          canonicalTitle: canonical.title,
          canonicalYear: canonical.year,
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
        SELECT f.id, f.relative_path AS relativePath,
          f.display_name AS displayName,
          f.original_file_name AS originalFileName,
          f.extension, f.structure_status AS structureStatus,
          f.size_bytes AS sizeBytes, f.modified_at AS modifiedAt,
          f.movie_id AS movieId, NULL AS originalTitle,
          NULL AS releaseYear, NULL AS tmdbId, NULL AS imdbId,
          NULL AS metadataMatchStatus, 0 AS metadataMatchLocked,
          NULL AS metadataCheckedAt, NULL AS metadataError
        FROM media_files f
        WHERE f.trashed_at IS NULL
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
        const canonicalMovieId =
          file.structureStatus === 'valid' &&
          file.canonicalTitle !== null &&
          file.canonicalYear !== null
            ? this.findOrCreateCanonicalMovie(
                file.canonicalTitle,
                file.canonicalYear,
                now,
              )
            : null;

        if (!previous) {
          this.sqlite
            .prepare(
              `
              INSERT INTO media_files
                (relative_path, display_name, original_file_name, extension,
                  structure_status, movie_id, size_bytes, modified_at,
                  discovered_at, last_seen_at)
              VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
            `,
            )
            .run(
              file.relativePath,
              file.displayName,
              file.originalFileName,
              file.extension,
              file.structureStatus,
              canonicalMovieId,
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
            SET display_name = ?, original_file_name = ?, extension = ?,
              structure_status = ?, movie_id = ?, size_bytes = ?,
              modified_at = ?, last_seen_at = ?
            WHERE id = ?
          `,
          )
          .run(
            file.displayName,
            file.originalFileName,
            file.extension,
            file.structureStatus,
            previous.movieId ?? canonicalMovieId,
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

  private findOrCreateCanonicalMovie(
    originalTitle: string,
    releaseYear: number,
    now: number,
  ): number {
    const existing = this.sqlite
      .prepare(
        `
        SELECT id FROM movies
        WHERE original_title = ? COLLATE NOCASE AND release_year = ?
      `,
      )
      .get(originalTitle, releaseYear) as { id: number } | undefined;

    if (existing) {
      return existing.id;
    }

    const result = this.sqlite
      .prepare(
        `
        INSERT INTO movies
          (original_title, release_year, tmdb_id, imdb_id,
            created_at, updated_at)
        VALUES (?, ?, NULL, NULL, ?, ?)
      `,
      )
      .run(originalTitle, releaseYear, now, now);

    return Number(result.lastInsertRowid);
  }

  readFile(fileId: number): MediaFile | undefined {
    const row = this.sqlite
      .prepare(
        `
        SELECT f.id, f.relative_path AS relativePath,
          f.display_name AS displayName,
          f.original_file_name AS originalFileName,
          f.extension, f.structure_status AS structureStatus,
          f.size_bytes AS sizeBytes, f.modified_at AS modifiedAt,
          m.id AS movieId, m.original_title AS originalTitle,
          m.release_year AS releaseYear, m.backdrop_path AS backdropPath,
          m.imdb_id AS imdbId, m.localized_title AS localizedTitle,
          m.metadata_match_status AS metadataMatchStatus,
          m.metadata_match_locked AS metadataMatchLocked,
          m.metadata_checked_at AS metadataCheckedAt,
          m.metadata_error AS metadataError,
          m.original_language AS originalLanguage, m.overview,
          m.poster_path AS posterPath, m.runtime_minutes AS runtimeMinutes,
          m.tmdb_id AS tmdbId, m.vote_average AS voteAverage
        FROM media_files f
        LEFT JOIN movies m ON m.id = f.movie_id
        WHERE f.id = ? AND f.trashed_at IS NULL
      `,
      )
      .get(fileId) as StoredFileRow | undefined;

    return row ? this.mapFile(row) : undefined;
  }

  private requireOperationFile(
    fileId: number,
    trashed: boolean,
  ): FileOperationRow {
    const row = this.sqlite
      .prepare(
        `
        SELECT id, display_name AS displayName, extension,
          modified_at AS modifiedAt, movie_id AS movieId,
          COALESCE(original_relative_path, relative_path)
            AS originalRelativePath,
          relative_path AS relativePath, size_bytes AS sizeBytes,
          trash_relative_path AS trashRelativePath,
          trashed_at AS trashedAt
        FROM media_files
        WHERE id = ? AND trashed_at ${trashed ? 'IS NOT NULL' : 'IS NULL'}
      `,
      )
      .get(fileId) as FileOperationRow | undefined;

    if (!row) {
      throw new AppError(
        trashed ? 'TRASH_ITEM_NOT_FOUND' : 'MEDIA_FILE_NOT_FOUND',
        trashed ? 'Файл не найден в корзине.' : 'Файл не найден.',
        404,
      );
    }

    return row;
  }

  private async removeEmptyParent(
    boundary: string,
    filePath: string,
  ): Promise<void> {
    const parent = dirname(filePath);

    if (parent === boundary || !isInsideRoot(boundary, parent)) {
      return;
    }

    try {
      await rmdir(parent);
    } catch (error) {
      if (
        typeof error === 'object' &&
        error !== null &&
        'code' in error &&
        (error.code === 'ENOENT' || error.code === 'ENOTEMPTY')
      ) {
        return;
      }

      throw error;
    }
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
      displayName: row.originalTitle ?? row.displayName,
      originalFileName: row.originalFileName,
      extension: row.extension,
      structureStatus: row.structureStatus,
      movie:
        row.movieId === null ||
        row.originalTitle === null ||
        row.releaseYear === null
          ? null
          : {
              backdropPath: row.backdropPath,
              id: row.movieId,
              imdbId: row.imdbId,
              localizedTitle: row.localizedTitle,
              metadataCheckedAt:
                row.metadataCheckedAt === null
                  ? null
                  : toIso(row.metadataCheckedAt),
              metadataError: row.metadataError,
              metadataMatchLocked: Boolean(row.metadataMatchLocked),
              metadataMatchStatus: row.metadataMatchStatus ?? 'not_requested',
              originalLanguage: row.originalLanguage,
              originalTitle: row.originalTitle,
              overview: row.overview,
              posterPath: row.posterPath,
              releaseYear: row.releaseYear,
              runtimeMinutes: row.runtimeMinutes,
              tmdbId: row.tmdbId,
              voteAverage: row.voteAverage,
            },
      sizeBytes: row.sizeBytes,
      modifiedAt: toIso(row.modifiedAt),
    };
  }
}

export function registerLibrary(
  app: FastifyInstance,
  sqlite: Database.Database,
  lifecycle: Lifecycle,
  settings: SettingsStore,
  metadataMatcher?: MovieMetadataMatcher,
): LibraryService {
  const library = new LibraryService(
    sqlite,
    settings.read().mediaPath ?? '',
    lifecycle,
    metadataMatcher,
  );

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

  app.put<{ Body: MovieInput; Params: MediaFileParams }>(
    '/api/library/files/:fileId/movie',
    {
      schema: {
        body: MovieInputSchema,
        params: MediaFileParamsSchema,
        response: {
          200: MediaFileSchema,
          400: ApiErrorSchema,
          404: ApiErrorSchema,
          409: ApiErrorSchema,
          500: ApiErrorSchema,
        },
      },
    },
    async (request) => {
      const saved = library.saveMovie(request.params.fileId, request.body);

      if (
        metadataMatcher &&
        saved.movie &&
        saved.movie.metadataMatchStatus === 'not_requested'
      ) {
        try {
          await metadataMatcher.search(saved.movie.id);
        } catch {
          /* Карточка сохранена; ошибка TMDB отражена в её статусе. */
        }
      }

      return library.readFile(saved.id) ?? saved;
    },
  );

  app.post<{ Body: FileRenameInput; Params: MediaFileParams }>(
    '/api/library/files/:fileId/rename/preview',
    {
      schema: {
        body: FileRenameInputSchema,
        params: MediaFileParamsSchema,
        response: {
          200: FileRenamePreviewSchema,
          400: ApiErrorSchema,
          404: ApiErrorSchema,
          500: ApiErrorSchema,
        },
      },
    },
    async (request) => {
      return library.previewRename(request.params.fileId, request.body);
    },
  );

  app.put<{ Body: FileRenameInput; Params: MediaFileParams }>(
    '/api/library/files/:fileId/rename',
    {
      schema: {
        body: FileRenameInputSchema,
        params: MediaFileParamsSchema,
        response: {
          200: MediaFileSchema,
          400: ApiErrorSchema,
          404: ApiErrorSchema,
          409: ApiErrorSchema,
          500: ApiErrorSchema,
        },
      },
    },
    async (request) => {
      return library.renameFile(request.params.fileId, request.body);
    },
  );

  app.delete<{ Params: MediaFileParams }>(
    '/api/library/files/:fileId',
    {
      schema: {
        params: MediaFileParamsSchema,
        response: {
          200: TrashStateSchema,
          400: ApiErrorSchema,
          404: ApiErrorSchema,
          409: ApiErrorSchema,
          500: ApiErrorSchema,
        },
      },
    },
    async (request) => {
      return library.moveToTrash(request.params.fileId);
    },
  );

  app.get(
    '/api/library/trash',
    {
      schema: {
        response: {
          200: TrashStateSchema,
          500: ApiErrorSchema,
        },
      },
    },
    async () => {
      return library.readTrash();
    },
  );

  app.post<{ Params: MediaFileParams }>(
    '/api/library/trash/:fileId/restore',
    {
      schema: {
        params: MediaFileParamsSchema,
        response: {
          200: MediaFileSchema,
          404: ApiErrorSchema,
          409: ApiErrorSchema,
          500: ApiErrorSchema,
        },
      },
    },
    async (request) => {
      return library.restoreFromTrash(request.params.fileId);
    },
  );

  app.delete<{ Params: MediaFileParams }>(
    '/api/library/trash/:fileId',
    {
      schema: {
        params: MediaFileParamsSchema,
        response: {
          200: DeleteResultSchema,
          404: ApiErrorSchema,
          500: ApiErrorSchema,
        },
      },
    },
    async (request) => {
      await library.permanentlyDelete(request.params.fileId);

      return {
        deleted: true as const,
      };
    },
  );

  app.post<{ Params: MovieParams }>(
    '/api/library/movies/:movieId/tmdb/search',
    {
      schema: {
        params: MovieParamsSchema,
        response: {
          200: TmdbSearchResultSchema,
          404: ApiErrorSchema,
          502: ApiErrorSchema,
          503: ApiErrorSchema,
        },
      },
    },
    async (request) => {
      if (!metadataMatcher) {
        throw new AppError(
          'TMDB_NOT_CONFIGURED',
          'Добавьте TMDB_API_TOKEN в настройки окружения.',
          503,
        );
      }

      return metadataMatcher.search(request.params.movieId, undefined, true);
    },
  );

  app.put<{ Body: TmdbMatchInput; Params: MovieParams }>(
    '/api/library/movies/:movieId/tmdb/match',
    {
      schema: {
        body: TmdbMatchInputSchema,
        params: MovieParamsSchema,
        response: {
          200: MovieSchema,
          404: ApiErrorSchema,
          409: ApiErrorSchema,
          502: ApiErrorSchema,
          503: ApiErrorSchema,
        },
      },
    },
    async (request) => {
      if (!metadataMatcher) {
        throw new AppError(
          'TMDB_NOT_CONFIGURED',
          'Добавьте TMDB_API_TOKEN в настройки окружения.',
          503,
        );
      }

      return metadataMatcher.select(
        request.params.movieId,
        request.body.tmdbId,
      );
    },
  );

  library.startPeriodic(settings.read().scanIntervalSeconds);

  return library;
}
