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

  await page.goto('/downloads/legacy');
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
  await page.goto('/downloads/legacy');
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

test('independent torrent tasks add, control, edit and release without movie metadata', async ({ page }) => {
  const task = {
    id: 21,
    infoHash: 'b'.repeat(40),
    name: 'Night release',
    downloadDir: '/downloads/release',
    comment: '',
    autoRemoveAfterComplete: false,
    technicalState: 'downloading',
    operationState: 'active',
    revision: 1,
    errorMessage: '',
    totalSizeBytes: 2048,
    downloadedBytes: 1024,
    downloadSpeedBytes: 100,
    uploadSpeedBytes: 10,
  };
  let tasks: (typeof task)[] = [];
  await page.route('**/api/torrents', async (route) => {
    if (route.request().method() === 'POST') {
      const body = route.request().postData() ?? '';
      expect(body).toContain('name="selectedFileIndices"');
      expect(body).toContain('[0,1]');
      expect(body).toContain('Night movie');
      expect(body).not.toContain('originalTitle');
      expect(body).not.toContain('releaseYear');
      task.comment = 'Night movie';
      task.autoRemoveAfterComplete = true;
      tasks = [task];
      await route.fulfill({
        json: task,
      });
    } else {
      await route.fulfill({
        json: {
          configured: true,
          tasks,
        },
      });
    }
  });
  await page.route('**/api/torrents/preview', (route) =>
    route.fulfill({
      json: {
        files: [
          {
            index: 0,
            isVideo: true,
            name: 'movie.mkv',
            sizeBytes: 2048,
          },
          {
            index: 1,
            isVideo: false,
            name: 'readme.txt',
            sizeBytes: 12,
          },
        ],
        infoHash: task.infoHash,
        name: task.name,
        suggestedFileIndex: 0,
        totalSizeBytes: 2060,
      },
    }),
  );
  await page.route('**/api/torrents/21/files', (route) =>
    route.fulfill({
      json: [
        {
          index: 0,
          relativePath: 'movie.mkv',
          wanted: true,
          sizeBytes: 2048,
          downloadedBytes: 1024,
          completeness: 'known_partial',
        },
      ],
    }),
  );
  await page.route('**/api/torrents/21/control', async (route) => {
    expect(route.request().postDataJSON()).toEqual({
      revision: 1,
      action: 'stop',
    });
    task.technicalState = 'stopped';
    await route.fulfill({
      json: {
        accepted: true,
      },
    });
  });
  await page.route('**/api/torrents/21', async (route) => {
    expect(route.request().postDataJSON()).toEqual({
      revision: 1,
      comment: 'Updated comment',
      autoRemoveAfterComplete: false,
    });
    task.comment = 'Updated comment';
    task.autoRemoveAfterComplete = false;
    task.revision = 2;
    await route.fulfill({
      json: task,
    });
  });
  await page.route('**/api/torrents/21/remove', async (route) => {
    expect(route.request().postDataJSON()).toEqual({
      revision: 2,
      mode: 'keep_files',
    });
    tasks = [];
    await route.fulfill({
      json: {
        accepted: true,
      },
    });
  });
  await page.goto('/downloads');
  await page
    .getByRole('button', {
      name: 'Добавить загрузку',
    })
    .first()
    .click();
  const dialog = page.getByRole('dialog');
  await dialog.locator('input[type="file"]').setInputFiles({
    buffer: Buffer.from('torrent'),
    mimeType: 'application/x-bittorrent',
    name: 'night.torrent',
  });
  await expect(
    dialog.getByText('movie.mkv', {
      exact: true,
    }),
  ).toBeVisible();
  await dialog.getByLabel('readme.txt').check();
  await dialog.getByLabel('Комментарий').fill('Night movie');
  await dialog
    .getByLabel('Автоматически удалить задачу после скачивания')
    .check();
  await dialog
    .getByRole('button', {
      name: 'Начать загрузку',
    })
    .click();
  await expect(
    page.getByText('Night movie', {
      exact: true,
    }),
  ).toBeVisible();
  await page.screenshot({
    path: 'test-results/torrent-tasks-desktop.png',
    fullPage: true,
  });
  await page
    .getByRole('button', {
      name: 'Остановить Night release',
    })
    .click();
  await expect(
    page.getByText('Остановлена', {
      exact: true,
    }),
  ).toBeVisible();
  await page
    .getByRole('button', {
      name: 'Подробнее Night release',
    })
    .click();
  await expect(
    dialog.getByText('movie.mkv', {
      exact: true,
    }),
  ).toBeVisible();
  await dialog.getByLabel('Комментарий').fill('Updated comment');
  await dialog
    .getByLabel('Автоматически удалить задачу после скачивания')
    .uncheck();
  await dialog
    .getByRole('button', {
      name: 'Сохранить',
      exact: true,
    })
    .click();
  await expect(dialog.getByText('Настройки загрузки сохранены.')).toBeVisible();
  await dialog
    .getByRole('button', {
      name: 'Закрыть',
    })
    .click();
  await expect(
    page.getByText('Updated comment', {
      exact: true,
    }),
  ).toBeVisible();
  await page
    .getByRole('button', {
      name: 'Удалить Night release',
    })
    .click();
  await dialog.getByLabel('Удалить задачу, сохранить файлы').check();
  await dialog
    .getByRole('button', {
      name: 'Подтвердить удаление задачи',
    })
    .click();
  await expect(page.getByText('Очередь пуста')).toBeVisible();
  await page
    .getByRole('link', {
      name: 'Скачанные файлы',
      exact: true,
    })
    .click();
  await expect(
    page.getByRole('heading', {
      name: 'Скачанные файлы',
    }),
  ).toBeVisible();
});

