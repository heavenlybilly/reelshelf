import { defineConfig } from '@playwright/test';

const port = process.env.E2E_PORT ?? '3100';
const baseURL = `http://127.0.0.1:${port}`;

export default defineConfig({
  testDir: './tests/e2e',
  use: {
    baseURL,
  },
  webServer: {
    command: 'pnpm --filter @reelshelf/server start',
    url: `${baseURL}/api/health`,
    reuseExistingServer: false,
    env: {
      DATABASE_PATH: 'data/e2e.sqlite',
      MEDIA_ROOT: 'data',
      MEDIA_ACCESS_MODE: 'read-only',
      HOST: '127.0.0.1',
      PORT: port,
    },
  },
});
