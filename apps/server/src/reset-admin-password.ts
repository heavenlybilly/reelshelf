import { existsSync } from 'node:fs';
import { resolve } from 'node:path';
import { AuthService } from './auth.js';
import { loadConfig, workspaceRoot } from './config.js';
import { openDatabase } from './db/index.js';
import { prepareDatabaseDirectory } from './storage.js';

const environmentFile = resolve(workspaceRoot, '.env');

if (existsSync(environmentFile)) {
  process.loadEnvFile(environmentFile);
}

const username = process.argv[2] ?? 'admin';
const password = process.env.RESET_ADMIN_PASSWORD;

if (!password || password.length < 12 || password.length > 256) {
  process.stderr.write(
    'Задайте RESET_ADMIN_PASSWORD длиной от 12 до 256 символов.\n',
  );
  process.exitCode = 1;
} else {
  try {
    const config = loadConfig();
    await prepareDatabaseDirectory(config.databasePath);
    const { sqlite } = openDatabase(config.databasePath);

    try {
      const auth = new AuthService(sqlite, {
        secureCookies: config.authSecureCookies,
        sessionTtlSeconds: config.sessionTtlSeconds,
        setupToken: config.adminSetupToken,
      });
      await auth.resetPassword(username, password);
      process.stdout.write(
        `Пароль администратора ${username} изменён. Все сессии отозваны.\n`,
      );
    } finally {
      sqlite.close();
    }
  } catch (error) {
    const message =
      error instanceof Error
        ? error.message
        : 'Не удалось изменить пароль администратора.';
    process.stderr.write(`${message}\n`);
    process.exitCode = 1;
  }
}
