import { onBeforeUnmount, onMounted, ref } from 'vue';
import type { TorrentTask } from '@reelshelf/contracts';
import { loadTorrentTasks } from '../api/torrents';
import { usePolling } from './usePolling';

export function useTorrentTasks() {
  const tasks = ref<TorrentTask[]>([]);
  const configured = ref<boolean | null>(null);
  const refreshing = ref(false);
  const loading = ref(true);
  const error = ref('');
  let request: AbortController | null = null;
  let disposed = false;

  async function refresh(replace = false): Promise<void> {
    if (disposed || (request && !replace)) {
      return;
    }
    request?.abort();
    const current = new AbortController();
    request = current;
    refreshing.value = true;

    try {
      const state = await loadTorrentTasks(current.signal);

      if (request !== current || disposed) {
        return;
      }
      tasks.value = state.tasks;
      configured.value = state.configured;
      error.value = '';
    } catch (reason) {
      if (request !== current || disposed) {
        return;
      }
      error.value =
        reason instanceof Error
          ? reason.message
          : 'Не удалось обновить загрузки.';
    } finally {
      if (request === current && !disposed) {
        loading.value = false;
        refreshing.value = false;
        request = null;
      }
    }
  }

  const polling = usePolling(refresh, 3000);
  onMounted(() => {
    void refresh();
    polling.start();
  });
  onBeforeUnmount(() => {
    disposed = true;
    request?.abort();
  });

  return {
    tasks,
    configured,
    refreshing,
    loading,
    error,
    refresh,
  };
}