test('destructive torrent removal uses a fresh confirmation and fits mobile', async ({ page }) => {
  const task = {
    id: 31,
    infoHash: 'c'.repeat(40),
    name: 'Partial release',
    downloadDir: '/downloads/partial',
    comment: 'Partial file',
    autoRemoveAfterComplete: false,
    technicalState: 'stopped',
    operationState: 'active',
    revision: 4,
    errorMessage: '',
    totalSizeBytes: 4096,
    downloadedBytes: 1024,
    downloadSpeedBytes: 0,
    uploadSpeedBytes: 0,
  };
  let removed = false;
  await page.route('**/api/torrents', (route) =>
    route.fulfill({
      json: {
        configured: true,
        tasks: removed ? [] : [task],
      },
    }),
  );
  await page.route('**/api/torrents/31/files', (route) =>
    route.fulfill({
      json: [],
    }),
  );
  await page.route('**/api/torrents/31/remove-preview', (route) =>
    route.fulfill({
      json: {
        revision: task.revision,
        token: `token-${task.revision}`,
        files: [
          {
            relativePath: 'movie.mkv.part',
            identity: 'fixture',
            sizeBytes: 1024,
            completeness: 'known_partial',
          },
        ],
      },
    }),
  );
  await page.route('**/api/torrents/31/remove', (route) => {
    expect(route.request().postDataJSON()).toEqual({
      revision: 5,
      mode: 'delete_files',
      token: 'token-5',
    });
    removed = true;

    return route.fulfill({
      json: {
        accepted: true,
      },
    });
  });
  await page.setViewportSize({
    width: 390,
    height: 844,
  });
  await page.goto('/downloads');
  await expect(
    page.getByRole('button', {
      name: 'Partial release',
      exact: true,
    }),
  ).toBeVisible();
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth),
  ).toBeLessThanOrEqual(390);
  await page
    .getByRole('button', {
      name: 'Удалить Partial release',
    })
    .click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Удалить задачу и файлы').check();
  await expect(
    dialog.getByText('movie.mkv.part', {
      exact: true,
    }),
  ).toBeVisible();
  const confirm = dialog.getByRole('button', {
    name: 'Подтвердить удаление файлов',
  });
  await expect(confirm).toBeEnabled();
  await page.screenshot({
    path: 'test-results/torrent-removal-mobile.png',
  });
  task.revision = 5;
  await expect(
    dialog.getByText('Подтверждение устарело. Повторите проверку.'),
  ).toBeVisible({
    timeout: 8000,
  });
  await expect(confirm).toBeDisabled();
  await dialog
    .getByRole('button', {
      name: 'Повторить проверку',
    })
    .click();
  await expect(confirm).toBeEnabled();
  await confirm.click();
  await expect(page.getByText('Очередь пуста')).toBeVisible();
});

test('new torrent queue handles request errors, CSRF and stops polling after navigation', async ({ page }) => {
  let requests = 0;
  let controlRequests = 0;
  let invalid = true;
  const task = {
    id: 41,
    infoHash: 'd'.repeat(40),
    name: 'Retry release',
    downloadDir: '/downloads/retry',
    comment: '',
    autoRemoveAfterComplete: false,
    technicalState: 'stopped',
    operationState: 'active',
    revision: 1,
    errorMessage: '',
    totalSizeBytes: 100,
    downloadedBytes: 0,
    downloadSpeedBytes: 0,
    uploadSpeedBytes: 0,
  };
  await page.route('**/api/torrents', (route) => {
    requests++;

    return route.fulfill({
      json: invalid
        ? null
        : {
            configured: true,
            tasks: [task],
          },
    });
  });
  await page.route('**/api/torrents/41/control', (route) => {
    controlRequests++;
    expect(route.request().headers()['x-csrf-token']).toBeTruthy();

    return route.fulfill({
      status: 403,
      json: {
        error: {
          code: 'CSRF_INVALID',
          message: 'Защитный токен истёк.',
        },
      },
    });
  });
  await page.goto('/downloads');
  await expect(
    page.getByText('Сервер вернул неизвестный формат ответа.'),
  ).toBeVisible();
  await expect(page.getByText('Очередь пуста')).toHaveCount(0);
  invalid = false;
  await page
    .getByRole('button', {
      name: 'Повторить',
    })
    .click();
  await page
    .getByRole('button', {
      name: 'Запустить Retry release',
    })
    .click();
  await expect(page.getByText('Защитный токен истёк.')).toBeVisible();
  expect(controlRequests).toBe(1);
  await page
    .getByRole('link', {
      name: 'Скачанные файлы',
      exact: true,
    })
    .click();
  await expect(
    page.getByRole('heading', {
      name: 'Скачанные файлы',
    }),
  ).toBeVisible();
  const count = requests;
  await page.waitForTimeout(3300);
  expect(requests).toBe(count);
  expect(controlRequests).toBe(1);
});

function downloadedFixture(id: number, name: string) {
  return {
    id,
    relativePath: `Film/${name}`,
    name,
    fileType: 'video',
    extension: '.mkv',
    sizeBytes: 12345,
    modifiedAt: '2026-12-23T09:00:00.000Z',
    comment: 'Ночная загрузка',
    availability: 'present',
    completeness: 'confirmed_complete',
    usage: 'free',
    operationsAvailable: true,
    blockingReasons: [] as string[],
    linkedTorrents: [] as {
      taskId: number | null;
      infoHash: string;
      taskName: string | null;
      fileIndex: number | null;
      relativePath: string;
      linkKind: string;
      confidence: string;
      observedAt: string;
    }[],
    movieHint: null,
    firstSeenAt: '2026-12-23T09:00:00.000Z',
    lastSeenAt: '2026-12-23T09:00:00.000Z',
    version: 1,
  };
}

