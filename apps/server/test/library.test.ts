import {
  access,
  mkdtemp,
  mkdir,
  rm,
  symlink,
  writeFile,
} from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, describe, expect, it } from 'vitest';
import { openDatabase } from '../src/db/index.js';
import { LibraryService, parseCanonicalMediaPath } from '../src/library.js';
import { Lifecycle } from '../src/lifecycle.js';

const directories: string[] = [];

async function temporaryDirectory(): Promise<string> {
  const directory = await mkdtemp(join(tmpdir(), 'reelshelf-library-'));
  directories.push(directory);

  return directory;
}

async function waitForScan(library: LibraryService): Promise<void> {
  const deadline = Date.now() + 3000;

  while (library.readState().scan?.status === 'running') {
    if (Date.now() >= deadline) {
      throw new Error('Library scan did not finish in time');
    }

    await new Promise((resolvePromise) => {
      setTimeout(resolvePromise, 10);
    });
  }
}

afterEach(async () => {
  for (const directory of directories.splice(0)) {
    await rm(directory, {
      force: true,
      recursive: true,
    });
  }
});

describe('library scanner', () => {
  it('recognizes only the exact canonical movie structure', () => {
    expect(
      parseCanonicalMediaPath('The Matrix (1999)/The Matrix (1999).mkv'),
    ).toEqual({
      status: 'valid',
      title: 'The Matrix',
      year: 1999,
    });
    expect(
      parseCanonicalMediaPath('The Matrix (1999)/release-name.mkv'),
    ).toEqual({
      status: 'invalid',
      title: 'The Matrix',
      year: 1999,
    });
    expect(parseCanonicalMediaPath('release-name.1999.1080p.mkv')).toEqual({
      status: 'unmatched',
      title: null,
      year: null,
    });
  });

  it('finds nested videos and reconciles added, changed and removed files', async () => {
    const workspace = await temporaryDirectory();
    const mediaRoot = join(workspace, 'media');
    const outsideRoot = join(workspace, 'outside');
    await mkdir(join(mediaRoot, 'Movies'), {
      recursive: true,
    });
    await mkdir(outsideRoot);
    await writeFile(
      join(mediaRoot, 'Movies', 'Unknown.Release.[x].mkv'),
      'one',
    );
    await writeFile(join(mediaRoot, 'ignore.txt'), 'not a video');
    await writeFile(join(outsideRoot, 'outside.mp4'), 'secret');
    await symlink(outsideRoot, join(mediaRoot, 'linked-outside'));

    const connection = openDatabase(':memory:');
    const lifecycle = new Lifecycle();
    const library = new LibraryService(connection.sqlite, mediaRoot, lifecycle);

    try {
      library.startScan('manual');
      await waitForScan(library);
      const first = library.readState();
      expect(first.scan).toMatchObject({
        addedFiles: 1,
        discoveredFiles: 1,
        removedFiles: 0,
        status: 'completed',
      });
      expect(first.files).toHaveLength(1);
      expect(first.files[0]).toMatchObject({
        displayName: 'Unknown.Release.[x]',
        relativePath: 'Movies/Unknown.Release.[x].mkv',
        sizeBytes: 3,
      });

      await writeFile(
        join(mediaRoot, 'Movies', 'Unknown.Release.[x].mkv'),
        'changed content',
      );
      await writeFile(join(mediaRoot, 'Second Film.MP4'), 'second');
      library.startScan('manual');
      await waitForScan(library);
      expect(library.readState().scan).toMatchObject({
        addedFiles: 1,
        changedFiles: 1,
        discoveredFiles: 2,
      });

      await rm(join(mediaRoot, 'Movies', 'Unknown.Release.[x].mkv'));
      library.startScan('manual');
      await waitForScan(library);
      const third = library.readState();
      expect(third.scan).toMatchObject({
        discoveredFiles: 1,
        removedFiles: 1,
      });
      expect(third.files.map((file) => file.relativePath)).toEqual([
        'Second Film.MP4',
      ]);
    } finally {
      await lifecycle.stop();
      connection.sqlite.close();
    }
  });

  it('preserves indexed files when the media root becomes unavailable', async () => {
    const mediaRoot = await temporaryDirectory();
    await writeFile(join(mediaRoot, 'Keep Me.webm'), 'video');
    const connection = openDatabase(':memory:');
    const lifecycle = new Lifecycle();
    const library = new LibraryService(connection.sqlite, mediaRoot, lifecycle);

    try {
      library.startScan('manual');
      await waitForScan(library);
      expect(library.readState().files).toHaveLength(1);
      await rm(mediaRoot, {
        recursive: true,
      });
      library.startScan('scheduled');
      await waitForScan(library);
      const state = library.readState();
      expect(state.files).toHaveLength(1);
      expect(state.scan).toMatchObject({
        errorCount: 1,
        status: 'failed',
        trigger: 'scheduled',
      });
    } finally {
      await lifecycle.stop();
      connection.sqlite.close();
    }
  });

  it('creates canonical movies and preserves a manual card on rescanning', async () => {
    const mediaRoot = await temporaryDirectory();
    await mkdir(join(mediaRoot, 'The Matrix (1999)'));
    await mkdir(join(mediaRoot, 'Incorrect (2001)'));
    await writeFile(
      join(mediaRoot, 'The Matrix (1999)', 'The Matrix (1999).mkv'),
      'canonical',
    );
    await writeFile(
      join(mediaRoot, 'Incorrect (2001)', 'release-name.mp4'),
      'manual',
    );
    const connection = openDatabase(':memory:');
    const lifecycle = new Lifecycle();
    const library = new LibraryService(connection.sqlite, mediaRoot, lifecycle);

    try {
      library.startScan('manual');
      await waitForScan(library);
      const initial = library.readState();
      const canonical = initial.files.find((file) => {
        return file.structureStatus === 'valid';
      });
      const incorrect = initial.files.find((file) => {
        return file.structureStatus === 'invalid';
      });
      expect(canonical).toMatchObject({
        extension: '.mkv',
        movie: {
          originalTitle: 'The Matrix',
          releaseYear: 1999,
        },
        originalFileName: 'The Matrix (1999).mkv',
      });
      expect(incorrect?.movie).toBeNull();

      const saved = library.saveMovie(incorrect!.id, {
        imdbId: 'tt0120737',
        originalTitle: 'The Lord of the Rings',
        releaseYear: 2001,
        tmdbId: 120,
      });
      expect(saved).toMatchObject({
        movie: {
          imdbId: 'tt0120737',
          originalTitle: 'The Lord of the Rings',
          releaseYear: 2001,
          tmdbId: 120,
        },
        structureStatus: 'invalid',
      });

      library.startScan('manual');
      await waitForScan(library);
      expect(
        library.readState().files.find((file) => file.id === incorrect!.id),
      ).toMatchObject({
        movie: {
          originalTitle: 'The Lord of the Rings',
        },
      });
    } finally {
      await lifecycle.stop();
      connection.sqlite.close();
    }
  });

  it('runs periodic scanning with only one active operation', async () => {
    const mediaRoot = await temporaryDirectory();
    await writeFile(join(mediaRoot, 'Periodic.mp4'), 'video');
    const connection = openDatabase(':memory:');
    const lifecycle = new Lifecycle();
    const library = new LibraryService(connection.sqlite, mediaRoot, lifecycle);

    try {
      library.startPeriodic(0.02);
      const deadline = Date.now() + 3000;

      while (library.readState().scan === null) {
        if (Date.now() >= deadline) {
          throw new Error('Periodic scan did not start in time');
        }

        await new Promise((resolvePromise) => {
          setTimeout(resolvePromise, 10);
        });
      }

      await waitForScan(library);
      expect(library.readState()).toMatchObject({
        files: [
          {
            relativePath: 'Periodic.mp4',
          },
        ],
        scan: {
          status: 'completed',
          trigger: 'scheduled',
        },
      });
    } finally {
      library.stopPeriodic();
      await lifecycle.stop();
      connection.sqlite.close();
    }
  });

  it('previews and applies a canonical rename without overwriting files', async () => {
    const mediaRoot = await temporaryDirectory();
    await mkdir(join(mediaRoot, 'Old Title (2000)'));
    await writeFile(
      join(mediaRoot, 'Old Title (2000)', 'Old Title (2000).mkv'),
      'movie',
    );
    await mkdir(join(mediaRoot, 'Occupied (2002)'));
    await writeFile(
      join(mediaRoot, 'Occupied (2002)', 'Occupied (2002).mkv'),
      'occupied',
    );
    const connection = openDatabase(':memory:');
    const lifecycle = new Lifecycle();
    const library = new LibraryService(connection.sqlite, mediaRoot, lifecycle);

    try {
      library.startScan('manual');
      await waitForScan(library);
      const file = library
        .readState()
        .files.find((item) => item.displayName === 'Old Title');
      const preview = await library.previewRename(file!.id, {
        originalTitle: 'New Title',
        releaseYear: 2001,
      });
      expect(preview).toEqual({
        conflict: false,
        currentPath: 'Old Title (2000)/Old Title (2000).mkv',
        targetPath: 'New Title (2001)/New Title (2001).mkv',
      });
      expect(
        await library.previewRename(file!.id, {
          originalTitle: 'Occupied',
          releaseYear: 2002,
        }),
      ).toMatchObject({
        conflict: true,
      });

      const renamed = await library.renameFile(file!.id, {
        originalTitle: 'New Title',
        releaseYear: 2001,
      });
      expect(renamed).toMatchObject({
        originalFileName: 'New Title (2001).mkv',
        relativePath: 'New Title (2001)/New Title (2001).mkv',
        structureStatus: 'valid',
        movie: {
          originalTitle: 'New Title',
          releaseYear: 2001,
        },
      });
      await expect(
        access(join(mediaRoot, 'New Title (2001)', 'New Title (2001).mkv')),
      ).resolves.toBeUndefined();
      await expect(
        access(join(mediaRoot, 'Old Title (2000)', 'Old Title (2000).mkv')),
      ).rejects.toMatchObject({
        code: 'ENOENT',
      });
    } finally {
      await lifecycle.stop();
      connection.sqlite.close();
    }
  });

  it('moves a file to trash, restores it and deletes it permanently', async () => {
    const mediaRoot = await temporaryDirectory();
    await mkdir(join(mediaRoot, 'Disposable (2010)'));
    await writeFile(
      join(mediaRoot, 'Disposable (2010)', 'Disposable (2010).mp4'),
      'movie',
    );
    const connection = openDatabase(':memory:');
    const lifecycle = new Lifecycle();
    const library = new LibraryService(connection.sqlite, mediaRoot, lifecycle);

    try {
      library.startScan('manual');
      await waitForScan(library);
      const file = library.readState().files[0]!;
      const trash = await library.moveToTrash(file.id);
      expect(library.readState().files).toEqual([]);
      expect(trash.files).toMatchObject([
        {
          id: file.id,
          originalRelativePath: 'Disposable (2010)/Disposable (2010).mp4',
        },
      ]);

      const restored = await library.restoreFromTrash(file.id);
      expect(restored.relativePath).toBe(
        'Disposable (2010)/Disposable (2010).mp4',
      );
      expect(library.readTrash().files).toEqual([]);

      await library.moveToTrash(file.id);
      await library.permanentlyDelete(file.id);
      expect(library.readTrash().files).toEqual([]);
      expect(
        connection.sqlite
          .prepare('SELECT COUNT(*) AS count FROM media_files WHERE id = ?')
          .get(file.id),
      ).toEqual({
        count: 0,
      });
    } finally {
      await lifecycle.stop();
      connection.sqlite.close();
    }
  });
});
