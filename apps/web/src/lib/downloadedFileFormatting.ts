import type {
  DownloadedFile,
  DownloadedFileAvailability,
  DownloadedFileUsage,
} from '@reelshelf/contracts';

export const usageLabels: Record<DownloadedFileUsage, string> = {
  free: 'Свободен',
  torrent_linked: 'Связан с загрузкой',
  unknown: 'Требуется проверка',
  operation_in_progress: 'В работе',
  recovery_required: 'Требуется восстановление',
};
export const availabilityLabels: Record<DownloadedFileAvailability, string> = {
  present: '',
  missing: 'Файл отсутствует',
  storage_unavailable: 'Хранилище недоступно',
  trashed: 'В корзине',
};
const reasons: Record<string, string> = {
  file_incomplete: 'Файл скачан не полностью.',
  file_missing: 'Файл отсутствует на диске.',
  file_unavailable: 'Не удалось получить доступ к файлу.',
  file_not_regular: 'Объект не является обычным файлом.',
  file_identity_mismatch: 'Файл изменился после сканирования.',
  file_identity_unavailable: 'Не удалось подтвердить идентичность файла.',
  storage_unavailable: 'Хранилище недоступно.',
  transmission_not_configured: 'Transmission не настроен.',
  transmission_snapshot_unavailable:
    'Не удалось проверить актуальные торрент-задачи.',
  transmission_incomplete_dir_unknown:
    'Не удалось проверить каталог незавершённых загрузок.',
  transmission_incomplete_dir_invalid:
    'Каталог незавершённых загрузок недоступен.',
  availability_missing: 'Файл отсутствует.',
  operations_unavailable: 'Изменение файла пока недоступно.',
};
export function blockingReason(code: string): string {
  if (reasons[code]) {
    return reasons[code];
  }
  const prefix = code.split(':')[0];
  switch (prefix) {
    case 'torrent':
    case 'torrent_task':
    case 'torrent_link':
    case 'torrent_file':
    case 'owner_marker':
    case 'torrent_incomplete_dir':
      return 'Файл защищён активной торрент-задачей.';
    case 'legacy_job':
      return 'Файл связан с прежней загрузкой. Проверьте историю операций.';
    case 'ambiguous_link':
    case 'owner_marker_unconfirmed':
    case 'torrent_download_dir_unknown':
    case 'torrent_files_unknown':
    case 'torrent_file_path_invalid':
      return 'Связь с торрент-задачей требует сверки.';
    case 'hardlink_staging':
      return 'Обнаружена служебная жёсткая ссылка.';
    case 'file_imports':
    case 'operation_history':
    case 'library_scans':
    case 'download_scans':
      return 'Файл зарезервирован другой операцией.';
    default:
      return 'Использование файла требует дополнительной проверки.';
  }
}
export function canRenameDownloaded(file: DownloadedFile): boolean {
  return (
    file.fileType !== 'directory' &&
    file.availability === 'present' &&
    file.usage === 'free' &&
    file.operationsAvailable &&
    file.completeness !== 'known_partial'
  );
}
export function canTrashDownloaded(file: DownloadedFile): boolean {
  if (
    file.fileType === 'directory' ||
    file.availability !== 'present' ||
    file.usage !== 'free'
  ) {
    return false;
  }

  return (
    file.operationsAvailable ||
    (file.completeness === 'known_partial' &&
      file.blockingReasons.every((reason) => reason === 'file_incomplete'))
  );
}

export function canImportDownloaded(file: DownloadedFile): boolean {
  return (
    file.fileType === 'video' && file.sizeBytes > 0 && canRenameDownloaded(file)
  );
}
