import { defineConfig } from '@playwright/test';

const port = process.env.E2E_PORT ?? '3100';
const externalBaseURL = process.env.E2E_BASE_URL;
const baseURL = externalBaseURL ?? `http://127.0.0.1:${port}`;
const setupSecret =
  process.env.E2E_SETUP_SECRET ?? 'e2e-setup-secret-value-2026';

export default defineConfig({
  testDir: './tests/e2e',
  use: {
    baseURL,
  },
  webServer: externalBaseURL
    ? undefined
    : {
        command: 'pnpm start',
        url: `${baseURL}/api/health`,
        reuseExistingServer: false,
        env: {
          AUTH_SECURE_COOKIES: 'false',
          DATABASE_PATH: `test-results/e2e-${process.pid}.sqlite`,
          HOST: '127.0.0.1',
          PORT: port,
          SESSION_TTL_SECONDS: '3600',
          SETUP_SECRET: setupSecret,
        },
      },
});