test('downloaded files support search, filters, scan, links and confirmed file operations', async ({ page }) => {
  const file = downloadedFixture(51, 'movie.mkv');
  const linked = {
    ...downloadedFixture(52, 'linked.mkv'),
    usage: 'torrent_linked',
    operationsAvailable: false,
    blockingReasons: ['torrent_task:61:active'],
    linkedTorrents: [
      {
        taskId: 61,
        infoHash: 'a'.repeat(40),
        taskName: 'Linked release',
        fileIndex: 0,
        relativePath: 'Film/linked.mkv',
        linkKind: 'path',
        confidence: 'confirmed',
        observedAt: file.modifiedAt,
      },
    ],
  };
  const partial = {
    ...downloadedFixture(53, 'partial.mkv.part'),
    fileType: 'other',
    extension: '.part',
    completeness: 'known_partial',
    operationsAvailable: false,
    blockingReasons: ['file_incomplete'],
  };
  const extra = Array.from(
    {
      length: 98,
    },
    (_, i) => ({
      ...downloadedFixture(100 + i, `other-${i}.mkv`),
      comment: null,
    }),
  );
  let files = [file, linked, partial, ...extra];
  let trashed: {
    id: number;
    originalRelativePath: string;
    trashRelativePath: string;
    name: string;
    fileType: string;
    extension: string;
    sizeBytes: number;
    comment: string;
    completeness: string;
    availability: string;
    trashedAt: string;
    version: number;
  }[] = [];
  let scanStarted = false;
  let mutations = 0;
  let requestedSort = '';
  const identity = 'fixture-file-identity';
  const root = 'fixture-root-identity';
  await page.route(/\/api\/downloaded-files\?/, async (route) => {
    const params = new URL(route.request().url()).searchParams;
    const query = (params.get('query') ?? '').toLowerCase();
    const type = params.get('fileType');
    const completeness = params.get('completeness');
    const offset = Number(params.get('offset') ?? 0);
    const limit = Number(params.get('limit') ?? 100);
    const matches = files.filter(
      (item) =>
        (!query ||
          `${item.relativePath} ${item.comment ?? ''}`
            .toLowerCase()
            .includes(query)) &&
        (!type || item.fileType === type) &&
        (!completeness || item.completeness === completeness),
    );
    requestedSort = params.get('sort') ?? '';
    expect(params.has('sort')).toBe(true);
    await route.fulfill({
      json: {
        files: matches.slice(offset, offset + limit),
        downloadsConfigured: true,
        scan: scanStarted
          ? {
              id: 1,
              status: 'completed',
              trigger: 'manual',
              startedAt: file.modifiedAt,
              completedAt: file.modifiedAt,
              discoveredFiles: files.length,
              addedFiles: 0,
              changedFiles: 0,
              missingFiles: 0,
              errorCount: 0,
              errorMessage: null,
              errors: [],
            }
          : null,
        limit,
        offset,
        total: matches.length,
        hasMore: offset + limit < matches.length,
      },
    });
  });
  await page.route('**/api/downloaded-files/scan', (route) => {
    scanStarted = true;

    return route.fulfill({
      status: 202,
      json: {
        accepted: true,
        scanId: 1,
      },
    });
  });
  await page.route('**/api/downloaded-files/trash', (route) =>
    route.fulfill({
      json: {
        files: trashed,
      },
    }),
  );
  await page.route(
    /\/api\/downloaded-files\/51\/(rename|trash|restore|delete)-preview$/,
    (route) => {
      const operation = route
        .request()
        .url()
        .split('/')
        .pop()
        ?.replace('-preview', '');
      const current = trashed[0];
      const sourcePath = current?.trashRelativePath ?? file.relativePath;
      let targetPath: string | null | undefined = null;
      switch (operation) {
        case 'rename':
          targetPath = `Film/${route.request().postDataJSON().name}`;
          break;
        case 'trash':
          targetPath = `.reelshelf-trash/51/${file.name}`;
          break;
        case 'restore':
          targetPath = current?.originalRelativePath;
          break;
      }

      return route.fulfill({
        json: {
          id: 51,
          operation,
          sourcePath,
          targetPath,
          expectedVersion: current?.version ?? file.version,
          fileIdentity: identity,
          rootIdentity: root,
        },
      });
    },
  );
  await page.route(
    /\/api\/downloaded-files\/51\/(rename|trash|restore|delete)$/,
    (route) => {
      const operation = route.request().url().split('/').pop();
      const current = trashed[0];
      const payload = route.request().postDataJSON();
      const expected: Record<string, unknown> = {
        expectedVersion: current?.version ?? file.version,
        fileIdentity: identity,
        rootIdentity: root,
      };

      if (operation === 'rename') {
        expected.name = 'renamed.mkv';
      }
      expect(payload).toEqual(expected);
      mutations++;

      if (operation === 'rename') {
        file.name = payload.name;
        file.relativePath = `Film/${payload.name}`;
        file.version++;

        return route.fulfill({
          json: file,
        });
      }

      if (operation === 'trash') {
        file.version++;
        trashed = [
          {
            id: 51,
            originalRelativePath: file.relativePath,
            trashRelativePath: `.reelshelf-trash/51/${file.name}`,
            name: file.name,
            fileType: file.fileType,
            extension: file.extension,
            sizeBytes: file.sizeBytes,
            comment: file.comment,
            completeness: file.completeness,
            availability: 'trashed',
            trashedAt: file.modifiedAt,
            version: file.version,
          },
        ];
        files = files.filter((item) => item.id !== 51);

        return route.fulfill({
          json: {
            ...file,
            relativePath: trashed[0]?.trashRelativePath,
            availability: 'trashed',
            operationsAvailable: false,
          },
        });
      }

      if (operation === 'restore') {
        file.version++;
        trashed = [];
        files.unshift(file);

        return route.fulfill({
          json: file,
        });
      }
      trashed = [];

      return route.fulfill({
        json: {
          deleted: true,
          id: 51,
        },
      });
    },
  );
  await page.route('**/api/torrents', (route) =>
    route.fulfill({
      json: {
        configured: true,
        tasks: [
          {
            id: 61,
            infoHash: 'a'.repeat(40),
            name: 'Linked release',
            downloadDir: '/downloads',
            comment: '',
            autoRemoveAfterComplete: false,
            technicalState: 'downloading',
            operationState: 'active',
            revision: 1,
            errorMessage: '',
            downloadSpeedBytes: 1,
            uploadSpeedBytes: 0,
            totalSizeBytes: 100,
            downloadedBytes: 1,
          },
        ],
      },
    }),
  );
  await page.route('**/api/torrents/61/files', (route) =>
    route.fulfill({
      json: [],
    }),
  );
  await page.goto('/downloaded-files');
  await expect(page.getByText('1–100 из 101')).toBeVisible();
  await page
    .getByRole('button', {
      name: 'Далее',
      exact: true,
    })
    .click();
  await expect(page.getByText('101–101 из 101')).toBeVisible();
  await page
    .getByRole('searchbox', {
      name: 'Поиск',
    })
    .fill('Ночная');
  await page
    .getByRole('button', {
      name: 'Найти',
      exact: true,
    })
    .click();
  await expect(page.getByText('1–3 из 3')).toBeVisible();
  await page.screenshot({
    path: 'test-results/downloaded-files-desktop.png',
    fullPage: true,
  });
  await page.getByLabel('Сортировка').selectOption('size_desc');
  await expect.poll(() => requestedSort).toBe('size_desc');
  await page.getByLabel('Тип файла').selectOption('video');
  await expect(page.getByText('1–2 из 2')).toBeVisible();
  await page.getByLabel('Тип файла').selectOption('');
  await page.getByLabel('Полнота').selectOption('known_partial');
  await expect(page.getByText('1–1 из 1')).toBeVisible();
  await expect(
    page.getByRole('button', {
      name: 'Переименовать partial.mkv.part',
    }),
  ).toBeDisabled();
  await expect(
    page.getByRole('button', {
      name: 'В корзину partial.mkv.part',
    }),
  ).toBeEnabled();
  await page.getByLabel('Полнота').selectOption('');
  await expect(
    page.getByRole('button', {
      name: 'В корзину linked.mkv',
    }),
  ).toBeDisabled();
  await page
    .getByRole('button', {
      name: 'Сканировать',
      exact: true,
    })
    .click();
  await expect(
    page.getByText('Сканирование завершено', {
      exact: true,
    }),
  ).toBeVisible();
  await page
    .getByRole('link', {
      name: 'Linked release',
      exact: true,
    })
    .click();
  await expect(
    page.getByRole('dialog', {
      name: 'Linked release',
    }),
  ).toBeVisible();
  await page
    .getByRole('button', {
      name: 'Закрыть',
    })
    .click();
  await page
    .getByRole('link', {
      name: 'Скачанные файлы',
      exact: true,
    })
    .click();
  await page
    .getByRole('searchbox', {
      name: 'Поиск',
    })
    .fill('Ночная');
  await page
    .getByRole('button', {
      name: 'Найти',
      exact: true,
    })
    .click();
  await page
    .getByRole('button', {
      name: 'Переименовать movie.mkv',
    })
    .click();
  const dialog = page.getByRole('dialog');
  await dialog
    .getByLabel('Новое имя файла (с расширением)')
    .fill('renamed.mkv');
  await dialog
    .getByRole('button', {
      name: 'Проверить новое имя',
    })
    .click();
  await expect(
    dialog.getByText('Film/renamed.mkv', {
      exact: true,
    }),
  ).toBeVisible();
  await dialog
    .getByRole('button', {
      name: 'Переименовать',
      exact: true,
    })
    .click();
  await expect(
    page.getByRole('button', {
      name: 'В корзину renamed.mkv',
    }),
  ).toBeVisible();
  await page
    .getByRole('button', {
      name: 'В корзину renamed.mkv',
    })
    .click();
  await dialog
    .getByRole('button', {
      name: 'Переместить в корзину',
      exact: true,
    })
    .click();
  await expect(page.getByText('Файл перемещён в корзину.')).toBeVisible();
  await page
    .getByRole('button', {
      name: 'Корзина',
      exact: true,
    })
    .click();
  await page
    .getByRole('button', {
      name: 'Восстановить renamed.mkv',
    })
    .click();
  await expect(
    dialog
      .getByText('Film/renamed.mkv', {
        exact: true,
      })
      .last(),
  ).toBeVisible();
  await dialog
    .getByRole('button', {
      name: 'Восстановить',
      exact: true,
    })
    .click();
  await expect(page.getByText('Корзина пуста')).toBeVisible();
  await page
    .getByRole('button', {
      name: 'Файлы',
      exact: true,
    })
    .click();
  await page
    .getByRole('button', {
      name: 'В корзину renamed.mkv',
    })
    .click();
  await dialog
    .getByRole('button', {
      name: 'Переместить в корзину',
      exact: true,
    })
    .click();
  await expect(page.getByText('Файл перемещён в корзину.')).toBeVisible();
  await page
    .getByRole('button', {
      name: /Корзина/,
    })
    .first()
    .click();
  await page
    .getByRole('button', {
      name: 'Удалить навсегда renamed.mkv',
    })
    .click();
  await expect(
    dialog.getByText('Файл будет безвозвратно удалён с диска.'),
  ).toBeVisible();
  await dialog
    .getByRole('button', {
      name: 'Удалить навсегда',
      exact: true,
    })
    .click();
  await expect(page.getByText('Корзина пуста')).toBeVisible();
  expect(mutations).toBe(5);
});

