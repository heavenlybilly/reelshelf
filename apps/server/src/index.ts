import { buildApp } from './app.js';
import { loadConfig } from './config.js';

const config = loadConfig();
const app = await buildApp({
  databasePath: config.databasePath,
  staticRoot: config.staticRoot,
  logger: true,
});

let isShuttingDown = false;

/*
 * SIGINT и SIGTERM могут прийти последовательно. Закрываем сервер один раз:
 * Fastify завершает запросы и вызывает onClose для SQLite. Ошибка закрытия
 * должна быть зарегистрирована, а не стать необработанным отказом Promise.
 */
async function shutdown(): Promise<void> {
  if (isShuttingDown) {
    return;
  }

  isShuttingDown = true;

  try {
    await app.close();
  } catch (error) {
    app.log.error(error, 'Не удалось корректно завершить сервер.');
    process.exitCode = 1;
  }
}

for (const signal of ['SIGINT', 'SIGTERM']) {
  process.once(signal, () => {
    void shutdown();
  });
}

try {
  await app.listen({
    host: config.host,
    port: config.port,
  });
} catch (error) {
  app.log.error(error, 'Не удалось запустить сервер.');
  process.exitCode = 1;
  await shutdown();
}
