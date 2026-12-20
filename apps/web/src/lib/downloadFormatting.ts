import type { TorrentDownload } from '@reelshelf/contracts';

const INFINITE_ETA_SECONDS = 8_640_000;

export function formatBytes(bytes: number): string {
  if (bytes <= 0) {
    return '0 Б';
  }

  const units = ['Б', 'КБ', 'МБ', 'ГБ', 'ТБ'];
  const unitIndex = Math.min(
    Math.floor(Math.log(bytes) / Math.log(1024)),
    units.length - 1,
  );
  const value = bytes / 1024 ** unitIndex;

  return `${value.toLocaleString('ru-RU', {
    maximumFractionDigits: unitIndex === 0 ? 0 : 1,
  })} ${units[unitIndex]}`;
}

export function formatSpeed(bytes: number): string {
  return `${formatBytes(bytes)}/с`;
}

export function formatEta(seconds: number): string {
  if (seconds <= 0 || seconds >= INFINITE_ETA_SECONDS) {
    return '—';
  }

  const hours = Math.floor(seconds / 3600);
  const minutes = Math.ceil((seconds % 3600) / 60);

  if (hours > 0) {
    return `${hours} ч ${minutes} мин`;
  }

  return `${Math.max(1, minutes)} мин`;
}

export function formatProgress(progress: number): string {
  if (progress >= 1) {
    return '100%';
  }

  const percent = progress * 100;
  const digits = percent >= 99 && percent < 100 ? 3 : 1;

  return `${percent.toLocaleString('ru-RU', {
    maximumFractionDigits: digits,
    minimumFractionDigits: digits,
  })}%`;
}

export function progressWidth(progress: number): string {
  return `${Math.min(1, Math.max(0, progress)) * 100}%`;
}

export function formatDate(value: string | null): string {
  if (!value) {
    return '—';
  }

  return new Intl.DateTimeFormat('ru-RU', {
    dateStyle: 'medium',
    timeStyle: 'short',
  }).format(new Date(value));
}

export function formatRetry(at: string): string {
  return new Intl.DateTimeFormat('ru-RU', {
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  }).format(new Date(at));
}

export function isStopped(torrent: TorrentDownload): boolean {
  return torrent.state.toLowerCase().includes('stopped');
}

export function stateLabel(torrent: TorrentDownload): string {
  if (torrent.importStatus === 'completed') {
    return 'В библиотеке';
  }

  if (torrent.importStatus === 'importing') {
    return 'Добавляется в библиотеку';
  }

  if (torrent.importStatus === 'ready') {
    return 'Готов к переносу';
  }

  if (torrent.importStatus === 'seeding') {
    return 'Оставлен на раздаче';
  }

  if (torrent.importStatus === 'seeding_library') {
    return 'В медиатеке · раздаётся';
  }

  if (torrent.importStatus === 'orphaned') {
    return 'Осиротевшая задача';
  }

  if (torrent.importStatus === 'error') {
    return 'Ошибка импорта';
  }

  if (torrent.transmissionError) {
    return 'Ошибка Transmission';
  }

  const state = torrent.state.toLowerCase();

  if (state.includes('error') || state.includes('missing')) {
    return 'Ошибка';
  }

  if (state.includes('stopped')) {
    return 'Остановлено';
  }

  if (torrent.isStalled && torrent.peersSendingToUs === 0) {
    return torrent.peersConnected === 0 ? 'Нет источников' : 'Нет передачи';
  }

  if (state.includes('upload')) {
    return 'Раздаётся';
  }

  if (state.includes('download')) {
    return 'Загружается';
  }

  if (state.includes('checking')) {
    return 'Проверяется';
  }

  if (torrent.progress >= 1) {
    return 'Завершено';
  }

  return 'В очереди';
}