test('downloaded file confirmation cannot be reused after a version change on mobile', async ({ page }) => {
  const file = downloadedFixture(71, 'changed.mkv');
  let mutations = 0;
  await page.route(/\/api\/downloaded-files\?/, (route) =>
    route.fulfill({
      json: {
        files: [file],
        downloadsConfigured: true,
        scan: null,
        limit: 100,
        offset: 0,
        total: 1,
        hasMore: false,
      },
    }),
  );
  await page.route('**/api/downloaded-files/71/trash-preview', (route) =>
    route.fulfill({
      json: {
        id: 71,
        operation: 'trash',
        sourcePath: file.relativePath,
        targetPath: '.reelshelf-trash/71/changed.mkv',
        expectedVersion: file.version,
        fileIdentity: `identity-${file.version}`,
        rootIdentity: 'root',
      },
    }),
  );
  await page.route('**/api/downloaded-files/71/trash', (route) => {
    mutations++;
    expect(route.request().postDataJSON()).toEqual({
      expectedVersion: 2,
      fileIdentity: 'identity-2',
      rootIdentity: 'root',
    });

    return route.fulfill({
      json: {
        ...file,
        availability: 'trashed',
      },
    });
  });
  await page.setViewportSize({
    width: 390,
    height: 844,
  });
  await page.goto('/downloaded-files');
  await expect(
    page.getByRole('button', {
      name: 'В корзину changed.mkv',
    }),
  ).toBeVisible();
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth),
  ).toBeLessThanOrEqual(390);
  await page.screenshot({
    path: 'test-results/downloaded-files-mobile.png',
    fullPage: true,
  });
  await page
    .getByRole('button', {
      name: 'В корзину changed.mkv',
    })
    .click();
  const dialog = page.getByRole('dialog');
  const confirm = dialog.getByRole('button', {
    name: 'Переместить в корзину',
  });
  await expect(confirm).toBeEnabled();
  file.version = 2;
  await expect(
    dialog.getByText(
      'Сведения изменились или устарели. Повторите проверку после обновления списка.',
    ),
  ).toBeVisible({
    timeout: 8000,
  });
  await expect(confirm).toBeDisabled();
  expect(mutations).toBe(0);
  await dialog
    .getByRole('button', {
      name: 'Повторить проверку',
    })
    .click();
  await expect(confirm).toBeEnabled();
  await confirm.click();
  await expect(page.getByText('Файл перемещён в корзину.')).toBeVisible();
  expect(mutations).toBe(1);
});

