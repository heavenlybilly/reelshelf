import type {
  DownloadedFile,
  DownloadedFileTrashEntry,
  FileImportJob,
} from '@reelshelf/contracts';
import {
  canImportDownloaded,
  canTrashDownloaded,
} from './downloadedFileFormatting';

export const batchLimit = 20;
export type BatchFile = DownloadedFile | DownloadedFileTrashEntry;
export type BatchAction = 'import' | 'trash' | 'delete';

export function batchSourcePath(file: BatchFile): string {
  return 'trashRelativePath' in file
    ? file.trashRelativePath
    : file.relativePath;
}

export function batchEligible(
  file: BatchFile,
  action: BatchAction,
  imports: Map<number, FileImportJob>,
): boolean {
  if (imports.has(file.id)) {
    return false;
  }

  if ('trashRelativePath' in file) {
    return action === 'delete' && file.availability === 'trashed';
  }

  return action === 'import'
    ? canImportDownloaded(file)
    : action === 'trash' && canTrashDownloaded(file);
}

export function sameBatchFile(before: BatchFile, after: BatchFile): boolean {
  return (
    before.id === after.id &&
    before.version === after.version &&
    batchSourcePath(before) === batchSourcePath(after) &&
    before.sizeBytes === after.sizeBytes &&
    before.completeness === after.completeness
  );
}
