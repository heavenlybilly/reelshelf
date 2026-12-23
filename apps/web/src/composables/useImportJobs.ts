import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import type { FileImportJob } from '@reelshelf/contracts';
import { loadImportJobs } from '@/api/fileImports';
import { isActiveImport } from '@/lib/fileImportFormatting';
import { usePolling } from './usePolling';

export function useImportJobs() {
  const jobs = ref<FileImportJob[]>([]);
  const error = ref('');
  let request: AbortController | null = null;
  let disposed = false;
  const activeBySource = computed(() => {
    const result = new Map<number, FileImportJob>();

    for (const job of jobs.value) {
      if (job.sourceId !== null && isActiveImport(job)) {
        result.set(job.sourceId, job);
      }
    }

    return result;
  });
  async function refresh(replace = false): Promise<void> {
    if (disposed || (request && !replace)) {
      return;
    }
    request?.abort();
    const current = new AbortController();
    request = current;

    try {
      const result = await loadImportJobs(current.signal);

      if (request === current && !disposed) {
        jobs.value = result.imports;
        error.value = '';
      }
    } catch (reason) {
      if (request === current && !disposed) {
        error.value =
          reason instanceof Error
            ? reason.message
            : 'Не удалось получить состояние импорта.';
      }
    } finally {
      if (request === current && !disposed) {
        request = null;
      }
    }
  }
  function update(job: FileImportJob): void {
    jobs.value = [job, ...jobs.value.filter((item) => item.id !== job.id)].sort(
      (a, b) => b.id - a.id,
    );
    void refresh(true);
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
    jobs,
    error,
    activeBySource,
    refresh,
    update,
  };
}
