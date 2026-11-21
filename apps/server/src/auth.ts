import {
  createHash,
  randomBytes,
  scrypt as scryptCallback,
  timingSafeEqual,
} from 'node:crypto';
import { promisify } from 'node:util';
import cookie from '@fastify/cookie';
import type Database from 'better-sqlite3';
import type { FastifyInstance, FastifyReply, FastifyRequest } from 'fastify';
import {
  AuthCredentialsSchema,
  AuthSetupSchema,
  AuthStateSchema,
  type AuthState,
  type AuthCredentials,
  type AuthSetup,
  type AuthUser,
} from '@reelshelf/contracts';
import { AppError } from './errors.js';

const scrypt = promisify(scryptCallback);
const SESSION_COOKIE = 'reelshelf_session';
const CSRF_HEADER = 'x-csrf-token';
const MAX_LOGIN_FAILURES = 5;
const LOGIN_WINDOW_MS = 15 * 60 * 1000;
const LOGIN_BLOCK_MS = 15 * 60 * 1000;

interface AuthOptions {
  secureCookies: boolean;
  sessionTtlSeconds: number;
  setupToken?: string;
}

interface AdministratorRow extends AuthUser {
  passwordHash: string;
}

interface SessionRow extends AuthUser {
  sessionId: string;
  csrfHash: string;
  expiresAt: number;
}

declare module 'fastify' {
  interface FastifyRequest {
    authUser?: AuthUser;
    authSessionId?: string;
    authCsrfHash?: string;
  }
}

function hashToken(token: string): string {
  return createHash('sha256').update(token).digest('hex');
}

function compareSecrets(left: string, right: string): boolean {
  const leftHash = Buffer.from(hashToken(left), 'hex');
  const rightHash = Buffer.from(hashToken(right), 'hex');

  return timingSafeEqual(leftHash, rightHash);
}

function tokenMatchesHash(token: string, expectedHash: string): boolean {
  const actual = Buffer.from(hashToken(token), 'hex');
  const expected = Buffer.from(expectedHash, 'hex');

  return actual.length === expected.length && timingSafeEqual(actual, expected);
}

async function hashPassword(password: string): Promise<string> {
  const salt = randomBytes(16);
  const derived = (await scrypt(password, salt, 64)) as Buffer;

  return `scrypt$${salt.toString('base64url')}$${derived.toString('base64url')}`;
}

async function verifyPassword(
  password: string,
  storedHash: string,
): Promise<boolean> {
  const [algorithm, saltText, hashText] = storedHash.split('$');

  if (algorithm !== 'scrypt' || !saltText || !hashText) {
    return false;
  }

  const salt = Buffer.from(saltText, 'base64url');
  const expected = Buffer.from(hashText, 'base64url');
  const actual = (await scrypt(password, salt, expected.length)) as Buffer;

  return actual.length === expected.length && timingSafeEqual(actual, expected);
}

function isStateChangingMethod(method: string): boolean {
  return !['GET', 'HEAD', 'OPTIONS'].includes(method);
}

function isPublicApiPath(pathname: string): boolean {
  return (
    pathname.startsWith('/api/health') ||
    pathname === '/api/auth/status' ||
    pathname === '/api/auth/setup' ||
    pathname === '/api/auth/login'
  );
}

/**
 * Хранилище авторизации использует только хеши сессионных и CSRF-токенов.
 * Кража SQLite сама по себе не даёт готовую cookie. Истёкшие сессии
 * удаляются при обращении, а смена пароля отзывает их одной транзакцией.
 */
export class AuthService {
  constructor(
    private readonly sqlite: Database.Database,
    private readonly options: AuthOptions,
  ) {}

  isSetupRequired(): boolean {
    const row = this.sqlite
      .prepare('SELECT 1 FROM administrators LIMIT 1')
      .get();

    return row === undefined;
  }

