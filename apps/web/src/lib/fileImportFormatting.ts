import type { FileImportJob, FileImportAttempts } from '@reelshelf/contracts';

export const importStateLabels: Record<FileImportJob['state'], string> = {
  queued: 'В очереди',
  running: 'Выполняется',
  completed: 'Завершён',
  error: 'Ошибка',
  partial: 'Частично выполнен',
  recovery_required: 'Требуется восстановление',
  cancelled: 'Отменён',
};
const phases: Record<string, string> = {
  prepared: 'Подготовка',
  copying: 'Копирование',
  publishing: 'Публикация файла',
  published: 'Согласование медиатеки',
  db_applied: 'Данные согласованы',
};
export const attemptStateLabels: Record<
  FileImportAttempts['attempts'][number]['state'],
  string
> = {
  running: 'Выполняется',
  completed: 'Завершена',
  error: 'Ошибка',
  interrupted: 'Прервана',
};
export function importPhase(phase: string): string {
  return phases[phase] ?? phase;
}
export function isActiveImport(job: FileImportJob): boolean {
  return ['queued', 'running', 'partial', 'recovery_required'].includes(
    job.state,
  );
}
export function canRetryImport(job: FileImportJob): boolean {
  return job.state === 'partial' || job.state === 'recovery_required';
}
