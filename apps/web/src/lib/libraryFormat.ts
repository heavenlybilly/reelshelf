import type { MediaFile, MediaStructureStatus } from '@reelshelf/contracts';

export function formatSize(sizeBytes: number): string {
  const units = ['Б', 'КБ', 'МБ', 'ГБ', 'ТБ'];
  let value = sizeBytes;
  let unitIndex = 0;

  while (value >= 1024 && unitIndex < units.length - 1) {
    value /= 1024;
    unitIndex += 1;
  }

  const digits = unitIndex === 0 || value >= 10 ? 0 : 1;

  return `${value.toFixed(digits)} ${units[unitIndex]}`;
}

export function formatDate(value: string): string {
  return new Intl.DateTimeFormat('ru-RU', {
    dateStyle: 'medium',
    timeStyle: 'short',
  }).format(new Date(value));
}

export function formatRuntime(runtimeMinutes: number): string {
  const hours = Math.floor(runtimeMinutes / 60);
  const minutes = runtimeMinutes % 60;

  if (hours === 0) {
    return `${minutes} мин`;
  }

  return `${hours} ч ${minutes} мин`;
}

export function posterUrl(
  path: string,
  size: 'w342' | 'w500' = 'w500',
): string {
  return `https://image.tmdb.org/t/p/${size}${path}`;
}

export function structureLabel(status: MediaStructureStatus): string {
  if (status === 'valid') {
    return 'Структура корректна';
  }

  if (status === 'invalid') {
    return 'Нарушено имя файла';
  }

  return 'Требует организации';
}

export function metadataStatusLabel(movie: MediaFile['movie']): string {
  const status = movie?.metadataMatchStatus;

  if (status === 'matched') {
    return 'TMDB сопоставлен';
  }

  if (status === 'needs_review') {
    return 'Нужно выбрать совпадение';
  }

  if (status === 'not_found') {
    return 'Совпадений не найдено';
  }

  if (status === 'error') {
    return 'Ошибка поиска';
  }

  if (status === 'searching') {
    return 'Идёт поиск';
  }

  return 'Поиск ещё не выполнялся';
}
