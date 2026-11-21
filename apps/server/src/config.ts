import { existsSync } from 'node:fs';
import { isIP } from 'node:net';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

export interface ServerConfig {
  adminSetupToken?: string;
  authSecureCookies: boolean;
  databasePath: string;
  host: string;
  logLevel: 'debug' | 'info' | 'warn' | 'error' | 'silent';
  port: number;
  transmissionPassword?: string;
  transmissionTimeoutMs: number;
  transmissionUrl?: string;
  transmissionUsername?: string;
  shutdownTimeoutMs: number;
  sessionTtlSeconds: number;
  staticRoot?: string;
  tmdbApiToken?: string;
  tmdbLanguage: string;
  tmdbTimeoutMs: number;
}

function readBoolean(
  environment: NodeJS.ProcessEnv,
  name: string,
  fallback: boolean,
): boolean {
  const value = environment[name] ?? String(fallback);

  if (value !== 'true' && value !== 'false') {
    throw new Error(`${name}: допустимы true и false.`);
  }

  return value === 'true';
}

export const workspaceRoot = fileURLToPath(
  new URL('../../../', import.meta.url),
);

function readText(
  environment: NodeJS.ProcessEnv,
  name: string,
  fallback: string,
): string {
  const value = environment[name] ?? fallback;

  if (value.trim().length === 0) {
    throw new Error(`${name}: значение не должно быть пустым.`);
  }

  return value;
}

function readInteger(
  environment: NodeJS.ProcessEnv,
  name: string,
  fallback: number,
  min: number,
  max: number,
): number {
  const text = readText(environment, name, String(fallback));
  const value = Number(text);

  if (
    !/^\d+$/.test(text) ||
    !Number.isSafeInteger(value) ||
    value < min ||
    value > max
  ) {
    throw new Error(`${name}: требуется целое число от ${min} до ${max}.`);
  }

  return value;
}

/**
 * Чистая проверка конфигурации: ошибки содержат имя параметра, но не его
 * значение. Относительные пути разрешаются от корня проекта независимо
 * от cwd. Чтение .env выполняет точка входа, тесты передают отдельный объект.
 */
export function loadConfig(
  environment: NodeJS.ProcessEnv = process.env,
  root: string = workspaceRoot,
): ServerConfig {
  const host = readText(environment, 'HOST', '127.0.0.1');
  const logLevel = readText(environment, 'LOG_LEVEL', 'info');

  if (
    isIP(host) === 0 &&
    !/^(?=.{1,253}$)[a-zA-Z0-9]+(?:[.-][a-zA-Z0-9]+)*$/.test(host)
  ) {
    throw new Error(
      'HOST: требуется IP-адрес или имя хоста без протокола и порта.',
    );
  }

  if (!['debug', 'info', 'warn', 'error', 'silent'].includes(logLevel)) {
    throw new Error('LOG_LEVEL: допустимы debug, info, warn, error и silent.');
  }

  let transmissionUrl: string | undefined;

  if (environment.TRANSMISSION_URL !== undefined) {
    try {
      const url = new URL(environment.TRANSMISSION_URL);

      if (
        !['http:', 'https:'].includes(url.protocol) ||
        url.username ||
        url.password
      ) {
        throw new Error();
      }

      transmissionUrl = url.toString();
    } catch {
      throw new Error(
        'TRANSMISSION_URL: требуется HTTP(S) URL без учётных данных.',
      );
    }
  }

  const transmissionUsername =
    environment.TRANSMISSION_USERNAME?.trim() || undefined;
  const transmissionPassword =
    environment.TRANSMISSION_PASSWORD?.trim() || undefined;

  if (Boolean(transmissionUsername) !== Boolean(transmissionPassword)) {
    throw new Error(
      'TRANSMISSION_USERNAME и TRANSMISSION_PASSWORD: укажите оба значения.',
    );
  }

  const config: ServerConfig = {
    adminSetupToken: environment.ADMIN_SETUP_TOKEN?.trim() || undefined,
    authSecureCookies: readBoolean(environment, 'AUTH_SECURE_COOKIES', false),
    databasePath: resolve(
      root,
      readText(environment, 'DATABASE_PATH', './data/reelshelf.sqlite'),
    ),
    host,
    logLevel: logLevel as ServerConfig['logLevel'],
    port: readInteger(environment, 'PORT', 3000, 1, 65535),
    transmissionPassword,
    transmissionTimeoutMs: readInteger(
      environment,
      'TRANSMISSION_TIMEOUT_MS',
      5000,
      500,
      30000,
    ),
    transmissionUrl,
    transmissionUsername,
    shutdownTimeoutMs: readInteger(
      environment,
      'SHUTDOWN_TIMEOUT_MS',
      10000,
      100,
      120000,
    ),
    sessionTtlSeconds: readInteger(
      environment,
      'SESSION_TTL_SECONDS',
      604800,
      300,
      2592000,
    ),
    tmdbApiToken: environment.TMDB_API_TOKEN?.trim() || undefined,
    tmdbLanguage: readText(environment, 'TMDB_LANGUAGE', 'ru-RU'),
    tmdbTimeoutMs: readInteger(
      environment,
      'TMDB_TIMEOUT_MS',
      5000,
      500,
      30000,
    ),
  };

  if (!/^[a-z]{2}-[A-Z]{2}$/.test(config.tmdbLanguage)) {
    throw new Error('TMDB_LANGUAGE: требуется формат языка xx-XX.');
  }

  if (
    config.adminSetupToken !== undefined &&
    config.adminSetupToken.length < 24
  ) {
    throw new Error('ADMIN_SETUP_TOKEN: требуется не менее 24 символов.');
  }
  const staticRoot = resolve(root, 'apps/web/dist');

  if (existsSync(staticRoot)) {
    config.staticRoot = staticRoot;
  }

  return config;
}