function importMovieFixture(id: number | null, title: string) {
  return {
    id,
    originalTitle: title,
    releaseYear: 2016,
    tmdbId: null,
    imdbId: null,
    localizedTitle: null,
    originalLanguage: null,
    overview: null,
    posterPath: null,
    backdropPath: null,
    runtimeMinutes: null,
    voteAverage: null,
    updatedAt: id === null ? null : 1,
  };
}
function importPreviewFixture(
  file: ReturnType<typeof downloadedFixture>,
  movie: ReturnType<typeof importMovieFixture>,
  action: 'create' | 'link',
  token: string,
) {
  return {
    source: {
      id: file.id,
      relativePath: file.relativePath,
      sizeBytes: file.sizeBytes,
      version: file.version,
      fileIdentity: 'identity',
      rootIdentity: 'source-root',
      completeness: file.completeness,
      comment: file.comment,
    },
    movie,
    movieAction: action,
    selectedTmdb: null,
    targetPath: `${movie.originalTitle} (2016)/${movie.originalTitle} (2016).mkv`,
    targetRootIdentity: 'media-root',
    requiresCompletenessConfirmation:
      file.completeness !== 'confirmed_complete',
    token,
  };
}

test('manual file import requires completeness confirmation and follows recovery in history', async ({ page }) => {
  const file = downloadedFixture(81, 'unverified.mkv');
  file.completeness = 'unverified';
  const movie = importMovieFixture(null, 'Manual Film');
  const preview = importPreviewFixture(file, movie, 'create', 'manual-token');
  const job = {
    id: 81,
    sourceId: 81,
    targetPath: preview.targetPath,
    state: 'queued',
    phase: 'prepared',
    progressPercent: 0,
    attemptCount: 0,
    errorMessage: null as string | null,
    operationHistoryId: 81,
    createdAt: 1798000000000,
    updatedAt: 1798000000000,
    completedAt: null as number | null,
  };
  let queued = false;
  let enqueueCount = 0;
  let retryCount = 0;
  await page.route(/\/api\/downloaded-files\?/, (route) =>
    route.fulfill({
      json: {
        files: queued ? [] : [file],
        downloadsConfigured: true,
        scan: null,
        limit: 100,
        offset: 0,
        total: queued ? 0 : 1,
        hasMore: false,
      },
    }),
  );
  await page.route('**/api/downloaded-files/81/import-preview', (route) => {
    expect(route.request().postDataJSON()).toEqual({
      mode: 'manual',
      originalTitle: 'Manual Film',
      releaseYear: 2016,
    });

    return route.fulfill({
      json: preview,
    });
  });
  await page.route('**/api/downloaded-files/81/import', (route) => {
    enqueueCount++;
    expect(route.request().postDataJSON()).toEqual({
      selection: {
        mode: 'manual',
        originalTitle: 'Manual Film',
        releaseYear: 2016,
      },
      token: 'manual-token',
      confirmCompleteness: true,
    });
    queued = true;

    return route.fulfill({
      status: 202,
      json: job,
    });
  });
  await page.route('**/api/file-imports', (route) =>
    route.fulfill({
      json: {
        imports: queued ? [job] : [],
      },
    }),
  );
  await page.route('**/api/file-imports/81', (route) =>
    route.fulfill({
      json: job,
    }),
  );
  await page.route('**/api/file-imports/attempts/81', (route) =>
    route.fulfill({
      json: {
        attempts: [
          {
            attempt: 1,
            startedAt: 1798000000000,
            completedAt: 1798000001000,
            state: 'error',
            errorMessage: 'Диск временно недоступен',
          },
        ],
      },
    }),
  );
  await page.route('**/api/file-imports/81/retry', (route) => {
    retryCount++;
    job.state = 'completed';
    job.phase = 'db_applied';
    job.progressPercent = 100;
    job.attemptCount = 2;
    job.errorMessage = null;
    job.completedAt = 1798000002000;

    return route.fulfill({
      status: 202,
      json: job,
    });
  });
  await page.route('**/api/operations', (route) =>
    route.fulfill({
      json: {
        operations: [
          {
            id: 81,
            type: 'downloaded_import',
            title: 'Импорт скачанного файла',
            target: job.targetPath,
            status: 'partial',
            errorMessage: null,
            createdAt: '2026-12-23T09:00:00.000Z',
            completedAt: null,
          },
        ],
      },
    }),
  );
  await page.goto('/downloaded-files');
  await page
    .getByRole('button', {
      name: 'Импортировать unverified.mkv',
    })
    .click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Ручной ввод').check();
  await dialog.getByLabel('Оригинальное название').fill('Manual Film');
  await dialog.getByLabel('Год выпуска').fill('2016');
  await dialog
    .getByRole('button', {
      name: 'Предпросмотр импорта',
    })
    .click();
  await expect(
    dialog.getByText(preview.targetPath, {
      exact: true,
    }),
  ).toBeVisible();
  const confirm = dialog.getByRole('button', {
    name: 'Импортировать',
    exact: true,
  });
  await expect(confirm).toBeDisabled();
  await dialog.getByLabel('Подтверждаю, что файл скачан полностью').check();
  await expect(confirm).toBeEnabled();
  await page.screenshot({
    path: 'test-results/file-import-preview-desktop.png',
  });
  await confirm.click();
  await expect(page.getByText('Импорт поставлен в очередь.')).toBeVisible();
  expect(enqueueCount).toBe(1);
  job.state = 'recovery_required';
  job.phase = 'published';
  job.progressPercent = 99;
  job.attemptCount = 1;
  job.errorMessage = 'Диск временно недоступен';
  await expect(
    page
      .getByText('Требуется восстановление', {
        exact: false,
      })
      .first(),
  ).toBeVisible({
    timeout: 8000,
  });
  await page
    .getByRole('link', {
      name: 'История',
      exact: true,
    })
    .click();
  await page
    .getByRole('button', {
      name: 'Подробнее об импорте 81',
    })
    .click();
  await expect(dialog.getByText('Попытка 1 · Ошибка')).toBeVisible();
  await dialog
    .getByRole('button', {
      name: 'Повторить восстановление',
    })
    .click();
  await expect(
    dialog.getByText('100%', {
      exact: true,
    }),
  ).toBeVisible();
  expect(retryCount).toBe(1);
  await dialog
    .getByRole('button', {
      name: 'Закрыть',
    })
    .click();
  await expect(
    page.getByText(job.targetPath, {
      exact: true,
    }),
  ).toHaveCount(1);
});

