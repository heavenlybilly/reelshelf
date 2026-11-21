import { mkdirSync } from 'node:fs';
import { dirname } from 'node:path';
import Database from 'better-sqlite3';
import {
  drizzle,
  type BetterSQLite3Database,
} from 'drizzle-orm/better-sqlite3';
import { migrate } from 'drizzle-orm/better-sqlite3/migrator';
import { fileURLToPath } from 'node:url';
import * as schema from './schema.js';

interface DatabaseConnection {
  db: BetterSQLite3Database<typeof schema>;
  sqlite: Database.Database;
}

/**
 * Открывает SQLite и применяет миграции до обслуживания запросов.
 * При ошибке настройки или миграции соединение закрывается здесь;
 * при успехе ответственность за закрытие передаётся вызывающему коду.
 */
export function openDatabase(path: string): DatabaseConnection {
  if (path !== ':memory:') {
    mkdirSync(dirname(path), {
      recursive: true,
    });
  }

  const sqlite = new Database(path);

  try {
    /*
     * WAL уменьшает взаимную блокировку чтения и записи. Внешние ключи
     * включаем для каждого соединения: SQLite не включает их автоматически.
     */
    sqlite.pragma('journal_mode = WAL');
    sqlite.pragma('foreign_keys = ON');

    const db = drizzle(sqlite, {
      schema,
    });

    migrate(db, {
      migrationsFolder: fileURLToPath(
        new URL('../../drizzle/', import.meta.url),
      ),
    });

    return {
      db,
      sqlite,
    };
  } catch (error) {
    sqlite.close();
    throw error;
  }
}
