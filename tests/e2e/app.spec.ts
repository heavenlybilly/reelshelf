import { test, expect } from '@playwright/test';

test('navigation and live API health', async ({ page }) => {
  await page.goto('/');
  await expect(
    page.getByRole('heading', {
      name: 'Библиотека',
      exact: true,
    }),
  ).toBeVisible();
  await page
    .getByRole('link', {
      name: 'Настройки',
      exact: true,
    })
    .click();
  await expect(page.getByText('API доступен. SQLite работает.')).toBeVisible();
  await page.reload();
  await expect(
    page.getByRole('heading', {
      name: 'Настройки',
      exact: true,
    }),
  ).toBeVisible();
});

test('library fits desktop and mobile screens', async ({ page }) => {
  await page.setViewportSize({
    width: 1440,
    height: 1080,
  });
  await page.goto('/');
  await expect(
    page.getByRole('heading', {
      name: 'Библиотека',
      exact: true,
    }),
  ).toBeVisible();
  await page.screenshot({
    path: 'test-results/library-desktop.png',
    fullPage: true,
  });

  await page.setViewportSize({
    width: 390,
    height: 844,
  });
  await expect(
    page.getByRole('link', {
      name: 'Открыть настройки',
    }),
  ).toBeVisible();
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth,
    ),
  ).toBe(true);
  await page.screenshot({
    path: 'test-results/library-mobile.png',
    fullPage: true,
  });
  await page
    .getByRole('link', {
      name: 'Открыть настройки',
    })
    .click();
  await expect(page.getByText('API доступен. SQLite работает.')).toBeVisible();
});

test('shows unavailable media alongside database health', async ({ page }) => {
  await page.route('**/api/health/ready', async (route) => {
    await route.fulfill({
      status: 503,
      json: {
        status: 'not_ready',
        database: 'ok',
        media: {
          status: 'error',
          code: 'MEDIA_NOT_FOUND',
          message: 'Каталог медиатеки не найден.',
        },
        shuttingDown: false,
      },
    });
  });
  await page.goto('/settings');
  await expect(page.getByText('Каталог медиатеки не найден.')).toBeVisible();
  await expect(page.getByText('API доступен. SQLite работает.')).toBeVisible();
});
