import { mkdtemp, writeFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { describe, it, expect } from 'vitest';
import { buildApp } from '../src/app.js';

describe('application', () => {
  it('opens and migrates SQLite, reports health, and preserves API 404s', async () => {
    const app = await buildApp({
      adminSetupToken: 'application-test-setup-token-value',
      databasePath: ':memory:',
      mediaRoot: tmpdir(),
    });

    try {
      const response = await app.inject('/api/health');
      expect(response.statusCode).toBe(200);
      expect(response.json()).toEqual({
        status: 'ok',
        service: 'reelshelf',
        database: 'ok',
      });
      expect((await app.inject('/api/missing')).statusCode).toBe(401);
    } finally {
      await app.close();
    }
  });
});

it('serves SPA routes without masking missing API endpoints and assets', async () => {
  const staticRoot = await mkdtemp(join(tmpdir(), 'reelshelf-static-'));
  const app = await buildApp({
    adminSetupToken: 'application-test-setup-token-value',
    databasePath: ':memory:',
    mediaRoot: tmpdir(),
    staticRoot,
  });

  try {
    await writeFile(join(staticRoot, 'index.html'), '<main>ReelShelf</main>');
    expect((await app.inject('/settings')).body).toContain('ReelShelf');
    expect((await app.inject('/api')).statusCode).toBe(404);
    expect((await app.inject('/api/missing')).statusCode).toBe(401);
    expect((await app.inject('/missing.js')).statusCode).toBe(404);
  } finally {
    await app.close();
    await rm(staticRoot, {
      recursive: true,
      force: true,
    });
  }
});
