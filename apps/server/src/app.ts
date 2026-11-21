import Fastify, { type FastifyInstance } from 'fastify';
import multipart from '@fastify/multipart';
import fastifyStatic from '@fastify/static';
import type { TypeBoxTypeProvider } from '@fastify/type-provider-typebox';
import {
  LivenessSchema,
  ApiErrorSchema,
  HealthSchema,
  MediaPathInputSchema,
  ReadinessSchema,
  SettingsSchema,
  type MediaPathInput,
  type Readiness,
} from '@reelshelf/contracts';
import { openDatabase } from './db/index.js';
import { AppError, registerErrorHandler } from './errors.js';
import {
  checkMediaDirectory,
  prepareDatabaseDirectory,
  resolveMediaDirectory,
} from './storage.js';
import { SettingsStore } from './settings.js';
import { Lifecycle } from './lifecycle.js';
import { registerAuth } from './auth.js';
import { registerLibrary } from './library.js';
import { MovieMetadataMatcher, TmdbClient } from './tmdb.js';
import { registerDownloads, TransmissionClient } from './downloads.js';

interface BuildAppOptions {
  adminSetupToken?: string;
  authSecureCookies?: boolean;
  databasePath: string;
  transmissionPassword?: string;
  transmissionTimeoutMs?: number;
  transmissionUrl?: string;
  transmissionUsername?: string;
  sessionTtlSeconds?: number;
  staticRoot?: string;
  logger?: boolean;
  logLevel?: string;
  lifecycle?: Lifecycle;
  tmdbApiToken?: string;
  tmdbLanguage?: string;
  tmdbTimeoutMs?: number;
}

const MAX_TORRENT_SIZE_BYTES = 10 * 1024 * 1024;

/**
 * Подготавливает БД и настройки до открытия порта. Недоступная медиатека
 * отражается в readiness, но не блокирует интерфейс диагностики.
 * При успешном создании вызывающий код обязан вызвать close().
 */
