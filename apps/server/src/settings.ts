import type Database from 'better-sqlite3';
import type { Settings } from '@reelshelf/contracts';
import { AppError } from './errors.js';

/**
 * Одна строка хранит несекретные настройки. Версия схемы описывает формат,
 * revision — изменение значений. Неизвестную будущую версию не затираем:
 * это защищает данные при случайном запуске старого образа приложения.
 */
export class SettingsStore {
  constructor(private readonly sqlite: Database.Database) {
    sqlite
      .prepare(
        `
      INSERT OR IGNORE INTO app_settings
        (id, schema_version, revision, scan_interval_seconds)
      VALUES (1, 1, 1, 300)
    `,
      )
      .run();
    this.read();
  }

  read(): Settings {
    const row = this.sqlite
      .prepare(
        `
      SELECT schema_version AS schemaVersion, revision,
        scan_interval_seconds AS scanIntervalSeconds,
        media_path AS mediaPath
      FROM app_settings WHERE id = 1
    `,
      )
      .get() as Settings | undefined;

    if (!row || row.schemaVersion !== 1) {
      throw new AppError(
        'SETTINGS_VERSION_UNSUPPORTED',
        'Версия настроек не поддерживается этим приложением.',
      );
    }

    if (
      !Number.isInteger(row.revision) ||
      row.revision < 1 ||
      !Number.isInteger(row.scanIntervalSeconds) ||
      row.scanIntervalSeconds < 0 ||
      row.scanIntervalSeconds > 86400
    ) {
      throw new AppError(
        'SETTINGS_INVALID',
        'Сохранённые настройки повреждены.',
      );
    }

    return row;
  }

  updateMediaPath(mediaPath: string, expectedRevision: number): Settings {
    const result = this.sqlite
      .prepare(
        `
      UPDATE app_settings
      SET media_path = ?, revision = revision + 1
      WHERE id = 1 AND revision = ? AND schema_version = 1
    `,
      )
      .run(mediaPath, expectedRevision);

    if (result.changes !== 1) {
      throw new AppError(
        'SETTINGS_CONFLICT',
        'Настройки уже изменены. Обновите данные.',
        409,
      );
    }

    return this.read();
  }

  /**
   * Оптимистическая блокировка не позволяет перезаписать более новые
   * настройки. HTTP-изменение будет открыто после реализации авторизации.
   */
  updateScanInterval(
    scanIntervalSeconds: number,
    expectedRevision: number,
  ): Settings {
    if (
      !Number.isInteger(scanIntervalSeconds) ||
      scanIntervalSeconds < 0 ||
      scanIntervalSeconds > 86400
    ) {
      throw new AppError(
        'SETTINGS_INVALID',
        'Интервал сканирования должен быть целым числом от 0 до 86400.',
        400,
      );
    }

    const result = this.sqlite
      .prepare(
        `
      UPDATE app_settings
      SET scan_interval_seconds = ?, revision = revision + 1
      WHERE id = 1 AND revision = ? AND schema_version = 1
    `,
      )
      .run(scanIntervalSeconds, expectedRevision);

    if (result.changes !== 1) {
      throw new AppError(
        'SETTINGS_CONFLICT',
        'Настройки уже изменены. Обновите данные.',
        409,
      );
    }

    return this.read();
  }
}
