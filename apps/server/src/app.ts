import Fastify from 'fastify';
import multipart from '@fastify/multipart';
import fastifyStatic from '@fastify/static';
import type { TypeBoxTypeProvider } from '@fastify/type-provider-typebox';
import { HealthSchema } from '@reelshelf/contracts';
import { openDatabase } from './db/index.js';

interface BuildAppOptions {
  databasePath: string;
  staticRoot?: string;
  logger?: boolean;
}

export async function buildApp(options: BuildAppOptions) {
  const app = Fastify({
    logger: options.logger ?? false,
  }).withTypeProvider<TypeBoxTypeProvider>();
  const { sqlite } = openDatabase(options.databasePath);

  app.addHook('onClose', async () => {
    sqlite.close();
  });

  await app.register(multipart, {
    limits: {
      fileSize: 10 * 1024 * 1024,
      files: 1,
    },
  });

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

  if (options.staticRoot) {
    await app.register(fastifyStatic, {
      root: options.staticRoot,
    });

    app.setNotFoundHandler((request, reply) => {
      const pathname = request.url.split('?')[0]!;
      const isPageRequest =
        request.method === 'GET' || request.method === 'HEAD';
      const isApiRequest = pathname === '/api' || pathname.startsWith('/api/');
      const isAssetRequest = pathname.includes('.');

      if (isPageRequest && !isApiRequest && !isAssetRequest) {
        return reply.sendFile('index.html');
      }

      return reply.code(404).send({
        error: 'Not Found',
      });
    });
  }

  return app;
}
