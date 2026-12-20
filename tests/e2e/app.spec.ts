import { test, expect } from '@playwright/test';

const setupSecret =
  process.env.E2E_SETUP_SECRET ?? 'e2e-setup-secret-value-2026';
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
        setupSecret,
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
  await page.getByLabel('Секрет первичной настройки').fill(setupSecret);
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
    page.getByRole('link', {
      name: 'Настроить медиатеку',
    }),
  ).toBeVisible();
  const overflowingElements = await page.evaluate(() =>
    [...document.querySelectorAll<HTMLElement>('body *')]
      .filter(
        (element) => element.getBoundingClientRect().right > window.innerWidth,
      )
      .map((element) => ({
        className: element.className,
        right: Math.round(element.getBoundingClientRect().right),
        tag: element.tagName,
      }))
      .slice(0, 10),
  );
  expect(overflowingElements).toEqual([]);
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

test('previews torrent files and starts a download regardless of reported free space', async ({ page }) => {
  await page.route('**/api/downloads', async (route) => {
    if (route.request().method() === 'POST') {
      await route.fulfill({
        json: {
          success: true,
        },
        status: 201,
      });

      return;
    }
    await route.fulfill({
      json: {
        connection: {
          freeSpaceBytes: 0,
          message: 'Transmission подключён.',
          staleSince: null,
          status: 'connected',
          version: '4.1.4',
        },
        torrents: [],
      },
      status: 200,
    });
  });
  await page.route('**/api/downloads/preview', async (route) => {
    await route.fulfill({
      json: {
        files: [
          {
            index: 0,
            isVideo: true,
            name: 'release/movie.mkv',
            sizeBytes: 2_147_483_648,
          },
          {
            index: 1,
            isVideo: false,
            name: 'release/readme.txt',
            sizeBytes: 1024,
          },
        ],
        infoHash: 'a'.repeat(40),
        name: 'release',
        suggestedFileIndex: 0,
        totalSizeBytes: 2_147_484_672,
      },
      status: 200,
    });
  });

  await page.goto('/downloads');
  await page
    .getByRole('button', {
      name: 'Добавить фильм',
    })
    .first()
    .click();
  await page.getByLabel('Оригинальное название').fill('Example Movie');
  await page.getByLabel('Год').fill('2026');
  await page.locator('input[type="file"]').setInputFiles({
    buffer: Buffer.from('torrent'),
    mimeType: 'application/x-bittorrent',
    name: 'example.torrent',
  });

  await expect(
    page
      .getByText('release/movie.mkv', {
        exact: true,
      })
      .first(),
  ).toBeVisible();
  await expect(page.getByText('release/readme.txt')).toBeVisible();
  await expect(page.getByText('Example Movie (2026).ext')).toBeVisible();
  await expect(
    page.getByRole('button', {
      name: 'Начать загрузку',
    }),
  ).toBeEnabled();
  await page.screenshot({
    fullPage: true,
    path: 'test-results/download-preview.png',
  });
  const added = page.waitForRequest(
    (request) =>
      request.url().endsWith('/api/downloads') && request.method() === 'POST',
  );
  await page
    .getByRole('button', {
      name: 'Начать загрузку',
    })
    .click();
  await added;
});

test('shows one state when the queue fails', async ({ page }) => {
  await page.route('**/api/downloads', (route) =>
    route.fulfill({
      json: null,
    }),
  );
  await page.goto('/downloads');
  await expect(
    page.getByText('Сервер вернул неизвестный формат загрузок.'),
  ).toBeVisible();
  await expect(page.locator('.download-empty')).toHaveCount(1);
  await expect(page.getByText('Очередь пуста')).toHaveCount(0);
  await expect(page.getByText('Подключение не настроено')).toHaveCount(0);

  await page.unroute('**/api/downloads');
  await page.route('**/api/downloads', (route) =>
    route.fulfill({
      json: {
        connection: {
          message: 'Transmission временно недоступен.',
          staleSince: '2026-12-13T19:00:00.000Z',
          status: 'unavailable',
          version: null,
        },
        torrents: [],
      },
    }),
  );
  const refresh = page.getByRole('button', {
    name: 'Обновить список загрузок',
  });
  await refresh.click();
  await expect(
    page.getByText('Transmission временно недоступен.'),
  ).toBeVisible();
  await expect(page.locator('.download-empty')).toHaveCount(1);
  await expect(page.getByText('Очередь пуста')).toHaveCount(0);
});

