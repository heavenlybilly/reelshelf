import { chmod, mkdtemp, realpath, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, describe, expect, it } from 'vitest';
import { buildApp } from '../src/app.js';
import { openDatabase } from '../src/db/index.js';
import { SettingsStore } from '../src/settings.js';
import { Lifecycle } from '../src/lifecycle.js';
import { checkMediaDirectory } from '../src/storage.js';

const directories: string[] = [];
const setupToken = 'stage-one-test-setup-token-value';

async function authenticate(
  app: Awaited<ReturnType<typeof buildApp>>,
): Promise<{
  cookie: string;
  csrfToken: string;
}> {
  const response = await app.inject({
    method: 'POST',
    payload: {
      password: 'stage one secure password',
      setupToken,
      username: 'admin',
    },
    url: '/api/auth/setup',
  });
  const setCookie = response.headers['set-cookie'];
  const cookieHeader = Array.isArray(setCookie) ? setCookie[0] : setCookie;

  if (!cookieHeader) {
    throw new Error('Authentication cookie is missing');
  }

  return {
    cookie: cookieHeader.split(';')[0],
    csrfToken: response.json().csrfToken,
  };
}

async function temporaryDirectory(): Promise<string> {
  const directory = await mkdtemp(join(tmpdir(), 'reelshelf-stage1-'));
  directories.push(directory);

  return directory;
}

afterEach(async () => {
  for (const directory of directories.splice(0)) {
    await rm(directory, {
      recursive: true,
      force: true,
    });
  }
});

describe('readiness and errors', () => {
  it('keeps liveness available when media is missing, then recovers', async () => {
    const directory = await temporaryDirectory();
    const mediaRoot = join(directory, 'media');
    const app = await buildApp({
      adminSetupToken: setupToken,
      databasePath: ':memory:',
    });

    try {
      expect((await app.inject('/api/health/live')).statusCode).toBe(200);
      const readiness = await app.inject('/api/health/ready');
      expect(readiness.statusCode).toBe(503);
      expect(readiness.json().media.code).toBe('MEDIA_NOT_CONFIGURED');
      expect(readiness.body).not.toContain(mediaRoot);

      const { mkdir } = await import('node:fs/promises');
      await mkdir(mediaRoot);
      const session = await authenticate(app);
      const update = await app.inject({
        headers: {
          cookie: session.cookie,
          'x-csrf-token': session.csrfToken,
        },
        method: 'PUT',
        payload: {
          mediaPath: mediaRoot,
          revision: 1,
        },
        url: '/api/settings/media-path',
      });
      expect(update.statusCode).toBe(200);
      expect((await app.inject('/api/health/ready')).statusCode).toBe(200);
      expect(
        (
          await app.inject({
            headers: {
              cookie: session.cookie,
            },
            url: '/api/settings',
          })
        ).json(),
      ).toEqual({
        mediaPath: await realpath(mediaRoot),
        schemaVersion: 1,
        revision: 2,
        scanIntervalSeconds: 300,
      });
    } finally {
      await app.close();
    }
  });

  it('uses a safe error envelope for unknown errors, validation and 404', async () => {
    const app = await buildApp({
      adminSetupToken: setupToken,
      databasePath: ':memory:',
    });
    app.get('/test-failure', async () => {
      throw new Error('/private/path secret-password');
    });
    app.get(
      '/test-validation',
      {
        schema: {
          querystring: {
            type: 'object',
            required: ['name'],
            properties: {
              name: {
                type: 'string',
              },
            },
          },
        },
      },
      async () => {
        return null;
      },
    );

    try {
      const session = await authenticate(app);
      const cases: [string, number, string][] = [
        ['/test-failure', 500, 'INTERNAL_ERROR'],
        ['/test-validation', 400, 'VALIDATION_ERROR'],
        ['/api/missing', 404, 'NOT_FOUND'],
      ];

      for (const [url, statusCode, code] of cases) {
        const response = await app.inject({
          headers: {
            cookie: session.cookie,
          },
          url,
        });
        expect(response.statusCode).toBe(statusCode);
        expect(response.json().error.code).toBe(code);
        expect(response.json().error.requestId).toEqual(expect.any(String));
        expect(response.body).not.toContain('secret-password');
        expect(response.body).not.toContain('/private/path');
      }
    } finally {
      await app.close();
    }
  });

  it('rejects a directory as a database path before starting', async () => {
    const directory = await temporaryDirectory();

    await expect(
      buildApp({
        databasePath: directory,
      }),
    ).rejects.toMatchObject({
      code: 'DATABASE_UNAVAILABLE',
    });
  });

  it('reports a regular file instead of a media directory', async () => {
    const file = join(await temporaryDirectory(), 'file');
    await writeFile(file, 'test');
    expect((await checkMediaDirectory(file)).code).toBe('MEDIA_NOT_DIRECTORY');
  });

  it.skipIf(process.getuid?.() === 0)(
    'requires read and write permissions for the media directory',
    async () => {
      const directory = await temporaryDirectory();

      try {
        await chmod(directory, 0o500);
        expect((await checkMediaDirectory(directory)).code).toBe(
          'MEDIA_ACCESS_DENIED',
        );
        await chmod(directory, 0o000);
        expect((await checkMediaDirectory(directory)).code).toBe(
          'MEDIA_ACCESS_DENIED',
        );
      } finally {
        await chmod(directory, 0o700);
      }
    },
  );
});

describe('persistent settings', () => {
  it('preserves settings and detects stale revisions after reopening', async () => {
    const databasePath = join(await temporaryDirectory(), 'settings.sqlite');
    const first = openDatabase(databasePath);

    try {
      const settings = new SettingsStore(first.sqlite);
      expect(settings.updateScanInterval(600, 1).revision).toBe(2);
      expect(() => {
        settings.updateScanInterval(900, 1);
      }).toThrow('уже изменены');
    } finally {
      first.sqlite.close();
    }

    const second = openDatabase(databasePath);

    try {
      const settings = new SettingsStore(second.sqlite);
      expect(settings.read().scanIntervalSeconds).toBe(600);
      second.sqlite
        .prepare('UPDATE app_settings SET schema_version = 99')
        .run();
      expect(() => {
        settings.read();
      }).toThrow('Версия настроек');
    } finally {
      second.sqlite.close();
    }
  });
});

it('cancels background work and rejects new operations during shutdown', async () => {
  const lifecycle = new Lifecycle();
  let released = false;
  const started = Promise.withResolvers<void>();
  const task = lifecycle.run(async (signal) => {
    started.resolve();
    await new Promise<void>((resolve) => {
      signal.addEventListener(
        'abort',
        () => {
          released = true;
          resolve();
        },
        {
          once: true,
        },
      );
    });
  });
  await started.promise;
  await lifecycle.stop();
  await task;
  expect(released).toBe(true);
  await expect(
    lifecycle.run(async () => {
      return 1;
    }),
  ).rejects.toMatchObject({
    code: 'SERVER_STOPPING',
  });
});

it('does not start queued work after shutdown begins', async () => {
  const lifecycle = new Lifecycle();
  let started = false;
  const task = lifecycle.run(async () => {
    started = true;
  });
  const rejection = expect(task).rejects.toMatchObject({
    code: 'SERVER_STOPPING',
  });
  await lifecycle.stop();
  await rejection;
  expect(started).toBe(false);
});
