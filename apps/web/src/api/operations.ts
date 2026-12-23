import {
  isOperationHistory,
  type OperationHistory,
} from '@reelshelf/contracts';
import { apiFetch } from './client';

export async function loadOperations(
  signal?: AbortSignal,
): Promise<OperationHistory> {
  const response = await apiFetch('/api/operations', {
    signal,
  });
  const payload: unknown = await response.json();

  if (!response.ok || !isOperationHistory(payload)) {
    throw new Error('Не удалось загрузить историю операций.');
  }

  return payload;
}