export async function buildApp(
  options: BuildAppOptions,
): Promise<FastifyInstance> {
  await prepareDatabaseDirectory(options.databasePath);
  let connection: ReturnType<typeof openDatabase>;

  try {
    connection = openDatabase(options.databasePath);
  } catch {
    throw new AppError(
      'DATABASE_UNAVAILABLE',
      'Не удалось открыть SQLite или применить миграции. Проверьте DATABASE_PATH и резервную копию.',
    );
  }

  const { sqlite } = connection;
  const lifecycle = options.lifecycle ?? new Lifecycle();
  const app = Fastify({
    logger: options.logger
      ? {
          level: options.logLevel ?? 'info',
          serializers: {
            req(request: { method: string }) {
              /* Не журналируем URL и query: они могут содержать секреты. */
              return {
                method: request.method,
              };
            },
          },
          redact: [
            'req.headers.authorization',
            'req.headers.cookie',
            'res.headers["set-cookie"]',
          ],
        }
      : false,
  }).withTypeProvider<TypeBoxTypeProvider>();

  app.addHook('preClose', async () => {
    await lifecycle.stop();
  });
  app.addHook('onClose', async () => {
    sqlite.close();
  });

  registerErrorHandler(app);

  try {
    const settings = new SettingsStore(sqlite);
    await app.register(multipart, {
      limits: {
        fileSize: MAX_TORRENT_SIZE_BYTES,
        files: 1,
      },
    });

    await registerAuth(app, sqlite, {
      secureCookies: options.authSecureCookies ?? false,
      sessionTtlSeconds: options.sessionTtlSeconds ?? 604800,
      setupToken: options.adminSetupToken,
    });
    const metadataMatcher = options.tmdbApiToken
      ? new MovieMetadataMatcher(
          sqlite,
          new TmdbClient({
            apiToken: options.tmdbApiToken,
            language: options.tmdbLanguage ?? 'ru-RU',
            timeoutMs: options.tmdbTimeoutMs ?? 5000,
          }),
        )
      : undefined;
    const library = registerLibrary(
      app,
      sqlite,
      lifecycle,
      settings,
      metadataMatcher,
    );
    const torrentClient = options.transmissionUrl
      ? new TransmissionClient({
          baseUrl: options.transmissionUrl,
          password: options.transmissionPassword,
          timeoutMs: options.transmissionTimeoutMs ?? 5000,
          username: options.transmissionUsername,
        })
      : undefined;
    registerDownloads(app, torrentClient);

    app.addHook('onRequest', async (request) => {
      if (lifecycle.stopping && !request.url.startsWith('/api/health/')) {
        throw new AppError('SERVER_STOPPING', 'Сервер завершает работу.', 503);
      }
    });

    app.get(
      '/api/health/live',
      {
        schema: {
          response: {
            200: LivenessSchema,
          },
        },
      },
      async () => {
        return {
          status: 'alive' as const,
        };
      },
    );

    /* Старый endpoint остаётся для совместимости интерфейса проверки БД. */
    app.get(
      '/api/health',
      {
        schema: {
          response: {
            200: HealthSchema,
          },
        },
      },
      async () => {
        sqlite.prepare('SELECT 1').get();

        return {
          status: 'ok' as const,
          service: 'reelshelf' as const,
          database: 'ok' as const,
        };
      },
    );

    app.get(
      '/api/health/ready',
      {
        schema: {
          response: {
            200: ReadinessSchema,
            503: ReadinessSchema,
          },
        },
      },
      async (_request, reply) => {
        let database: Readiness['database'] = 'ok';

        try {
          sqlite.prepare('SELECT 1').get();
          settings.read();
        } catch {
          database = 'error';
        }

        const media = await checkMediaDirectory(settings.read().mediaPath);
        const ready =
          database === 'ok' && media.status === 'ok' && !lifecycle.stopping;

        return reply.code(ready ? 200 : 503).send({
          status: ready ? 'ready' : 'not_ready',
          database,
          media,
          shuttingDown: lifecycle.stopping,
        });
      },
    );

    app.get(
      '/api/settings',
      {
        schema: {
          response: {
            200: SettingsSchema,
            500: ApiErrorSchema,
          },
        },
      },
      async () => {
        return settings.read();
      },
    );

    app.put<{ Body: MediaPathInput }>(
      '/api/settings/media-path',
      {
        schema: {
          body: MediaPathInputSchema,
          response: {
            200: SettingsSchema,
            400: ApiErrorSchema,
            409: ApiErrorSchema,
            500: ApiErrorSchema,
          },
        },
      },
      async (request) => {
        const mediaPath = await resolveMediaDirectory(request.body.mediaPath);
        const updated = settings.updateMediaPath(
          mediaPath,
          request.body.revision,
        );
        library.setMediaRoot(mediaPath);

        return updated;
      },
    );

    if (options.staticRoot) {
      await app.register(fastifyStatic, {
        root: options.staticRoot,
      });
    }

    /*
     * Прямые переходы Vue Router получают index.html, но отсутствующие
     * API и ассеты должны возвращать JSON-ошибку, а не успешный HTML.
     */
    app.setNotFoundHandler((request, reply) => {
      const pathname = request.url.split('?')[0] ?? '/';
      const isPageRequest =
        request.method === 'GET' || request.method === 'HEAD';
      const isApiRequest = pathname === '/api' || pathname.startsWith('/api/');
      const isAssetRequest = pathname.includes('.');

      if (
        options.staticRoot &&
        isPageRequest &&
        !isApiRequest &&
        !isAssetRequest
      ) {
        return reply.sendFile('index.html');
      }

      throw new AppError('NOT_FOUND', 'Ресурс не найден.', 404);
    });

    return app;
  } catch (error) {
    await app.close();
    throw error;
  }
}
