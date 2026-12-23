import { onBeforeUnmount, onMounted, reactive, ref } from 'vue';
import type {
  DownloadedFileCompleteness,
  DownloadedFileType,
  DownloadedFilesSort,
  DownloadedFilesState,
  DownloadedFilesTrash,
} from '@reelshelf/contracts';
import {
  loadDownloadedFiles,
  loadDownloadedTrash,
  startDownloadedScan,
} from '@/api/downloadedFiles';
import { usePolling } from './usePolling';

const pageSize = 100;
export type DownloadedFilesTab = 'files' | 'trash';

export function useDownloadedFiles() {
  const tab = ref<DownloadedFilesTab>('files');
  const state = ref<DownloadedFilesState | null>(null);
  const trash = ref<DownloadedFilesTrash | null>(null);
  const filters = reactive({
    query: '',
    fileType: '' as DownloadedFileType | '',
    completeness: '' as DownloadedFileCompleteness | '',
    sort: 'name' as DownloadedFilesSort,
  });
  const appliedQuery = ref('');
  const loading = ref(true);
  const refreshing = ref(false);
  const scanStarting = ref(false);
  const error = ref('');
  const scanError = ref('');
  let request: AbortController | null = null;
  let disposed = false;

  async function refresh(
    replace = false,
    offset = state.value?.offset ?? 0,
    blocking = false,
  ): Promise<void> {
    if (disposed || (request && !replace)) {
      return;
    }
    request?.abort();
    const current = new AbortController();
    request = current;
    refreshing.value = true;

    if (blocking) {
      loading.value = true;
    }

    try {
      if (tab.value === 'trash') {
        const result = await loadDownloadedTrash(current.signal);

        if (request === current && !disposed) {
          trash.value = result;
        }
      } else {
        const query = {
          query: appliedQuery.value,
          fileType: filters.fileType || undefined,
          completeness: filters.completeness || undefined,
          sort: filters.sort,
          limit: pageSize,
          offset,
        };
        let result = await loadDownloadedFiles(query, current.signal);

        if (request !== current || disposed) {
          return;
        }

        if (offset > 0 && result.files.length === 0) {
          // A mutation or scan may remove the final item on the current page.
          const lastOffset = Math.max(
            0,
            Math.floor((result.total - 1) / pageSize) * pageSize,
          );

          if (lastOffset !== offset) {
            result = await loadDownloadedFiles(
              {
                ...query,
                offset: lastOffset,
              },
              current.signal,
            );
          }
        }

        if (request === current && !disposed) {
          state.value = result;
        }
      }

      if (request === current && !disposed) {
        error.value = '';
      }
    } catch (reason) {
      if (request === current && !disposed) {
        error.value =
          reason instanceof Error
            ? reason.message
            : 'Не удалось получить файлы.';
      }
    } finally {
      if (request === current && !disposed) {
        request = null;
        loading.value = false;
        refreshing.value = false;
      }
    }
  }

  function applyFilters(): void {
    appliedQuery.value = filters.query.trim();
    void refresh(true, 0, true);
  }
  function selectTab(value: DownloadedFilesTab): void {
    if (tab.value === value) {
      return;
    }
    tab.value = value;
    error.value = '';
    void refresh(true, 0, true);
  }
  function changePage(direction: -1 | 1): void {
    void refresh(
      true,
      Math.max(0, (state.value?.offset ?? 0) + direction * pageSize),
      true,
    );
  }
  async function scan(): Promise<void> {
    if (scanStarting.value || state.value?.scan?.status === 'running') {
      return;
    }
    scanStarting.value = true;
    scanError.value = '';

    try {
      await startDownloadedScan();

      if (!disposed) {
        await refresh(true);
      }
    } catch (reason) {
      if (!disposed) {
        scanError.value =
          reason instanceof Error
            ? reason.message
            : 'Не удалось начать сканирование.';
      }
    } finally {
      scanStarting.value = false;
    }
  }
  const polling = usePolling(refresh, 5000);
  onMounted(() => {
    void refresh();
    polling.start();
  });
  onBeforeUnmount(() => {
    disposed = true;
    request?.abort();
  });

  return {
    tab,
    state,
    trash,
    filters,
    appliedQuery,
    loading,
    refreshing,
    scanStarting,
    error,
    scanError,
    refresh,
    applyFilters,
    selectTab,
    changePage,
    scan,
  };
}
