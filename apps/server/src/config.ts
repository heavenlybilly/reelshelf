import { existsSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

interface ServerConfig {
  databasePath: string;
  host: string;
  port: number;
  staticRoot?: string;
}

/**
 * Разрешает относительные пути от корня приложения, а не от текущего cwd.
 * Одинаковая структура каталогов в dev и Docker позволяет запускать сервер
 * из корня репозитория и через фильтр workspace без смены расположения базы.
 */
export function loadConfig(): ServerConfig {
  const workspaceRoot = fileURLToPath(new URL('../../../', import.meta.url));
  const staticRoot = resolve(workspaceRoot, 'apps/web/dist');
  const port = Number(process.env.PORT ?? 3000);
  const host = process.env.HOST ?? '127.0.0.1';

  if (!Number.isInteger(port) || port < 1 || port > 65535) {
    throw new Error('PORT должен быть целым числом от 1 до 65535.');
  }

  if (host.trim().length === 0) {
    throw new Error('HOST не должен быть пустым.');
  }

  const config: ServerConfig = {
    databasePath: resolve(
      workspaceRoot,
      process.env.DATABASE_PATH ?? 'data/reelshelf.sqlite',
    ),
    host,
    port,
  };

  /*
   * В dev фронтенд обслуживает Vite. Отсутствие его production-сборки
   * не мешает запуску API; статические файлы подключаем только при наличии.
   */
  if (existsSync(staticRoot)) {
    config.staticRoot = staticRoot;
  }

  return config;
}