  async setup(
    input: AuthSetup,
  ): Promise<{ token: string; csrfToken: string; user: AuthUser }> {
    if (!this.isSetupRequired()) {
      throw new AppError(
        'AUTH_ALREADY_CONFIGURED',
        'Администратор уже создан.',
        409,
      );
    }

    if (
      !this.options.setupToken ||
      !compareSecrets(input.setupToken, this.options.setupToken)
    ) {
      throw new AppError(
        'AUTH_SETUP_DENIED',
        'Неверный код первоначальной настройки.',
        403,
      );
    }

    const now = Date.now();
    const passwordHash = await hashPassword(input.password);

    try {
      this.sqlite
        .prepare(
          `
          INSERT INTO administrators
            (id, username, password_hash, created_at, updated_at)
          VALUES (1, ?, ?, ?, ?)
        `,
        )
        .run(input.username, passwordHash, now, now);
    } catch {
      throw new AppError(
        'AUTH_ALREADY_CONFIGURED',
        'Администратор уже создан.',
        409,
      );
    }

    return this.createSession({
      id: 1,
      username: input.username,
    });
  }

  async login(
    input: AuthCredentials,
    remoteAddress: string,
  ): Promise<{ token: string; csrfToken: string; user: AuthUser }> {
    const attemptKey = hashToken(
      `${remoteAddress}\0${input.username.toLowerCase()}`,
    );
    this.assertLoginAllowed(attemptKey);
    const administrator = this.sqlite
      .prepare(
        `
        SELECT id, username, password_hash AS passwordHash
        FROM administrators
        WHERE username = ? COLLATE NOCASE
      `,
      )
      .get(input.username) as AdministratorRow | undefined;

    /*
     * Даже для неизвестного имени выполняем scrypt с фиктивным хешем.
     * Это уменьшает различие времени ответа и не раскрывает существование
     * учётной записи. Клиент всегда получает одинаковую ошибку входа.
     */
    const fallbackHash = await hashPassword('invalid-password-placeholder');
    const passwordMatches = await verifyPassword(
      input.password,
      administrator?.passwordHash ?? fallbackHash,
    );

    if (!administrator || !passwordMatches) {
      this.recordLoginFailure(attemptKey);
      throw new AppError(
        'AUTH_INVALID_CREDENTIALS',
        'Неверное имя пользователя или пароль.',
        401,
      );
    }

    this.sqlite
      .prepare('DELETE FROM login_attempts WHERE key = ?')
      .run(attemptKey);

    return this.createSession(administrator);
  }

  authenticate(request: FastifyRequest): AuthUser | undefined {
    const token = request.cookies[SESSION_COOKIE];

    if (!token) {
      return undefined;
    }

    const now = Date.now();
    const session = this.sqlite
      .prepare(
        `
        SELECT s.id AS sessionId, s.csrf_hash AS csrfHash,
          s.expires_at AS expiresAt, a.id, a.username
        FROM auth_sessions s
        JOIN administrators a ON a.id = s.administrator_id
        WHERE s.token_hash = ?
      `,
      )
      .get(hashToken(token)) as SessionRow | undefined;

    if (!session || session.expiresAt <= now) {
      if (session) {
        this.sqlite
          .prepare('DELETE FROM auth_sessions WHERE id = ?')
          .run(session.sessionId);
      }

      return undefined;
    }

    request.authSessionId = session.sessionId;
    request.authCsrfHash = session.csrfHash;
    request.authUser = {
      id: session.id,
      username: session.username,
    };
    this.sqlite
      .prepare('UPDATE auth_sessions SET last_seen_at = ? WHERE id = ?')
      .run(now, session.sessionId);

    return request.authUser;
  }

  refreshCsrf(request: FastifyRequest): string {
    if (!request.authSessionId) {
      throw new AppError('AUTH_REQUIRED', 'Требуется вход.', 401);
    }

    const csrfToken = randomBytes(32).toString('base64url');
    const csrfHash = hashToken(csrfToken);
    this.sqlite
      .prepare('UPDATE auth_sessions SET csrf_hash = ? WHERE id = ?')
      .run(csrfHash, request.authSessionId);
    request.authCsrfHash = csrfHash;

    return csrfToken;
  }

