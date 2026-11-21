import { isHealth, type Health } from '@reelshelf/contracts';

/**
 * Проверяет ответ во время выполнения: тип TypeScript сам по себе
 * не защищает от HTML прокси или несовместимой версии серверного API.
 */
export async function fetchHealth(signal?: AbortSignal): Promise<Health> {
  const response = await fetch('/api/health', {
    signal: signal
      ? AbortSignal.any([signal, AbortSignal.timeout(10_000)])
      : AbortSignal.timeout(10_000),
  });

  if (!response.ok) {
    throw new Error('Сервер недоступен.');
  }

  const payload: unknown = await response.json();

  if (!isHealth(payload)) {
    throw new Error('Сервер вернул неизвестный формат состояния.');
  }

  return payload;
}
