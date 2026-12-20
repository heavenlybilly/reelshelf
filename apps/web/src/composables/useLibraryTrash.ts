import type { LibraryState, MediaFile, TrashState } from '@reelshelf/contracts';
import type { ComputedRef, Ref } from 'vue';
import { computed, ref } from 'vue';
import {
  moveMediaFileToTrash,
  permanentlyDeleteMediaFile,
  restoreMediaFile,
} from '../api/library';
import { readRequestError } from '../lib/requestError';

interface LibraryTrashDeps {
  library: Ref<LibraryState>;
  trash: Ref<TrashState>;
  error: Ref<string>;
  fileOperationRunning: Ref<boolean>;
  selectedFile: ComputedRef<MediaFile | null>;
  closeDetails: () => void;
  refreshLibrary: () => Promise<void>;
  refreshTrash: () => Promise<void>;
  selectedLibraryIds: Ref<Set<number>>;
  closeLibrarySelection: () => void;
}

/*
 * Корзина и перемещение файлов библиотеки в корзину. Одиночные и массовые
 * действия используют общий признак выполняющейся операции, а частичный сбой
 * оставляет неудавшиеся элементы выбранными для повтора.
 */
export function useLibraryTrash(deps: LibraryTrashDeps) {
  const trashOpen = ref(false);
  const selectedTrashIds = ref<Set<number>>(new Set());
  const selectedTrashCount = computed(() => selectedTrashIds.value.size);

  async function moveSelectedFileToTrash(): Promise<void> {
    const file = deps.selectedFile.value;

    if (!file) {
      return;
    }

    const confirmed = window.confirm(
      `Переместить «${file.displayName}» в корзину ReelShelf?`,
    );

    if (!confirmed) {
      return;
    }

    deps.fileOperationRunning.value = true;
    deps.error.value = '';

    try {
      deps.trash.value = await moveMediaFileToTrash(file.id);
      deps.library.value.files = deps.library.value.files.filter((item) => {
        return item.id !== file.id;
      });
      deps.closeDetails();
    } catch (requestError) {
      deps.error.value = readRequestError(
        requestError,
        'Не удалось переместить файл в корзину.',
      );
    } finally {
      deps.fileOperationRunning.value = false;
    }
  }

  async function moveSelectedFilesToTrash(): Promise<void> {
    const ids = [...deps.selectedLibraryIds.value];
    const total = ids.length;

    if (
      total === 0 ||
      !window.confirm(
        `Переместить выбранные фильмы в корзину (${total})? Файлы можно будет восстановить.`,
      )
    ) {
      return;
    }

    deps.fileOperationRunning.value = true;
    deps.error.value = '';
    const failed = new Set<number>();

    for (const id of ids) {
      try {
        deps.trash.value = await moveMediaFileToTrash(id);
        deps.library.value.files = deps.library.value.files.filter(
          (file) => file.id !== id,
        );
      } catch {
        failed.add(id);
      }
    }

    deps.selectedLibraryIds.value = failed;
    deps.fileOperationRunning.value = false;

    if (failed.size > 0) {
      deps.error.value = `Не удалось переместить в корзину ${failed.size} из ${total} файлов. Они остались выбранными.`;
    } else {
      deps.closeLibrarySelection();
    }
  }

  async function restoreTrashItem(fileId: number): Promise<void> {
    deps.fileOperationRunning.value = true;
    deps.error.value = '';

    try {
      await restoreMediaFile(fileId);
      await Promise.all([deps.refreshLibrary(), deps.refreshTrash()]);
    } catch (requestError) {
      deps.error.value = readRequestError(
        requestError,
        'Не удалось восстановить файл.',
      );
    } finally {
      deps.fileOperationRunning.value = false;
    }
  }

  async function deleteTrashItem(
    fileId: number,
    displayName: string,
  ): Promise<void> {
    const confirmed = window.confirm(
      `Окончательно удалить «${displayName}»? Это действие нельзя отменить.`,
    );

    if (!confirmed) {
      return;
    }

    deps.fileOperationRunning.value = true;
    deps.error.value = '';

    try {
      await permanentlyDeleteMediaFile(fileId);
      await deps.refreshTrash();
    } catch (requestError) {
      deps.error.value = readRequestError(
        requestError,
        'Не удалось окончательно удалить файл.',
      );
    } finally {
      deps.fileOperationRunning.value = false;
    }
  }

  function toggleTrashSelection(fileId: number): void {
    const selected = new Set(selectedTrashIds.value);

    if (selected.has(fileId)) {
      selected.delete(fileId);
    } else {
      selected.add(fileId);
    }
    selectedTrashIds.value = selected;
  }

  function toggleAllTrashItems(): void {
    selectedTrashIds.value =
      selectedTrashIds.value.size === deps.trash.value.files.length
        ? new Set()
        : new Set(deps.trash.value.files.map((file) => file.id));
  }

  async function deleteSelectedTrashItems(): Promise<void> {
    const ids = [...selectedTrashIds.value];
    const total = ids.length;

    if (
      total === 0 ||
      !window.confirm(
        `Окончательно удалить выбранные файлы (${total})? Это действие нельзя отменить.`,
      )
    ) {
      return;
    }

    deps.fileOperationRunning.value = true;
    deps.error.value = '';
    const failed = new Set<number>();

    for (const id of ids) {
      try {
        await permanentlyDeleteMediaFile(id);
      } catch {
        failed.add(id);
      }
    }

    await deps.refreshTrash();
    selectedTrashIds.value = failed;
    deps.fileOperationRunning.value = false;

    if (failed.size > 0) {
      deps.error.value = `Не удалось окончательно удалить ${failed.size} из ${total} файлов. Они остались выбранными.`;
    }
  }

  return {
    deleteSelectedTrashItems,
    deleteTrashItem,
    moveSelectedFileToTrash,
    moveSelectedFilesToTrash,
    restoreTrashItem,
    selectedTrashCount,
    selectedTrashIds,
    toggleAllTrashItems,
    toggleTrashSelection,
    trashOpen,
  };
}
