import { describe, expect, it } from 'vitest';
import { loadConfig } from '../src/config.js';

describe('configuration', () => {
  it('resolves paths from the supplied project root', () => {
    const config = loadConfig(
      {
        DATABASE_PATH: 'state/library.sqlite',
        MEDIA_ROOT: 'movies',
      },
      '/tmp/reelshelf-config',
    );

    expect(config.databasePath).toBe(
      '/tmp/reelshelf-config/state/library.sqlite',
    );
    expect(config.mediaRoot).toBe('/tmp/reelshelf-config/movies');
    expect(config.mediaAccessMode).toBe('read-only');
  });

  it.each([
    ['PORT', '0'],
    ['PORT', '65536'],
    ['PORT', '1e3'],
    ['PORT', ''],
    ['HOST', 'http://localhost'],
    ['DATABASE_PATH', ''],
    ['MEDIA_ROOT', ' '],
    ['MEDIA_ACCESS_MODE', 'write'],
    ['LOG_LEVEL', 'invalid'],
    ['SHUTDOWN_TIMEOUT_MS', '1'],
    ['QBITTORRENT_URL', 'http://secret:password@localhost'],
    ['ADMIN_SETUP_TOKEN', 'too-short'],
    ['AUTH_SECURE_COOKIES', 'yes'],
    ['SESSION_TTL_SECONDS', '60'],
  ])('rejects invalid %s without echoing its value', (name, value) => {
    expect(() => {
      loadConfig({
        [name]: value,
      });
    }).toThrow(name);
  });

  it('does not expose integration credentials in the validated config', () => {
    const config = loadConfig({
      QBITTORRENT_PASSWORD: 'secret-value',
    });

    expect(JSON.stringify(config)).not.toContain('secret-value');
  });
});
