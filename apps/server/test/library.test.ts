import { mkdtemp, mkdir, rm, symlink, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, describe, expect, it } from 'vitest';
import { openDatabase } from '../src/db/index.js';
import { LibraryService } from '../src/library.js';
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
});
