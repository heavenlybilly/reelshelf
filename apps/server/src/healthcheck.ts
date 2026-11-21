/*
 * Docker запускает эту проверку отдельным процессом. Она только читает
 * состояние API и завершается с ненулевым кодом при сетевой ошибке,
 * отрицательном HTTP-ответе или превышении времени ожидания.
 */
const HEALTHCHECK_TIMEOUT_MS = 4_000;
const port = process.env.PORT ?? '3000';

try {
  const response = await fetch(`http://127.0.0.1:${port}/api/health/ready`, {
    signal: AbortSignal.timeout(HEALTHCHECK_TIMEOUT_MS),
  });

  if (!response.ok) {
    process.exitCode = 1;
  }
} catch {
  process.exitCode = 1;
}

export {};