test('settings stay clear on desktop and mobile', async ({ page }) => {
  await page.setViewportSize({
    height: 900,
    width: 1440,
  });
  await page.goto('/settings');
  await expect(
    page.getByRole('heading', {
      exact: true,
      name: 'Настройки',
    }),
  ).toBeVisible();
  await expect(page.getByLabel('Медиатека')).toBeVisible();
  await expect(page.getByLabel('Загрузки')).toBeVisible();
  await page.screenshot({
    fullPage: true,
    path: 'test-results/settings-desktop.png',
  });

  await page.setViewportSize({
    height: 844,
    width: 390,
  });
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth,
    ),
  ).toBe(true);
  await page.screenshot({
    fullPage: true,
    path: 'test-results/settings-mobile.png',
  });
});

test('manual scan updates the library status', async ({ page }) => {
  const authResponse = await page.request.get('/api/auth/status');
  const auth = await authResponse.json();
  const settingsResponse = await page.request.get('/api/settings');
  const settings = await settingsResponse.json();
  const configured = await page.request.put('/api/settings/media-path', {
    data: {
      mediaPath: process.env.E2E_MEDIA_PATH ?? `${process.cwd()}/test-results`,
      revision: settings.revision,
    },
    headers: {
      'x-csrf-token': auth.csrfToken,
    },
  });
  expect(configured.ok()).toBe(true);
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
              backdropPath: null,
              id: 501,
              imdbId: null,
              localizedTitle: null,
              metadataCheckedAt: null,
              metadataError: null,
              metadataMatchLocked: false,
              metadataMatchStatus: 'not_requested',
              originalLanguage: null,
              originalTitle: 'The Matrix',
              overview: null,
              posterPath: null,
              releaseYear: 1999,
              runtimeMinutes: null,
              tmdbId: null,
              voteAverage: null,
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
            posterPath: null,
            releaseYear: 1999,
            title: 'Матрица',
            tmdbId: 603,
          },
        ],
        movie: {
          backdropPath: null,
          id: 501,
          imdbId: null,
          localizedTitle: null,
          metadataCheckedAt: '2026-11-21T10:00:00.000Z',
          metadataError: null,
          metadataMatchLocked: false,
          metadataMatchStatus: 'needs_review',
          originalLanguage: null,
          originalTitle: 'The Matrix',
          overview: null,
          posterPath: null,
          releaseYear: 1999,
          runtimeMinutes: null,
          tmdbId: null,
          voteAverage: null,
        },
        status: 'needs_review',
      },
      status: 200,
    });
  });
  await page.route('**/api/library/movies/501/tmdb/match', async (route) => {
    await route.fulfill({
      json: {
        backdropPath: null,
        id: 501,
        imdbId: 'tt0133093',
        localizedTitle: 'Матрица',
        metadataCheckedAt: '2026-11-21T10:00:00.000Z',
        metadataError: null,
        metadataMatchLocked: true,
        metadataMatchStatus: 'matched',
        originalLanguage: 'en',
        originalTitle: 'The Matrix',
        overview: null,
        posterPath: null,
        releaseYear: 1999,
        runtimeMinutes: 136,
        tmdbId: 603,
        voteAverage: 8.2,
      },
      status: 200,
    });
  });
  await page.goto('/');
  await page.getByPlaceholder('Название или имя файла').fill('Matrix');
  const movieRow = page.getByRole('button', {
    name: /The Matrix 1999/,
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
      name: /The Matrix.*Матрица.*1999/,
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

test('logout failure keeps the session and lets the user retry', async ({ page }) => {
  await page.goto('/');
  await page.route('**/api/auth/logout', async (route) => {
    await route.fulfill({
      json: {
        error: {
          code: 'INTERNAL_ERROR',
        },
      },
      status: 500,
    });
  });
  const logoutButton = page.getByRole('button', {
    name: /Выйти/,
  });
  await logoutButton.click();
  await expect(page.getByRole('alert')).toContainText(
    'Не удалось подтвердить выход',
  );
  await expect(page).toHaveURL(/\/$/);
  await expect(logoutButton).toBeEnabled();
  await page.unroute('**/api/auth/logout');
  await logoutButton.click();
  await expect(page).toHaveURL(/\/login$/);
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

test('two tabs share the session and CSRF token across reloads', async ({
  context,
  page,
}) => {
  const status = await page.request.get('/api/auth/status');
  const headers = status.headers();
  expect(headers['content-security-policy']).toContain("default-src 'self'");
  expect(headers['x-content-type-options']).toBe('nosniff');
  expect(headers['x-frame-options']).toBe('DENY');
  await page.goto('/');
  await expect(
    page.getByRole('heading', {
      exact: true,
      name: 'Библиотека',
    }),
  ).toBeVisible();
  const second = await context.newPage();
  await second.goto('/history');
  await expect(
    second.getByRole('heading', {
      exact: true,
      name: 'История',
    }),
  ).toBeVisible();
  await page.reload();
  await second.reload();
  await expect(
    second.getByRole('heading', {
      exact: true,
      name: 'История',
    }),
  ).toBeVisible();
  await second.close();
});
