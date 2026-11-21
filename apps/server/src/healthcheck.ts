/*
 * Docker запускает эту проверку отдельным процессом. Она только читает
 * состояние процесса и завершается с ненулевым кодом при сетевой ошибке.
 * Readiness намеренно не используется: до выбора медиатеки приложение должно
 * оставаться доступным, чтобы пользователь мог завершить настройку.
 */
const HEALTHCHECK_TIMEOUT_MS = 4_000;
const port = process.env.PORT ?? '3000';

try {
  const response = await fetch(`http://127.0.0.1:${port}/api/health/live`, {
    signal: AbortSignal.timeout(HEALTHCHECK_TIMEOUT_MS),
  });

  if (!response.ok) {
    process.exitCode = 1;
  }
} catch {
  process.exitCode = 1;
}

export {};
