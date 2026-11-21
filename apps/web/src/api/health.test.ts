import { afterEach, describe, expect, it, vi } from 'vitest';
import { fetchHealth } from './health';

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('health API', () => {
  it('rejects a successful response with an invalid contract', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: true,
        json: async () => {
          return {
            status: 'unknown',
          };
        },
      }),
    );

    await expect(fetchHealth()).rejects.toThrow('неизвестный формат');
  });

  it('does not parse the body of a failed request', async () => {
    const parseBody = vi.fn();
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: false,
        json: parseBody,
      }),
    );

    await expect(fetchHealth()).rejects.toThrow('Сервер недоступен');
    expect(parseBody).not.toHaveBeenCalled();
  });
});
