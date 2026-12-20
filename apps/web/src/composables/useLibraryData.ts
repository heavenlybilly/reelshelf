import type { LibraryState, MediaFile, TrashState } from '@reelshelf/contracts';
import { computed, onBeforeUnmount, ref } from 'vue';
import { loadLibrary, loadTrash, startLibraryScan } from '../api/library';
import { readRequestError } from '../lib/requestError';

/*
 * Состояние данных библиотеки и корзины, ручное сканирование и управляемый
 * опрос во время выполняющегося сканирования. Таймер очищается при
 * размонтировании страницы и перед постановкой нового, а признак disposed
 * запрещает поздний запуск после завершения отложенного запроса, поэтому
 * опрос не продолжается после ухода со страницы и не дублируется.
 */
export function useLibraryData() {
  const library = ref<LibraryState>({
    files: [],
    mediaConfigured: false,
    scan: null,
    tmdbConfigured: false,
  });
  const trash = ref<TrashState>({
    files: [],
  });
  const error = ref('');
  const loading = ref(true);
  const startingScan = ref(false);
  let pollTimer: number | undefined;
  let disposed = false;

  const scanRunning = computed(() => library.value.scan?.status === 'running');
  const statusText = computed(() => {
    const scan = library.value.scan;

    if (!scan) {
      return 'Ещё не сканировалась';
    }

    if (scan.status === 'running') {
      return 'Идёт сканирование';
    }

    if (scan.status === 'failed') {
      return 'Сканирование не выполнено';
    }

    if (scan.status === 'completed_with_errors') {
      return `Найдено файлов: ${library.value.files.length}, есть ошибки`;
    }

    return `Найдено файлов: ${library.value.files.length}`;
  });

  function stopPolling(): void {
    if (pollTimer !== undefined) {
      window.clearTimeout(pollTimer);
      pollTimer = undefined;
    }
  }

  function schedulePoll(): void {
    stopPolling();

    if (disposed || !scanRunning.value) {
      return;
    }

    pollTimer = window.setTimeout(() => {
      pollTimer = undefined;
      void refreshLibrary();
    }, 800);
  }

  async function refreshLibrary(): Promise<void> {
    try {
      library.value = await loadLibrary();
      error.value = '';
    } catch (requestError) {
      error.value = readRequestError(
        requestError,
        'Не удалось обновить библиотеку.',
      );
    } finally {
      loading.value = false;
    }

    schedulePoll();
  }

  async function refreshTrash(): Promise<void> {
    try {
      trash.value = await loadTrash();
    } catch (requestError) {
      error.value = readRequestError(
        requestError,
        'Не удалось загрузить корзину.',
      );
    }
  }

  async function scanLibrary(): Promise<void> {
    startingScan.value = true;
    error.value = '';

    try {
      await startLibraryScan();
      await refreshLibrary();
    } catch (requestError) {
      error.value = readRequestError(
        requestError,
        'Не удалось запустить сканирование.',
      );
    } finally {
      startingScan.value = false;
    }
  }

  function replaceFile(saved: MediaFile): void {
    const index = library.value.files.findIndex((item) => item.id === saved.id);

    if (index !== -1) {
      library.value.files[index] = saved;
    }
  }

  function replaceMovie(movie: NonNullable<MediaFile['movie']>): void {
    library.value.files = library.value.files.map((file) => {
      if (file.movie?.id !== movie.id) {
        return file;
      }

      return {
        ...file,
        displayName: movie.originalTitle,
        movie,
      };
    });
  }

  onBeforeUnmount(() => {
    disposed = true;
    stopPolling();
  });

  return {
    error,
    library,
    loading,
    replaceFile,
    replaceMovie,
    refreshLibrary,
    refreshTrash,
    scanLibrary,
    scanRunning,
    startingScan,
    statusText,
    trash,
  };
}
