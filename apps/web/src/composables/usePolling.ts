import { onBeforeUnmount } from 'vue';

/*
 * Единый управляемый интервал для фонового опроса. Повторный start сначала
 * останавливает предыдущий таймер, а размонтирование компонента освобождает
 * интервал и запрещает поздний запуск после завершения асинхронной загрузки.
 */
export function usePolling(
  task: () => void | Promise<void>,
  intervalMs: number,
) {
  let timer: ReturnType<typeof setInterval> | undefined;
  let disposed = false;

  function stop(): void {
    if (timer !== undefined) {
      clearInterval(timer);
      timer = undefined;
    }
  }

  function start(): void {
    stop();

    if (disposed) {
      return;
    }

    timer = setInterval(() => {
      void task();
    }, intervalMs);
  }

  onBeforeUnmount(() => {
    disposed = true;
    stop();
  });

  return {
    start,
    stop,
  };
}
