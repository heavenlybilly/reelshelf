import { describe, expect, it } from 'vitest';
import { buildApp } from '../src/app.js';
import { AuthService } from '../src/auth.js';
import { openDatabase } from '../src/db/index.js';

const setupToken = 'test-setup-token-with-32-characters';
const credentials = {
  password: 'correct horse battery staple',
  username: 'admin',
};

function readSessionCookie(header: string | string[] | undefined): string {
  const cookies = Array.isArray(header) ? header : [header ?? ''];
  const session = cookies.find((value) => {
    return value.startsWith('reelshelf_session=');
  });

  if (!session) {
    throw new Error('Session cookie is missing');
  }

  return session.split(';')[0];
}

describe('administrator authentication', () => {
  it('refuses to start unconfigured auth without a setup token', async () => {
    await expect(
      buildApp({
        databasePath: ':memory:',
        mediaRoot: '/tmp',
      }),
    ).rejects.toMatchObject({
      code: 'AUTH_SETUP_TOKEN_REQUIRED',
    });
  });

  it('configures one administrator and protects API with session and CSRF', async () => {
    const app = await buildApp({
      adminSetupToken: setupToken,
      authSecureCookies: true,
      databasePath: ':memory:',
      mediaRoot: '/tmp',
    });

    try {
      expect((await app.inject('/api/settings')).statusCode).toBe(401);
      const pageRedirect = await app.inject({
        headers: {
          accept: 'text/html',
        },
        url: '/settings',
      });
      expect(pageRedirect.statusCode).toBe(302);
      expect(pageRedirect.headers.location).toContain('/login?redirect=');
      expect((await app.inject('/api/auth/status')).json()).toEqual({
        authenticated: false,
        setupRequired: true,
      });
      expect(
        (
          await app.inject({
            method: 'POST',
            payload: {
              ...credentials,
              setupToken: 'incorrect-setup-token-value',
            },
            url: '/api/auth/setup',
          })
        ).statusCode,
      ).toBe(403);

      const setup = await app.inject({
        method: 'POST',
        payload: {
          ...credentials,
          setupToken,
        },
        url: '/api/auth/setup',
      });
      const cookie = readSessionCookie(setup.headers['set-cookie']);
      const setupState = setup.json();

      expect(setup.statusCode).toBe(200);
      expect(setup.headers['set-cookie']).toContain('HttpOnly');
      expect(setup.headers['set-cookie']).toContain('SameSite=Strict');
      expect(setup.headers['set-cookie']).toContain('Secure');
      expect(
        (
          await app.inject({
            cookies: {
              reelshelf_session: cookie.split('=')[1],
            },
            url: '/api/settings',
          })
        ).statusCode,
      ).toBe(200);
      expect(
        (
          await app.inject({
            cookies: {
              reelshelf_session: cookie.split('=')[1],
            },
            method: 'POST',
            url: '/api/auth/logout',
          })
        ).statusCode,
      ).toBe(403);
      expect(
        (
          await app.inject({
            cookies: {
              reelshelf_session: cookie.split('=')[1],
            },
            headers: {
              'x-csrf-token': setupState.csrfToken,
            },
            method: 'POST',
            url: '/api/auth/logout',
          })
        ).statusCode,
      ).toBe(200);
      expect(
        (
          await app.inject({
            cookies: {
              reelshelf_session: cookie.split('=')[1],
            },
            url: '/api/settings',
          })
        ).statusCode,
      ).toBe(401);
      expect(
        (
          await app.inject({
            method: 'POST',
            payload: {
              ...credentials,
              setupToken,
            },
            url: '/api/auth/setup',
          })
        ).statusCode,
      ).toBe(409);
    } finally {
      await app.close();
    }
  });

  it('limits failed login attempts and keeps the error generic', async () => {
    const app = await buildApp({
      adminSetupToken: setupToken,
      databasePath: ':memory:',
      mediaRoot: '/tmp',
    });

    try {
      await app.inject({
        method: 'POST',
        payload: {
          ...credentials,
          setupToken,
        },
        url: '/api/auth/setup',
      });

      for (let attempt = 0; attempt < 5; attempt += 1) {
        const response = await app.inject({
          method: 'POST',
          payload: {
            password: 'wrong-password-value',
            username: credentials.username,
          },
          remoteAddress: '192.0.2.10',
          url: '/api/auth/login',
        });

        expect(response.statusCode).toBe(401);
        expect(response.json().error.code).toBe('AUTH_INVALID_CREDENTIALS');
      }

      const blocked = await app.inject({
        method: 'POST',
        payload: credentials,
        remoteAddress: '192.0.2.10',
        url: '/api/auth/login',
      });
      expect(blocked.statusCode).toBe(429);
      expect(blocked.json().error.code).toBe('AUTH_RATE_LIMITED');
    } finally {
      await app.close();
    }
  });

  it('resets the password and revokes every session', async () => {
    const connection = openDatabase(':memory:');
    const auth = new AuthService(connection.sqlite, {
      secureCookies: false,
      sessionTtlSeconds: 3600,
      setupToken,
    });

    try {
      const first = await auth.setup({
        ...credentials,
        setupToken,
      });
      await auth.resetPassword('admin', 'new secure password value');
      const sessions = connection.sqlite
        .prepare('SELECT COUNT(*) AS count FROM auth_sessions')
        .get() as { count: number };
      expect(sessions.count).toBe(0);
      expect(first.token).toHaveLength(43);
      await expect(
        auth.login(
          {
            password: credentials.password,
            username: credentials.username,
          },
          '127.0.0.1',
        ),
      ).rejects.toMatchObject({
        code: 'AUTH_INVALID_CREDENTIALS',
      });
      await expect(
        auth.login(
          {
            password: 'new secure password value',
            username: credentials.username,
          },
          '127.0.0.1',
        ),
      ).resolves.toMatchObject({
        user: {
          username: 'admin',
        },
      });
    } finally {
      connection.sqlite.close();
    }
  });
});
