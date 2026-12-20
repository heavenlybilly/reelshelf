import type { DownloadConnectionStatus } from '@reelshelf/contracts';

export interface DownloadsConnection {
  freeSpaceBytes: number | null;
  message: string;
  staleSince: string | null;
  status: DownloadConnectionStatus | null;
  version: string | null;
}

export type TorrentAction =
  | 'finish'
  | 'keep-seeding'
  | 'move-and-seed'
  | 'delete-download'
  | 'recover-orphan'
  | 'delete-orphan'
  | 'dismiss-missing'
  | 'reannounce'
  | 'remove'
  | 'retry-import'
  | 'start'
  | 'stop'
  | 'verify';