test('TMDB and existing movie selection invalidate old import previews on mobile', async ({ page }) => {
  const file = downloadedFixture(82, 'film.mkv');
  const movie = importMovieFixture(42, 'Existing Film');
  const tmdbMovie = {
    ...importMovieFixture(null, 'TMDB Film'),
    tmdbId: 123,
  };
  let queued = false;
  let previewCount = 0;
  await page.route(/\/api\/downloaded-files\?/, (route) =>
    route.fulfill({
      json: {
        files: queued ? [] : [file],
        downloadsConfigured: true,
        scan: null,
        limit: 100,
        offset: 0,
        total: queued ? 0 : 1,
        hasMore: false,
      },
    }),
  );
  await page.route('**/api/file-imports', (route) =>
    route.fulfill({
      json: {
        imports: [],
      },
    }),
  );
  await page.route(/\/api\/file-imports\/tmdb\/search\?/, (route) =>
    route.fulfill({
      json: {
        candidates: [
          {
            originalLanguage: 'en',
            tmdbId: 123,
            originalTitle: 'TMDB Film',
            posterPath: null,
            title: 'TMDB Film',
            releaseYear: 2016,
          },
        ],
      },
    }),
  );
  await page.route(/\/api\/file-imports\/movies\?/, (route) =>
    route.fulfill({
      json: {
        movies: [movie],
      },
    }),
  );
  await page.route('**/api/downloaded-files/82/import-preview', (route) => {
    previewCount++;
    const choice = route.request().postDataJSON();

    if (choice.mode === 'tmdb') {
      expect(choice.tmdbId).toBe(123);

      return route.fulfill({
        json: importPreviewFixture(file, tmdbMovie, 'create', 'tmdb-token'),
      });
    }
    expect(choice).toEqual({
      mode: 'existing',
      movieId: 42,
    });

    return route.fulfill({
      json: importPreviewFixture(file, movie, 'link', 'existing-token'),
    });
  });
  await page.route('**/api/downloaded-files/82/import', (route) => {
    expect(route.request().postDataJSON()).toEqual({
      selection: {
        mode: 'existing',
        movieId: 42,
      },
      token: 'existing-token',
      confirmCompleteness: false,
    });
    queued = true;

    return route.fulfill({
      status: 202,
      json: {
        id: 82,
        sourceId: 82,
        targetPath: importPreviewFixture(file, movie, 'link', 'existing-token')
          .targetPath,
        state: 'queued',
        phase: 'prepared',
        progressPercent: 0,
        attemptCount: 0,
        errorMessage: null,
        operationHistoryId: 82,
        createdAt: 1,
        updatedAt: 1,
        completedAt: null,
      },
    });
  });
  await page.setViewportSize({
    width: 390,
    height: 844,
  });
  await page.goto('/downloaded-files');
  await page
    .getByRole('button', {
      name: 'Импортировать film.mkv',
    })
    .click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Название для поиска').fill('TMDB Film');
  await dialog
    .getByRole('button', {
      name: 'Найти фильм',
    })
    .click();
  await dialog
    .getByRole('button', {
      name: /TMDB Film/,
    })
    .click();
  await dialog
    .getByRole('button', {
      name: 'Предпросмотр импорта',
    })
    .click();
  const confirm = dialog.getByRole('button', {
    name: 'Импортировать',
    exact: true,
  });
  await expect(confirm).toBeEnabled();
  await dialog.getByLabel('Оригинальное название').fill('Changed Film');
  await expect(confirm).toBeDisabled();
  await dialog.getByLabel('Из медиатеки').check();
  await dialog.getByLabel('Название для поиска').fill('Existing');
  await dialog
    .getByRole('button', {
      name: 'Найти фильм',
    })
    .click();
  await dialog
    .getByRole('button', {
      name: /Existing Film/,
    })
    .click();
  await dialog
    .getByRole('button', {
      name: 'Предпросмотр импорта',
    })
    .click();
  await expect(
    dialog.getByText('Привязать к существующей карточке'),
  ).toBeVisible();
  await expect(confirm).toBeEnabled();
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth),
  ).toBeLessThanOrEqual(390);
  await page.screenshot({
    path: 'test-results/file-import-preview-mobile.png',
  });
  file.version = 2;
  await expect(
    dialog.getByText(
      'Файл изменился или недоступен. Обновите сведения и повторите предпросмотр.',
    ),
  ).toBeVisible({
    timeout: 8000,
  });
  await expect(confirm).toBeDisabled();
  await dialog
    .getByRole('button', {
      name: 'Закрыть',
    })
    .click();
  await page
    .getByRole('button', {
      name: 'Импортировать film.mkv',
    })
    .click();
  await dialog.getByLabel('Из медиатеки').check();
  await dialog.getByLabel('Название для поиска').fill('Existing');
  await dialog
    .getByRole('button', {
      name: 'Найти фильм',
    })
    .click();
  await dialog
    .getByRole('button', {
      name: /Existing Film/,
    })
    .click();
  await dialog
    .getByRole('button', {
      name: 'Предпросмотр импорта',
    })
    .click();
  await expect(confirm).toBeEnabled();
  await confirm.click();
  await expect(page.getByText('Импорт поставлен в очередь.')).toBeVisible();
  expect(previewCount).toBe(3);
});

