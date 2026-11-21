import { constants } from 'node:fs';
import { access, mkdir, realpath, stat } from 'node:fs/promises';
import { dirname, isAbsolute, parse } from 'node:path';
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
  mediaRoot: string | null,
): Promise<MediaCheck> {
  if (!mediaRoot) {
    return {
      status: 'error',
      code: 'MEDIA_NOT_CONFIGURED',
      message: 'Каталог медиатеки не настроен. Укажите путь в настройках.',
    };
  }

  try {
    const metadata = await stat(mediaRoot);

    if (!metadata.isDirectory()) {
      return {
        status: 'error',
        code: 'MEDIA_NOT_DIRECTORY',
        message: 'Выбранный путь должен указывать на каталог.',
      };
    }

    await access(mediaRoot, constants.R_OK | constants.W_OK | constants.X_OK);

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
        message = 'Каталог медиатеки не найден.';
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

export async function resolveMediaDirectory(
  mediaPath: string,
): Promise<string> {
  const candidate = mediaPath.trim();

  if (!isAbsolute(candidate)) {
    throw new AppError(
      'MEDIA_PATH_NOT_ABSOLUTE',
      'Укажите абсолютный путь к каталогу медиатеки.',
      400,
    );
  }

  const canonicalPath = await realpath(candidate).catch(() => candidate);

  if (canonicalPath === parse(canonicalPath).root) {
    throw new AppError(
      'MEDIA_PATH_UNSAFE',
      'Корень файловой системы нельзя использовать как медиатеку.',
      400,
    );
  }

  const check = await checkMediaDirectory(canonicalPath);

  if (check.status === 'error') {
    throw new AppError(check.code, check.message, 400);
  }

  return canonicalPath;
}
