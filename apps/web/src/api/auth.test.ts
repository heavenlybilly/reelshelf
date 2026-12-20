import { afterEach, expect, it, vi } from 'vitest';
import { clearAuthState, loadAuthState, logout, useAuthState } from './auth';

const authenticated = {
  authenticated: true,
  csrfToken: 'old-token',
  setupRequired: false,
  user: {
    id: 1,
    username: 'admin',
  },
};

function mockSession() {
  const fetchMock = vi.fn().mockResolvedValueOnce(Response.json(authenticated));
  vi.stubGlobal('fetch', fetchMock);

  return fetchMock;
}

afterEach(() => {
  clearAuthState();
  vi.unstubAllGlobals();
});

it('clears authentication after confirmed logout', async () => {
  const fetchMock = mockSession().mockResolvedValueOnce(
    Response.json({
      success: true,
    }),
  );
  await loadAuthState();
  await logout();
  expect(useAuthState().authenticated).toBe(false);
  expect(fetchMock).toHaveBeenCalledTimes(2);
});

it('keeps the session when logout returns an HTTP failure', async () => {
  mockSession().mockResolvedValueOnce(
    Response.json(
      {
        error: 'server failure',
      },
      {
        status: 500,
      },
    ),
  );
  await loadAuthState();
  await expect(logout()).rejects.toThrow('Не удалось подтвердить выход');
  expect(useAuthState().authenticated).toBe(true);
});

it('keeps the session when the logout request fails on the network', async () => {
  mockSession().mockRejectedValueOnce(new Error('offline'));
  await loadAuthState();
  await expect(logout()).rejects.toThrow('Не удалось подтвердить выход');
  expect(useAuthState().csrfToken).toBe('old-token');
});

it('refreshes CSRF and allows manual retry without repeating logout automatically', async () => {
  const fetchMock = mockSession()
    .mockResolvedValueOnce(
      Response.json(
        {
          error: {
            code: 'CSRF_INVALID',
          },
        },
        {
          status: 403,
        },
      ),
    )
    .mockResolvedValueOnce(
      Response.json({
        ...authenticated,
        csrfToken: 'new-token',
      }),
    )
    .mockResolvedValueOnce(
      Response.json({
        success: true,
      }),
    );
  await loadAuthState();
  await expect(logout()).rejects.toThrow('Не удалось подтвердить выход');
  expect(fetchMock).toHaveBeenCalledTimes(3);
  expect(useAuthState().csrfToken).toBe('new-token');
  await logout();
  expect(fetchMock).toHaveBeenLastCalledWith('/api/auth/logout', {
    headers: {
      'x-csrf-token': 'new-token',
    },
    method: 'POST',
  });
  expect(useAuthState().authenticated).toBe(false);
});

it('clears local state when the server confirms the session is already gone', async () => {
  mockSession().mockResolvedValueOnce(
    new Response(null, {
      status: 401,
    }),
  );
  await loadAuthState();
  await logout();
  expect(useAuthState().authenticated).toBe(false);
});
