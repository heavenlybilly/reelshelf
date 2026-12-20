import { afterEach, expect, it, vi } from 'vitest';
import { clearAuthState, loadAuthState, useAuthState } from './auth';
import { apiFetch, setUnauthorizedHandler } from './client';

afterEach(() => {
  clearAuthState();
  setUnauthorizedHandler(() => undefined);
  vi.unstubAllGlobals();
});

it('handles 401 once without retrying the mutating request', async () => {
  const authPayload = {
    authenticated: true,
    csrfToken: 'csrf-token',
    setupRequired: false,
    user: {
      id: 1,
      username: 'admin',
    },
  };
  const fetchMock = vi
    .fn()
    .mockResolvedValueOnce({
      json: async () => authPayload,
      ok: true,
      status: 200,
    })
    .mockResolvedValueOnce({
      status: 401,
    });
  vi.stubGlobal('fetch', fetchMock);
  await loadAuthState();
  const unauthorized = vi.fn();
  setUnauthorizedHandler(unauthorized);

  const response = await apiFetch('/api/library/files/1', {
    method: 'DELETE',
  });

  expect(response.status).toBe(401);
  expect(fetchMock).toHaveBeenCalledTimes(2);
  expect(unauthorized).toHaveBeenCalledTimes(1);
  expect(useAuthState().authenticated).toBe(false);
  expect(useAuthState().csrfToken).toBeUndefined();
});

it('refreshes CSRF token after 403 without repeating the mutation', async () => {
  const firstAuth = {
    authenticated: true,
    csrfToken: 'old-token',
    setupRequired: false,
    user: {
      id: 1,
      username: 'admin',
    },
  };
  const refreshedAuth = {
    ...firstAuth,
    csrfToken: 'new-token',
  };
  const fetchMock = vi
    .fn()
    .mockResolvedValueOnce({
      json: async () => firstAuth,
      ok: true,
      status: 200,
    })
    .mockResolvedValueOnce({
      clone: () => ({
        json: async () => ({
          error: {
            code: 'CSRF_INVALID',
            message: 'Проверка безопасности запроса не пройдена.',
          },
        }),
      }),
      status: 403,
    })
    .mockResolvedValueOnce({
      json: async () => refreshedAuth,
      ok: true,
      status: 200,
    });
  vi.stubGlobal('fetch', fetchMock);
  await loadAuthState();

  const response = await apiFetch('/api/library/scan', {
    method: 'POST',
  });

  expect(response.status).toBe(403);
  expect(fetchMock).toHaveBeenCalledTimes(3);
  expect(fetchMock.mock.calls[1]?.[0]).toBe('/api/library/scan');
  expect(fetchMock.mock.calls[2]?.[0]).toBe('/api/auth/status');
  expect(useAuthState().csrfToken).toBe('new-token');
});
