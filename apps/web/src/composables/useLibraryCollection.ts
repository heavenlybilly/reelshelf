import type { LibraryState, MediaFile } from '@reelshelf/contracts';
import type { Ref } from 'vue';
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';

const CARD_BATCH_SIZE = 18;
const TABLE_BATCH_SIZE = 24;

export type LibraryFilter =
  'all' | 'valid' | 'needs_organization' | 'matched' | 'unmatched';
export type LibrarySort = 'title' | 'size' | 'modified';
export type LibraryViewMode = 'cards' | 'table';

function fileMatchesFilter(file: MediaFile, filter: LibraryFilter): boolean {
  if (filter === 'valid') {
    return file.structureStatus === 'valid';
  }

  if (filter === 'needs_organization') {
    return file.structureStatus !== 'valid';
  }

  if (filter === 'matched') {
    return file.movie !== null;
  }

  if (filter === 'unmatched') {
    return file.movie === null;
  }

  return true;
}

function readInitialViewMode(): LibraryViewMode {
  return window.localStorage.getItem('library-view-mode') === 'table'
    ? 'table'
    : 'cards';
}

/*
 * Состояние списка: поиск, фильтр, сортировка, режим карточек/таблицы,
 * порционная подгрузка и выбор файлов. Композабл не обращается к API и
 * работает только с переданным реактивным состоянием библиотеки.
 */
export function useLibraryCollection(library: Ref<LibraryState>) {
  const query = ref('');
  const sort = ref<LibrarySort>('title');
  const statusFilter = ref<LibraryFilter>('all');
  const viewMode = ref<LibraryViewMode>(readInitialViewMode());
  const visibleCount = ref(CARD_BATCH_SIZE);
  const loadMoreSentinel = ref<HTMLElement | null>(null);
  const librarySelectionMode = ref(false);
  const selectedLibraryIds = ref<Set<number>>(new Set());
  let loadMoreObserver: IntersectionObserver | undefined;

  const selectedLibraryCount = computed(() => selectedLibraryIds.value.size);
  const filteredFiles = computed(() => {
    const normalizedQuery = query.value.trim().toLocaleLowerCase('ru-RU');
    const matches = library.value.files.filter((file) => {
      const matchesQuery =
        normalizedQuery.length === 0 ||
        file.displayName.toLocaleLowerCase('ru-RU').includes(normalizedQuery) ||
        file.originalFileName
          .toLocaleLowerCase('ru-RU')
          .includes(normalizedQuery) ||
        file.relativePath.toLocaleLowerCase('ru-RU').includes(normalizedQuery);
      const matchesFilter = fileMatchesFilter(file, statusFilter.value);

      return matchesQuery && matchesFilter;
    });

    return [...matches].sort((left, right) => {
      if (sort.value === 'size') {
        return right.sizeBytes - left.sizeBytes;
      }

      if (sort.value === 'modified') {
        return (
          new Date(right.modifiedAt).getTime() -
          new Date(left.modifiedAt).getTime()
        );
      }

      return left.displayName.localeCompare(right.displayName, 'ru');
    });
  });
  const batchSize = computed(() => {
    return viewMode.value === 'cards' ? CARD_BATCH_SIZE : TABLE_BATCH_SIZE;
  });
  const visibleFiles = computed(() => {
    return filteredFiles.value.slice(0, visibleCount.value);
  });
  const hasMoreFiles = computed(
    () => visibleFiles.value.length < filteredFiles.value.length,
  );

  function setViewMode(mode: LibraryViewMode): void {
    viewMode.value = mode;
    window.localStorage.setItem('library-view-mode', mode);
  }

  function resetVisibleFiles(): void {
    visibleCount.value = batchSize.value;
  }

  function loadMoreFiles(): void {
    if (!hasMoreFiles.value) {
      return;
    }

    visibleCount.value = Math.min(
      filteredFiles.value.length,
      visibleCount.value + batchSize.value,
    );
  }

  function toggleLibrarySelection(fileId: number): void {
    const selected = new Set(selectedLibraryIds.value);

    if (selected.has(fileId)) {
      selected.delete(fileId);
    } else {
      selected.add(fileId);
    }
    selectedLibraryIds.value = selected;
  }

  function toggleAllFilteredFiles(): void {
    const ids = filteredFiles.value.map((file) => file.id);
    const allSelected = ids.every((id) => selectedLibraryIds.value.has(id));
    const selected = new Set(selectedLibraryIds.value);

    for (const id of ids) {
      if (allSelected) {
        selected.delete(id);
      } else {
        selected.add(id);
      }
    }

    selectedLibraryIds.value = selected;
  }

  function closeLibrarySelection(): void {
    librarySelectionMode.value = false;
    selectedLibraryIds.value = new Set();
  }

  watch([query, sort, statusFilter, viewMode], resetVisibleFiles);

  watch(loadMoreSentinel, (element, previousElement) => {
    if (previousElement) {
      loadMoreObserver?.unobserve(previousElement);
    }

    if (element) {
      loadMoreObserver?.observe(element);
    }
  });

  onMounted(() => {
    if (typeof IntersectionObserver !== 'undefined') {
      loadMoreObserver = new IntersectionObserver(
        (entries) => {
          if (entries.some((entry) => entry.isIntersecting)) {
            loadMoreFiles();
          }
        },
        {
          rootMargin: '320px 0px',
        },
      );

      if (loadMoreSentinel.value) {
        loadMoreObserver.observe(loadMoreSentinel.value);
      }
    }
  });

  onBeforeUnmount(() => {
    loadMoreObserver?.disconnect();
  });

  return {
    closeLibrarySelection,
    filteredFiles,
    hasMoreFiles,
    librarySelectionMode,
    loadMoreFiles,
    loadMoreSentinel,
    query,
    selectedLibraryCount,
    selectedLibraryIds,
    setViewMode,
    sort,
    statusFilter,
    toggleAllFilteredFiles,
    toggleLibrarySelection,
    viewMode,
    visibleCount,
    visibleFiles,
  };
}
