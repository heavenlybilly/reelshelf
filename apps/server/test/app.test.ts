import { describe, it, expect } from 'vitest';
import { buildApp } from '../src/app.js';

describe('application', () => {
  it('opens and migrates SQLite, reports health, and preserves API 404s', async () => {
    const app = await buildApp({
      databasePath: ':memory:',
    });

    try {
      const response = await app.inject('/api/health');
      expect(response.statusCode).toBe(200);
      expect(response.json()).toEqual({
        status: 'ok',
        service: 'reelshelf',
        database: 'ok',
      });
      expect((await app.inject('/api/missing')).statusCode).toBe(404);
    } finally {
      await app.close();
    }
  });
});
