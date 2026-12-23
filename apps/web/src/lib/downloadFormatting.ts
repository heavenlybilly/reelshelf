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

export function formatDate(value: string | null): string {
  if (!value) {
    return '—';
  }

  return new Intl.DateTimeFormat('ru-RU', {
    dateStyle: 'medium',
    timeStyle: 'short',
  }).format(new Date(value));
}
