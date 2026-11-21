import { constants } from 'node:fs';
import { access, mkdir, stat } from 'node:fs/promises';
import { dirname } from 'node:path';
import type { MediaCheck } from '@reelshelf/contracts';
import { AppError } from './errors.js';

export async function prepareDatabaseDirectory(
  databasePath: string,
): Promise<void> {
  if (databasePath === ':memory:') {
    return;
  }

  try {
    const directory = dirname(databasePath);
    await mkdir(directory, {
      recursive: true,
    });
    await access(directory, constants.R_OK | constants.W_OK | constants.X_OK);

    try {
      const metadata = await stat(databasePath);

      if (!metadata.isFile()) {
        throw new Error('Expected database file');
      }

      await access(databasePath, constants.R_OK | constants.W_OK);
    } catch (error) {
      if (
        !(error instanceof Error) ||
        !('code' in error) ||
        error.code !== 'ENOENT'
      ) {
        throw error;
      }
    }
  } catch {
    throw new AppError(
      'DATABASE_UNAVAILABLE',
      'DATABASE_PATH: база или её каталог недоступны для чтения и записи.',
    );
  }
}

/**
 * Каталог медиатеки никогда не создаём автоматически: пустая локальная
 * папка могла бы скрыть отключённый NAS. Проверяем доступ при каждом
 * запросе готовности, чтобы отражать отключение и восстановление тома.
 * Это диагностика прав, не гарантия будущей операции: её проверки будут
 * выполняться отдельно непосредственно перед изменением файлов.
 */
export async function checkMediaDirectory(
  mediaRoot: string,
  mode: 'read-only' | 'read-write',
): Promise<MediaCheck> {
  try {
    const metadata = await stat(mediaRoot);

    if (!metadata.isDirectory()) {
      return {
        status: 'error',
        code: 'MEDIA_NOT_DIRECTORY',
        message: 'MEDIA_ROOT должен указывать на каталог.',
      };
    }

    let permissions = constants.R_OK | constants.X_OK;

    if (mode === 'read-write') {
      permissions |= constants.W_OK;
    }

    await access(mediaRoot, permissions);

    return {
      status: 'ok',
      code: 'MEDIA_AVAILABLE',
      message: 'Каталог медиатеки доступен.',
    };
  } catch (error) {
    let code = 'MEDIA_UNAVAILABLE';
    let message = 'Каталог медиатеки недоступен.';

    if (error instanceof Error && 'code' in error) {
      if (error.code === 'ENOENT') {
        code = 'MEDIA_NOT_FOUND';
        message =
          'Каталог медиатеки не найден. Проверьте MEDIA_ROOT и подключение тома.';
      } else if (error.code === 'EACCES' || error.code === 'EPERM') {
        code = 'MEDIA_ACCESS_DENIED';
        message = 'Недостаточно прав доступа к каталогу медиатеки.';
      }
    }

    return {
      status: 'error',
      code,
      message,
    };
  }
}
