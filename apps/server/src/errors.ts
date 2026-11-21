import type { FastifyInstance } from 'fastify';

export class AppError extends Error {
  constructor(
    public readonly code: string,
    message: string,
    public readonly statusCode: number = 500,
  ) {
    super(message);
  }
}

/**
 * Внешний ответ не содержит stack trace, SQL и абсолютных путей.
 * Ожидаемые AppError имеют заранее подготовленный безопасный текст.
 * Неизвестные ошибки не сериализуем даже в журнал целиком: сообщение
 * сторонней библиотеки может содержать секреты или содержимое запроса.
 */
export function registerErrorHandler(app: FastifyInstance): void {
  app.setErrorHandler((error, request, reply) => {
    let statusCode = 500;
    let code = 'INTERNAL_ERROR';
    let message = 'Внутренняя ошибка сервера.';

    if (error instanceof AppError) {
      statusCode = error.statusCode;
      code = error.code;
      message = error.message;
    } else if (error instanceof Error && 'validation' in error) {
      statusCode = 400;
      code = 'VALIDATION_ERROR';
      message = 'Параметры запроса не прошли проверку.';
    } else if (
      error instanceof Error &&
      'statusCode' in error &&
      typeof error.statusCode === 'number' &&
      error.statusCode >= 400 &&
      error.statusCode < 500
    ) {
      statusCode = error.statusCode;
      code = `HTTP_${statusCode}`;
      message = 'Запрос не может быть обработан.';
    }

    if (statusCode >= 500) {
      request.log.error(
        {
          code,
          requestId: request.id,
        },
        'Ошибка обработки запроса.',
      );
    }

    return reply.code(statusCode).send({
      error: {
        code,
        message,
        requestId: request.id,
      },
    });
  });
}