test('batch trash and permanent deletion confirm each file and report partial results', async ({ page }) => {
  const first = downloadedFixture(91, 'first.mkv');
  const second = downloadedFixture(92, 'second.mkv');
  const third = downloadedFixture(93, 'third.mkv');
  const blocked = {
    ...downloadedFixture(94, 'blocked.mkv'),
    usage: 'torrent_linked',
    operationsAvailable: false,
  };
  let files = [first, second, third, blocked];
  let trash: Record<string, unknown>[] = [];
  const mutations: string[] = [];
  let active = 0;
  let maxActive = 0;
  await page.route(/\/api\/downloaded-files\?/, (route) =>
    route.fulfill({
      json: {
        files,
        downloadsConfigured: true,
        scan: null,
        limit: 100,
        offset: 0,
        total: files.length,
        hasMore: false,
      },
    }),
  );
  await page.route('**/api/downloaded-files/trash', (route) =>
    route.fulfill({
      json: {
        files: trash,
      },
    }),
  );
  await page.route('**/api/file-imports', (route) =>
    route.fulfill({
      json: {
        imports: [],
      },
    }),
  );
  await page.route(
    /\/api\/downloaded-files\/(91|92|93)\/(trash|delete)(-preview)?$/,
    async (route) => {
      const [, idText, action, preview] = route
        .request()
        .url()
        .match(/\/(91|92|93)\/(trash|delete)(-preview)?$/)!;
      const id = Number(idText);
      const file = [first, second, third].find((item) => item.id === id)!;
      const trashPath = `.reelshelf-trash/${id}/${file.name}`;
      const version = action === 'trash' ? file.version : 2;

      if (preview) {
        return route.fulfill({
          json: {
            id,
            operation: action,
            sourcePath: action === 'trash' ? file.relativePath : trashPath,
            targetPath: action === 'trash' ? trashPath : null,
            expectedVersion: version,
            fileIdentity: `identity-${id}`,
            rootIdentity: 'root',
          },
        });
      }
      mutations.push(`${action}-${id}`);
      expect(route.request().headers()['x-csrf-token']).toBeTruthy();
      expect(route.request().postDataJSON()).toEqual({
        expectedVersion: version,
        fileIdentity: `identity-${id}`,
        rootIdentity: 'root',
      });
      active++;
      maxActive = Math.max(maxActive, active);
      await new Promise((resolve) => setTimeout(resolve, 70));
      active--;

      if (action === 'trash' && id === 92) {
        return route.fulfill({
          status: 403,
          json: {
            error: {
              code: 'CSRF_INVALID',
              message: 'CSRF rejected',
            },
          },
        });
      }

      if (action === 'trash') {
        files = files.filter((item) => item.id !== id);
        trash.push({
          id,
          originalRelativePath: file.relativePath,
          trashRelativePath: trashPath,
          name: file.name,
          fileType: file.fileType,
          extension: file.extension,
          sizeBytes: file.sizeBytes,
          comment: file.comment,
          completeness: file.completeness,
          availability: 'trashed',
          trashedAt: file.modifiedAt,
          version: 2,
        });

        return route.fulfill({
          json: {
            ...file,
            availability: 'trashed',
            version: 2,
          },
        });
      }
      trash = trash.filter((item) => item.id !== id);

      return route.fulfill({
        json: {
          id,
          deleted: true,
        },
      });
    },
  );
  await page.setViewportSize({
    width: 390,
    height: 844,
  });
  await page.goto('/downloaded-files');
  await expect(
    page.getByRole('checkbox', {
      name: 'Выбрать blocked.mkv',
    }),
  ).toBeDisabled();

  for (const file of [first, second, third]) {
    await page
      .getByRole('checkbox', {
        name: `Выбрать ${file.name}`,
      })
      .check();
  }
  await page
    .getByRole('button', {
      name: 'В корзину выбранные',
    })
    .click();
  const dialog = page.getByRole('dialog');
  await expect(
    dialog.getByRole('button', {
      name: 'Подтвердить (3)',
    }),
  ).toBeEnabled();
  expect(mutations).toEqual([]);
  third.version = 2;
  await expect(
    dialog.getByRole('button', {
      name: 'Подтвердить (2)',
    }),
  ).toBeEnabled({
    timeout: 8000,
  });
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth),
  ).toBeLessThanOrEqual(390);
  await page.screenshot({
    path: 'test-results/batch-trash-mobile.png',
  });
  await dialog
    .getByRole('button', {
      name: 'Подтвердить (2)',
    })
    .click();
  await expect(
    dialog.getByRole('button', {
      name: 'Готово',
    }),
  ).toBeVisible();
  await expect(
    dialog
      .getByRole('region', {
        name: first.name,
      })
      .getByText('Перемещён в корзину.'),
  ).toBeVisible();
  await expect(
    dialog
      .getByRole('region', {
        name: second.name,
      })
      .getByRole('alert'),
  ).toHaveText('CSRF rejected');
  await expect(
    dialog
      .getByRole('region', {
        name: third.name,
      })
      .getByText('Нет актуального подтверждения.'),
  ).toBeVisible();
  expect(mutations).toEqual(['trash-91', 'trash-92']);
  expect(maxActive).toBe(1);
  await dialog
    .getByRole('button', {
      name: 'Готово',
    })
    .click();
  await page
    .getByRole('button', {
      name: 'Корзина',
    })
    .click();
  await expect(page.getByRole('button', {
    name: 'Удалить выбранные навсегда',
  })).toHaveCount(0);
  await page
    .getByRole('checkbox', {
      name: 'Выбрать first.mkv',
    })
    .check();
  await page
    .getByRole('button', {
      name: 'Удалить выбранные навсегда',
    })
    .click();
  await expect(
    dialog.getByRole('button', {
      name: 'Подтвердить (1)',
    }),
  ).toBeEnabled();
  await dialog
    .getByRole('button', {
      name: 'Закрыть',
    })
    .click();
  expect(mutations).toEqual(['trash-91', 'trash-92']);
  await page
    .getByRole('button', {
      name: 'Удалить выбранные навсегда',
    })
    .click();
  await dialog
    .getByRole('button', {
      name: 'Подтвердить (1)',
    })
    .click();
  await expect(
    dialog.getByText('Удалён.', {
      exact: true,
    }),
  ).toBeVisible();
  await dialog
    .getByRole('button', {
      name: 'Готово',
    })
    .click();
  await expect(page.getByText('Корзина пуста')).toBeVisible();
});