  validateCsrf(request: FastifyRequest): void {
    const header = request.headers[CSRF_HEADER];

    if (
      typeof header !== 'string' ||
      !request.authCsrfHash ||
      !tokenMatchesHash(header, request.authCsrfHash)
    ) {
      throw new AppError(
        'CSRF_INVALID',
        'Проверка безопасности запроса не пройдена.',
        403,
      );
    }
  }

  logout(request: FastifyRequest): void {
    if (request.authSessionId) {
      this.sqlite
        .prepare('DELETE FROM auth_sessions WHERE id = ?')
        .run(request.authSessionId);
    }
  }

  async resetPassword(username: string, password: string): Promise<void> {
    const administrator = this.sqlite
      .prepare(
        'SELECT id FROM administrators WHERE username = ? COLLATE NOCASE',
      )
      .get(username) as { id: number } | undefined;

    if (!administrator) {
      throw new AppError(
        'AUTH_USER_NOT_FOUND',
        'Администратор не найден.',
        404,
      );
    }

    const transaction = this.sqlite.transaction((passwordHash: string) => {
      this.sqlite
        .prepare(
          'UPDATE administrators SET password_hash = ?, updated_at = ? WHERE id = ?',
        )
        .run(passwordHash, Date.now(), administrator.id);
      this.sqlite
        .prepare('DELETE FROM auth_sessions WHERE administrator_id = ?')
        .run(administrator.id);
    });

    const passwordHash = await hashPassword(password);
    transaction(passwordHash);
  }

  private createSession(user: AuthUser): {
    token: string;
    csrfToken: string;
    user: AuthUser;
  } {
    const token = randomBytes(32).toString('base64url');
    const csrfToken = randomBytes(32).toString('base64url');
    const now = Date.now();

    this.sqlite
      .prepare('DELETE FROM auth_sessions WHERE expires_at <= ?')
      .run(now);

    this.sqlite
      .prepare(
        `
      INSERT INTO auth_sessions
        (id, administrator_id, token_hash, csrf_hash, created_at,
         expires_at, last_seen_at)
      VALUES (?, ?, ?, ?, ?, ?, ?)
    `,
      )
      .run(
        randomBytes(16).toString('hex'),
        user.id,
        hashToken(token),
        hashToken(csrfToken),
        now,
        now + this.options.sessionTtlSeconds * 1000,
        now,
      );

    return {
      token,
      csrfToken,
      user,
    };
  }

  private assertLoginAllowed(key: string): void {
    const attempt = this.sqlite
      .prepare(
        'SELECT blocked_until AS blockedUntil FROM login_attempts WHERE key = ?',
      )
      .get(key) as { blockedUntil: number | null } | undefined;

    if (attempt?.blockedUntil && attempt.blockedUntil > Date.now()) {
      throw new AppError(
        'AUTH_RATE_LIMITED',
        'Слишком много попыток входа. Повторите позже.',
        429,
      );
    }
  }

  private recordLoginFailure(key: string): void {
    const now = Date.now();
    const attempt = this.sqlite
      .prepare(
        `
        SELECT failures, window_started_at AS windowStartedAt
        FROM login_attempts WHERE key = ?
      `,
      )
      .get(key) as { failures: number; windowStartedAt: number } | undefined;
    const inCurrentWindow =
      attempt && now - attempt.windowStartedAt < LOGIN_WINDOW_MS;
    const failures = inCurrentWindow ? attempt.failures + 1 : 1;
    const windowStartedAt = inCurrentWindow ? attempt.windowStartedAt : now;
    const blockedUntil =
      failures >= MAX_LOGIN_FAILURES ? now + LOGIN_BLOCK_MS : null;

    this.sqlite
      .prepare(
        `
      INSERT INTO login_attempts (key, failures, window_started_at, blocked_until)
      VALUES (?, ?, ?, ?)
      ON CONFLICT(key) DO UPDATE SET
        failures = excluded.failures,
        window_started_at = excluded.window_started_at,
        blocked_until = excluded.blocked_until
    `,
      )
      .run(key, failures, windowStartedAt, blockedUntil);
  }
}

