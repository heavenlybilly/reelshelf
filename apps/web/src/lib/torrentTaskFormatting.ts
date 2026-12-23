import type { TorrentTask, TorrentTaskFile } from '@reelshelf/contracts';

const technicalLabels: Record<TorrentTask['technicalState'], string> = {
  downloading: 'Скачивается',
  queued: 'В очереди',
  verifying: 'Проверяется',
  seeding: 'Раздаётся',
  stopped: 'Остановлена',
  error: 'Ошибка',
  unknown: 'Состояние неизвестно',
};
const operationLabels: Record<TorrentTask['operationState'], string> = {
  active: '',
  pending_add: 'Добавление не завершено',
  removal_pending: 'Удаление выполняется',
  removed: 'Удалена',
  reconcile_required: 'Требуется сверка',
};
export const completenessLabels: Record<
  TorrentTaskFile['completeness'],
  string
> = {
  confirmed_complete: 'Скачан полностью',
  known_partial: 'Неполный',
  unverified: 'Не подтверждён',
};

export function taskStatus(task: TorrentTask): string {
  return (
    operationLabels[task.operationState] || technicalLabels[task.technicalState]
  );
}

export function taskProgress(downloaded: number, total: number): number {
  return total > 0 ? Math.min(1, Math.max(0, downloaded / total)) : 0;
}
