import { existsSync } from 'node:fs';
import { resolve } from 'node:path';
import { defineConfig } from 'drizzle-kit';
import { loadConfig, workspaceRoot } from './src/config.js';

const environmentFile = resolve(workspaceRoot, '.env');

if (existsSync(environmentFile)) {
  process.loadEnvFile(environmentFile);
}

const config = loadConfig();

export default defineConfig({
  dialect: 'sqlite',
  schema: './src/db/schema.ts',
  out: './drizzle',
  dbCredentials: {
    url: config.databasePath,
  },
});