test('batch import has independent movie selections and confirmation with bounded selection', async ({ page }) => {
  const first = downloadedFixture(101, 'alpha.mkv');
  const second = downloadedFixture(102, 'beta.mkv');
  second.completeness = 'unverified';
  const extra = Array.from(
    {
      length: 19,
    },
    (_, i) => downloadedFixture(110 + i, `extra-${i}.mkv`),
  );
  const files = [first, second, ...extra];
  const movieA = importMovieFixture(null, 'Alpha Film');
  const movieB = importMovieFixture(null, 'Beta Film');
  const previews = [
    importPreviewFixture(first, movieA, 'create', 'alpha-token'),
    importPreviewFixture(second, movieB, 'create', 'beta-token'),
  ];
  const enqueued: number[] = [];
  const jobs: Record<string, unknown>[] = [];
  await page.route(/\/api\/downloaded-files\?/, (route) =>
    route.fulfill({
      json: {
        files: files.filter((file) => !enqueued.includes(file.id)),
        downloadsConfigured: true,
        scan: null,
        limit: 100,
        offset: 0,
        total: files.length - enqueued.length,
        hasMore: false,
      },
    }),
  );
  await page.route('**/api/file-imports', (route) =>
    route.fulfill({
      json: {
        imports: jobs,
      },
    }),
  );
  await page.route(
    /\/api\/downloaded-files\/(101|102)\/import(-preview)?$/,
    (route) => {
      const [, idText, isPreview] = route
        .request()
        .url()
        .match(/\/(101|102)\/import(-preview)?$/)!;
      const id = Number(idText);
      const preview = previews[id - 101];
      const selection = {
        mode: 'manual',
        originalTitle: preview.movie.originalTitle,
        releaseYear: 2016,
      };

      if (isPreview) {
        expect(route.request().postDataJSON()).toEqual(selection);

        return route.fulfill({
          json: preview,
        });
      }
      expect(route.request().postDataJSON()).toEqual({
        selection,
        token: preview.token,
        confirmCompleteness: id === 102,
      });
      enqueued.push(id);
      const job = {
        id,
        sourceId: id,
        targetPath: preview.targetPath,
        state: 'queued',
        phase: 'prepared',
        progressPercent: 0,
        attemptCount: 0,
        errorMessage: null,
        operationHistoryId: id,
        createdAt: 1798000000000,
        updatedAt: 1798000000000,
        completedAt: null,
      };
      jobs.push(job);

      return route.fulfill({
        status: 202,
        json: job,
      });
    },
  );
  await page.goto('/downloaded-files');

  for (const file of files.slice(0, 20)) {
    await page
      .getByRole('checkbox', {
        name: `Выбрать ${file.name}`,
      })
      .check();
  }
  await expect(
    page.getByRole('checkbox', {
      name: `Выбрать ${files[20].name}`,
    }),
  ).toBeDisabled();
  await page
    .getByRole('button', {
      name: 'Снять выбор',
    })
    .click();

  for (const file of [first, second]) {
    await page
      .getByRole('checkbox', {
        name: `Выбрать ${file.name}`,
      })
      .check();
  }
  await page
    .getByRole('button', {
      name: 'Импортировать выбранные',
    })
    .click();
  const dialog = page.getByRole('dialog');

  for (const [file, movie] of [
    [first, movieA],
    [second, movieB],
  ] as const) {
    const row = dialog.getByRole('region', {
      name: file.name,
    });
    await row.getByLabel('Ручной ввод').check();
    await row.getByLabel('Оригинальное название').fill(movie.originalTitle);
    await row.getByLabel('Год выпуска').fill('2016');
  }
  await dialog
    .getByRole('button', {
      name: 'Проверить файлы',
    })
    .click();
  await expect(
    dialog.getByRole('button', {
      name: 'Подтвердить (1)',
    }),
  ).toBeEnabled();
  await dialog.getByLabel('Подтверждаю, что файл скачан полностью').check();
  await expect(
    dialog.getByRole('button', {
      name: 'Подтвердить (2)',
    }),
  ).toBeEnabled();
  expect(enqueued).toEqual([]);
  await page.screenshot({
    path: 'test-results/batch-import-desktop.png',
  });
  await dialog
    .getByRole('button', {
      name: 'Подтвердить (2)',
    })
    .click();
  await expect(
    dialog.getByRole('button', {
      name: 'Готово',
    }),
  ).toBeVisible();
  expect(enqueued).toEqual([101, 102]);
  await expect(dialog.getByText('Импорт в очереди · №101')).toBeVisible();
  await expect(dialog.getByText('Импорт в очереди · №102')).toBeVisible();
  await dialog
    .getByRole('button', {
      name: 'Готово',
    })
    .click();
  await expect(
    page.getByText(previews[0].targetPath, {
      exact: true,
    }),
  ).toBeVisible();
});