function setSessionCookie(
  reply: FastifyReply,
  token: string,
  options: AuthOptions,
): void {
  reply.setCookie(SESSION_COOKIE, token, {
    httpOnly: true,
    maxAge: options.sessionTtlSeconds,
    path: '/',
    sameSite: 'strict',
    secure: options.secureCookies,
  });
}

export async function registerAuth(
  app: FastifyInstance,
  sqlite: Database.Database,
  options: AuthOptions,
): Promise<AuthService> {
  await app.register(cookie);
  const auth = new AuthService(sqlite, options);

  if (auth.isSetupRequired() && !options.setupToken) {
    throw new AppError(
      'AUTH_SETUP_TOKEN_REQUIRED',
      'ADMIN_SETUP_TOKEN обязателен до создания администратора.',
    );
  }

  app.addHook('onRequest', async (request, reply) => {
    const pathname = request.url.split('?')[0] ?? '/';
    auth.authenticate(request);

    if (pathname.startsWith('/api/auth/')) {
      reply.header('cache-control', 'no-store');
    }

    if (!pathname.startsWith('/api/') || isPublicApiPath(pathname)) {
      return;
    }

    if (!request.authUser) {
      throw new AppError('AUTH_REQUIRED', 'Требуется вход.', 401);
    }

    if (isStateChangingMethod(request.method)) {
      auth.validateCsrf(request);
    }
  });

  app.addHook('preHandler', async (request, reply) => {
    const pathname = request.url.split('?')[0] ?? '/';
    const isHtmlNavigation =
      request.method === 'GET' &&
      request.headers.accept?.includes('text/html') === true;
    const isPublicPage = pathname === '/login' || pathname === '/setup';

    /*
     * В production HTML раздаёт Fastify, поэтому закрываем прямой переход
     * до отправки index.html. В dev HTML раздаёт Vite, и тот же результат
     * обеспечивает router guard после проверки серверной сессии.
     */
    if (isHtmlNavigation && !isPublicPage && !request.authUser) {
      const redirect = encodeURIComponent(request.url);

      return reply.redirect(`/login?redirect=${redirect}`);
    }
  });

  app.get(
    '/api/auth/status',
    {
      schema: {
        response: {
          200: AuthStateSchema,
        },
      },
    },
    async (request): Promise<AuthState> => {
      if (!request.authUser) {
        return {
          authenticated: false,
          setupRequired: auth.isSetupRequired(),
        };
      }

      return {
        authenticated: true,
        setupRequired: false,
        csrfToken: auth.refreshCsrf(request),
        user: request.authUser,
      };
    },
  );

  app.post(
    '/api/auth/setup',
    {
      schema: {
        body: AuthSetupSchema,
        response: {
          200: AuthStateSchema,
        },
      },
    },
    async (request, reply): Promise<AuthState> => {
      const session = await auth.setup(request.body as AuthSetup);
      setSessionCookie(reply, session.token, options);

      return {
        authenticated: true,
        setupRequired: false,
        csrfToken: session.csrfToken,
        user: session.user,
      };
    },
  );

  app.post(
    '/api/auth/login',
    {
      schema: {
        body: AuthCredentialsSchema,
        response: {
          200: AuthStateSchema,
        },
      },
    },
    async (request, reply): Promise<AuthState> => {
      const session = await auth.login(
        request.body as AuthCredentials,
        request.ip,
      );
      setSessionCookie(reply, session.token, options);

      return {
        authenticated: true,
        setupRequired: false,
        csrfToken: session.csrfToken,
        user: session.user,
      };
    },
  );

  app.post('/api/auth/logout', async (request, reply) => {
    auth.logout(request);
    reply.clearCookie(SESSION_COOKIE, {
      path: '/',
    });

    return {
      success: true,
    };
  });

  return auth;
}
