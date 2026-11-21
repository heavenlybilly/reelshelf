import { AppError } from './errors.js';

/**
 * Общий владелец фоновых операций: при остановке запрещает новые задачи,
 * передаёт сигнал отмены и ждёт освобождения ресурсов перед закрытием БД.
 * Будущие сканеры обязаны проверять signal между порциями работы.
 * Неотменяемую задачу нельзя безопасно прервать в JavaScript: при истечении
 * общего тайм-аута точка входа завершит процесс с ненулевым кодом.
 */
export class Lifecycle {
  private readonly controller = new AbortController();
  private readonly pending = new Set<Promise<unknown>>();
  private stopPromise?: Promise<void>;
  stopping = false;

  run<T>(operation: (signal: AbortSignal) => Promise<T>): Promise<T> {
    if (this.stopping) {
      return Promise.reject(
        new AppError('SERVER_STOPPING', 'Сервер завершает работу.', 503),
      );
    }

    const task = Promise.resolve().then(() => {
      if (this.controller.signal.aborted) {
        throw new AppError('SERVER_STOPPING', 'Сервер завершает работу.', 503);
      }

      return operation(this.controller.signal);
    });
    this.pending.add(task);

    /* Обработчики обеих ветвей очищают реестр, не создавая rejected finally. */
    void task.then(
      () => {
        this.pending.delete(task);
      },
      () => {
        this.pending.delete(task);
      },
    );

    return task;
  }

  stop(): Promise<void> {
    if (this.stopPromise) {
      return this.stopPromise;
    }

    this.stopping = true;
    this.controller.abort();
    this.stopPromise = this.drain();

    return this.stopPromise;
  }

  private async drain(): Promise<void> {
    await Promise.allSettled([...this.pending]);
  }
}
