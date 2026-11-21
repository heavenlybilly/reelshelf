import { existsSync } from 'node:fs';
import { resolve } from 'node:path';
import type { FastifyInstance } from 'fastify';
import { buildApp } from './app.js';
import { loadConfig, workspaceRoot } from './config.js';
import { Lifecycle } from './lifecycle.js';

let app: FastifyInstance | undefined;
const lifecycle = new Lifecycle();
let isShuttingDown = false;
let shutdownTimeoutMs = 10000;

async function shutdown(): Promise<void> {
  if (isShuttingDown || !app) {
    return;
  }

  isShuttingDown = true;
  const server = app;

  /*
   * Сначала помечаем остановку и отменяем фоновые задачи. База закрывается
   * только после их завершения через preClose/onClose. Если операция
   * игнорирует отмену, ограничиваем ожидание, чтобы контейнер не зависал.
   */
  const deadline = setTimeout(() => {
    server.log.error('Истекло время корректного завершения сервера.');
    process.exit(1);
  }, shutdownTimeoutMs);

  try {
    const drained = lifecycle.stop();
    await server.close();
    await drained;
  } catch {
    server.log.error('Не удалось корректно завершить сервер.');
    process.exitCode = 1;
  } finally {
    clearTimeout(deadline);
  }
}

try {
  const environmentFile = resolve(workspaceRoot, '.env');

  /* Переменные процесса имеют приоритет над .env, в том числе в Docker. */
  if (existsSync(environmentFile)) {
    process.loadEnvFile(environmentFile);
  }

  const config = loadConfig();
  shutdownTimeoutMs = config.shutdownTimeoutMs;
  app = await buildApp({
    ...config,
    logger: true,
    lifecycle,
  });

  for (const signal of ['SIGINT', 'SIGTERM']) {
    process.once(signal, () => {
      void shutdown();
    });
  }

  await app.listen({
    host: config.host,
    port: config.port,
  });
} catch (error) {
  /* Ошибки собственных модулей безопасны; системный вывод не раскрывает env. */
  const message =
    error instanceof Error && !('errno' in error)
      ? error.message
      : 'Не удалось открыть сетевой порт. Проверьте HOST и PORT.';
  process.stderr.write(`Ошибка запуска: ${message}\n`);
  process.exitCode = 1;
  await shutdown();
}
