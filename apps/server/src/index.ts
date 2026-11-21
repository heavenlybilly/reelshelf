import { existsSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { buildApp } from './app.js';

const workspaceRoot = fileURLToPath(new URL('../../../', import.meta.url));
const staticRoot = resolve(workspaceRoot, 'apps/web/dist');
const app = await buildApp({
  databasePath: resolve(
    workspaceRoot,
    process.env.DATABASE_PATH ?? 'data/reelshelf.sqlite',
  ),
  ...(existsSync(staticRoot)
    ? {
        staticRoot,
      }
    : {}),
  logger: true,
});

for (const signal of ['SIGINT', 'SIGTERM']) {
  process.once(signal, () => {
    void app.close();
  });
}

try {
  await app.listen({
    host: process.env.HOST ?? '127.0.0.1',
    port: Number(process.env.PORT ?? 3000),
  });
} catch (error) {
  app.log.error(error);
  await app.close();
  process.exitCode = 1;
}
