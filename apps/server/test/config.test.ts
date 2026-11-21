import { describe, expect, it } from 'vitest';
import { loadConfig } from '../src/config.js';

describe('configuration', () => {
  it('resolves the database path from the supplied project root', () => {
    const config = loadConfig(
      {
        DATABASE_PATH: 'state/library.sqlite',
      },
      '/tmp/reelshelf-config',
    );

    expect(config.databasePath).toBe(
      '/tmp/reelshelf-config/state/library.sqlite',
    );
  });

  it.each([
    ['PORT', '0'],
    ['PORT', '65536'],
    ['PORT', '1e3'],
    ['PORT', ''],
    ['HOST', 'http://localhost'],
    ['DATABASE_PATH', ''],
    ['LOG_LEVEL', 'invalid'],
    ['SHUTDOWN_TIMEOUT_MS', '1'],
    ['TRANSMISSION_URL', 'http://secret:password@localhost'],
    ['TRANSMISSION_TIMEOUT_MS', '100'],
    ['ADMIN_SETUP_TOKEN', 'too-short'],
    ['AUTH_SECURE_COOKIES', 'yes'],
    ['SESSION_TTL_SECONDS', '60'],
    ['TMDB_LANGUAGE', 'russian'],
    ['TMDB_TIMEOUT_MS', '100'],
  ])('rejects invalid %s without echoing its value', (name, value) => {
    expect(() => {
      loadConfig({
        [name]: value,
      });
    }).toThrow(name);
  });

  it('accepts a complete Transmission connection configuration', () => {
    const config = loadConfig({
      TRANSMISSION_PASSWORD: 'secret-value',
      TRANSMISSION_URL: 'http://transmission:9091/transmission/rpc',
      TRANSMISSION_USERNAME: 'reelshelf',
    });

    expect(config).toMatchObject({
      transmissionPassword: 'secret-value',
      transmissionUrl: 'http://transmission:9091/transmission/rpc',
      transmissionUsername: 'reelshelf',
    });
  });

  it('requires Transmission username and password together', () => {
    expect(() => {
      loadConfig({
        TRANSMISSION_USERNAME: 'reelshelf',
      });
    }).toThrow('TRANSMISSION_USERNAME');
  });
});
