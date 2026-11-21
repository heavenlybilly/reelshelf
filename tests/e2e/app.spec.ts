import { test, expect } from '@playwright/test';

const credentials = {
  password: 'e2e secure password value',
  username: 'admin',
};

test.describe.configure({
  mode: 'serial',
});

test.beforeEach(async ({ page }, testInfo) => {
  if (testInfo.title === 'initial setup creates the administrator') {
    return;
  }

  const status = await page.request.get('/api/auth/status');
  const auth = await status.json();

  if (auth.setupRequired) {
    await page.request.post('/api/auth/setup', {
      data: {
        ...credentials,
        setupToken: 'e2e-setup-token-with-32-characters',
      },
    });
  } else if (!auth.authenticated) {
    await page.request.post('/api/auth/login', {
      data: credentials,
    });
  }
});

test('initial setup creates the administrator', async ({ page }) => {
  await page.goto('/');
  await expect(page).toHaveURL(/\/setup$/);
  await page.getByLabel('Имя пользователя').fill(credentials.username);
  await page.getByLabel('Пароль').fill(credentials.password);
  await page
    .getByLabel('Код первоначальной настройки')
    .fill('e2e-setup-token-with-32-characters');
  await page
    .getByRole('button', {
      name: 'Создать администратора',
    })
    .click();
  await expect(page).toHaveURL(/\/$/);
  await expect(
    page.getByRole('heading', {
      exact: true,
      name: 'Библиотека',
    }),
  ).toBeVisible();
});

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
    page.getByRole('button', {
      name: 'Сканировать',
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
      exact: true,
      name: 'Настройки',
    })
    .click();
  await expect(page.getByText('API доступен. SQLite работает.')).toBeVisible();
});

test('manual scan updates the library status', async ({ page }) => {
  await page.goto('/');
  await page
    .getByRole('button', {
      name: 'Сканировать',
    })
    .click();
  await expect(page.getByText(/Найдено файлов: \d+/)).toBeVisible();
  await expect(
    page.getByRole('button', {
      name: 'Сканировать',
    }),
  ).toBeEnabled();
});

test('finds a movie and opens its details', async ({ page }) => {
  await page.route('**/api/library', async (route) => {
    await route.fulfill({
      json: {
        files: [
          {
            displayName: 'The Matrix',
            extension: '.mkv',
            id: 901,
            modifiedAt: '2026-11-21T10:00:00.000Z',
            movie: {
              id: 501,
              imdbId: null,
              metadataCheckedAt: null,
              metadataError: null,
              metadataMatchLocked: false,
              metadataMatchStatus: 'not_requested',
              originalTitle: 'The Matrix',
              releaseYear: 1999,
              tmdbId: null,
            },
            originalFileName: 'The Matrix (1999).mkv',
            relativePath: 'The Matrix (1999)/The Matrix (1999).mkv',
            sizeBytes: 2048,
            structureStatus: 'valid',
          },
          {
            displayName: 'unknown.release',
            extension: '.mp4',
            id: 902,
            modifiedAt: '2026-11-20T10:00:00.000Z',
            movie: null,
            originalFileName: 'unknown.release.mp4',
            relativePath: 'downloads/unknown.release.mp4',
            sizeBytes: 1024,
            structureStatus: 'unmatched',
          },
        ],
        mediaConfigured: true,
        scan: null,
        tmdbConfigured: true,
      },
      status: 200,
    });
  });
  await page.route('**/api/library/movies/501/tmdb/search', async (route) => {
    await route.fulfill({
      json: {
        candidates: [
          {
            originalLanguage: 'en',
            originalTitle: 'The Matrix',
            releaseYear: 1999,
            title: 'Матрица',
            tmdbId: 603,
          },
        ],
        movie: {
          id: 501,
          imdbId: null,
          metadataCheckedAt: '2026-11-21T10:00:00.000Z',
          metadataError: null,
          metadataMatchLocked: false,
          metadataMatchStatus: 'needs_review',
          originalTitle: 'The Matrix',
          releaseYear: 1999,
          tmdbId: null,
        },
        status: 'needs_review',
      },
      status: 200,
    });
  });
  await page.route('**/api/library/movies/501/tmdb/match', async (route) => {
    await route.fulfill({
      json: {
        id: 501,
        imdbId: 'tt0133093',
        metadataCheckedAt: '2026-11-21T10:00:00.000Z',
        metadataError: null,
        metadataMatchLocked: true,
        metadataMatchStatus: 'matched',
        originalTitle: 'The Matrix',
        releaseYear: 1999,
        tmdbId: 603,
      },
      status: 200,
    });
  });
  await page.goto('/');
  await page.getByPlaceholder('Название или имя файла').fill('Matrix');
  const movieRow = page.getByRole('button', {
    name: /The Matrix \(1999\)/,
  });
  await expect(movieRow).toBeVisible();
  await expect(
    page.getByText('unknown.release', {
      exact: true,
    }),
  ).toBeHidden();
  await movieRow.click();
  await expect(
    page.getByRole('complementary', {
      name: 'Сведения о файле',
    }),
  ).toBeVisible();
  await expect(page.getByLabel('Оригинальное название')).toHaveValue(
    'The Matrix',
  );
  await expect(page.getByLabel('Год выпуска')).toHaveValue('1999');
  await page
    .getByRole('button', {
      name: 'Найти',
    })
    .click();
  await expect(page.getByText('Матрица')).toBeVisible();
  await page
    .getByRole('button', {
      name: /The Matrix Матрица 1999/,
    })
    .click();
  await expect(page.getByText('TMDB 603')).toBeVisible();
  await expect(page.getByText('IMDb tt0133093')).toBeVisible();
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

test('logout protects pages and login restores access', async ({ page }) => {
  await page.goto('/');
  await page
    .getByRole('button', {
      name: /Выйти/,
    })
    .click();
  await expect(page).toHaveURL(/\/login$/);
  await expect(
    page.getByRole('heading', {
      name: 'Вход',
    }),
  ).toBeVisible();
  await page.getByLabel('Имя пользователя').fill(credentials.username);
  await page.getByLabel('Пароль').fill(credentials.password);
  await page
    .getByRole('button', {
      name: 'Войти',
    })
    .click();
  await expect(page).toHaveURL(/\/$/);
  await expect(
    page.getByRole('heading', {
      name: 'Библиотека',
      exact: true,
    }),
  ).toBeVisible();
});
