<script lang="ts" setup>
import {
  computed,
  onBeforeUnmount,
  onMounted,
  reactive,
  ref,
  watch,
} from 'vue';
import {
  AlertTriangle,
  CheckCircle2,
  FileQuestion,
  FileVideo2,
  FolderPen,
  FolderOpen,
  Grid2X2,
  ImageOff,
  Languages,
  List,
  LoaderCircle,
  Pencil,
  RefreshCw,
  RotateCcw,
  Save,
  Search,
  Star,
  Timer,
  Trash2,
  X,
} from 'lucide-vue-next';
import type {
  FileRenamePreview,
  LibraryState,
  MediaFile,
  MediaStructureStatus,
  MovieInput,
  TmdbCandidate,
  TrashState,
} from '@reelshelf/contracts';
import { RouterLink } from 'vue-router';
import {
  loadTrash,
  loadLibrary,
  moveMediaFileToTrash,
  permanentlyDeleteMediaFile,
  previewFileRename,
  renameMediaFile,
  restoreMediaFile,
  saveFileMovie,
  searchMovieOnTmdb,
  selectTmdbCandidate,
  startLibraryScan,
} from '../api/library';

const CARD_BATCH_SIZE = 18;
const TABLE_BATCH_SIZE = 24;
const maximumReleaseYear = new Date().getUTCFullYear() + 1;

type LibraryFilter =
  'all' | 'valid' | 'needs_organization' | 'matched' | 'unmatched';
type LibrarySort = 'title' | 'size' | 'modified';
type LibraryViewMode = 'cards' | 'table';

const library = ref<LibraryState>({
  files: [],
  mediaConfigured: false,
  scan: null,
  tmdbConfigured: false,
});
const error = ref('');
const fileOperationRunning = ref(false);
const librarySelectionMode = ref(false);
const selectedLibraryIds = ref<Set<number>>(new Set());
const loading = ref(true);
const visibleCount = ref(CARD_BATCH_SIZE);
const loadMoreSentinel = ref<HTMLElement | null>(null);
const query = ref('');
const savingMovie = ref(false);
const selectedFileId = ref<number | null>(null);
const sort = ref<LibrarySort>('title');
const startingScan = ref(false);
const statusFilter = ref<LibraryFilter>('all');
const tmdbCandidates = ref<TmdbCandidate[]>([]);
const tmdbSearching = ref(false);
const trash = ref<TrashState>({
  files: [],
});
const trashOpen = ref(false);
const selectedTrashIds = ref<Set<number>>(new Set());
const viewMode = ref<LibraryViewMode>(readInitialViewMode());
const renamePreview = ref<FileRenamePreview | null>(null);
const movieForm = reactive({
  imdbId: '',
  originalTitle: '',
  releaseYear: new Date().getUTCFullYear(),
  tmdbId: '',
});
let pollTimer: number | undefined;
let loadMoreObserver: IntersectionObserver | undefined;

const scanRunning = computed(() => library.value.scan?.status === 'running');
const selectedFile = computed(() => {
  return (
    library.value.files.find((file) => file.id === selectedFileId.value) ?? null
  );
});
const selectedLibraryCount = computed(() => selectedLibraryIds.value.size);
const selectedTrashCount = computed(() => selectedTrashIds.value.size);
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

function formatSize(sizeBytes: number): string {
  const units = ['Б', 'КБ', 'МБ', 'ГБ', 'ТБ'];
  let value = sizeBytes;
  let unitIndex = 0;

  while (value >= 1024 && unitIndex < units.length - 1) {
    value /= 1024;
    unitIndex += 1;
  }

  const digits = unitIndex === 0 || value >= 10 ? 0 : 1;

  return `${value.toFixed(digits)} ${units[unitIndex]}`;
}

function formatDate(value: string): string {
  return new Intl.DateTimeFormat('ru-RU', {
    dateStyle: 'medium',
    timeStyle: 'short',
  }).format(new Date(value));
}

function formatRuntime(runtimeMinutes: number): string {
  const hours = Math.floor(runtimeMinutes / 60);
  const minutes = runtimeMinutes % 60;

  if (hours === 0) {
    return `${minutes} мин`;
  }

  return `${hours} ч ${minutes} мин`;
}

function posterUrl(path: string, size: 'w342' | 'w500' = 'w500'): string {
  return `https://image.tmdb.org/t/p/${size}${path}`;
}

function readInitialViewMode(): LibraryViewMode {
  return window.localStorage.getItem('library-view-mode') === 'table'
    ? 'table'
    : 'cards';
}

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

function structureLabel(status: MediaStructureStatus): string {
  if (status === 'valid') {
    return 'Структура корректна';
  }

  if (status === 'invalid') {
    return 'Нарушено имя файла';
  }

  return 'Требует организации';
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

function schedulePoll(): void {
  if (pollTimer !== undefined) {
    window.clearTimeout(pollTimer);
  }

  if (scanRunning.value) {
    pollTimer = window.setTimeout(() => {
      void refreshLibrary();
    }, 800);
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

function selectFile(file: MediaFile): void {
  selectedFileId.value = file.id;
  movieForm.originalTitle = file.movie?.originalTitle ?? '';
  movieForm.releaseYear =
    file.movie?.releaseYear ?? new Date().getUTCFullYear();
  movieForm.tmdbId = file.movie?.tmdbId?.toString() ?? '';
  movieForm.imdbId = file.movie?.imdbId ?? '';
  tmdbCandidates.value = [];
  renamePreview.value = null;
}

async function previewRename(): Promise<void> {
  const file = selectedFile.value;

  if (!file?.movie) {
    return;
  }

  fileOperationRunning.value = true;
  error.value = '';

  try {
    renamePreview.value = await previewFileRename(file.id, {
      originalTitle: movieForm.originalTitle.trim(),
      releaseYear: Number(movieForm.releaseYear),
    });
  } catch (requestError) {
    error.value = readRequestError(
      requestError,
      'Не удалось подготовить новое имя.',
    );
  } finally {
    fileOperationRunning.value = false;
  }
}

async function applyRename(): Promise<void> {
  const file = selectedFile.value;

  if (!file?.movie || !renamePreview.value || renamePreview.value.conflict) {
    return;
  }

  fileOperationRunning.value = true;
  error.value = '';

  try {
    const renamed = await renameMediaFile(file.id, {
      originalTitle: movieForm.originalTitle.trim(),
      releaseYear: Number(movieForm.releaseYear),
    });
    replaceFile(renamed);
    selectFile(renamed);
  } catch (requestError) {
    error.value = readRequestError(
      requestError,
      'Не удалось переименовать файл.',
    );
  } finally {
    fileOperationRunning.value = false;
  }
}

async function moveSelectedFileToTrash(): Promise<void> {
  const file = selectedFile.value;

  if (!file) {
    return;
  }

  const confirmed = window.confirm(
    `Переместить «${file.displayName}» в корзину ReelShelf?`,
  );

  if (!confirmed) {
    return;
  }

  fileOperationRunning.value = true;
  error.value = '';

  try {
    trash.value = await moveMediaFileToTrash(file.id);
    library.value.files = library.value.files.filter((item) => {
      return item.id !== file.id;
    });
    closeDetails();
  } catch (requestError) {
    error.value = readRequestError(
      requestError,
      'Не удалось переместить файл в корзину.',
    );
  } finally {
    fileOperationRunning.value = false;
  }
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

async function moveSelectedFilesToTrash(): Promise<void> {
  const ids = [...selectedLibraryIds.value];

  if (
    ids.length === 0 ||
    !window.confirm(
      `Переместить выбранные фильмы в корзину (${ids.length})? Файлы можно будет восстановить.`,
    )
  ) {
    return;
  }

  fileOperationRunning.value = true;
  error.value = '';
  const failed = new Set<number>();

  for (const id of ids) {
    try {
      trash.value = await moveMediaFileToTrash(id);
      library.value.files = library.value.files.filter(
        (file) => file.id !== id,
      );
    } catch {
      failed.add(id);
    }
  }

  selectedLibraryIds.value = failed;
  fileOperationRunning.value = false;

  if (failed.size > 0) {
    error.value = `Не удалось переместить в корзину ${failed.size} из ${ids.length} файлов. Они остались выбранными.`;
  } else {
    closeLibrarySelection();
  }
}

async function restoreTrashItem(fileId: number): Promise<void> {
  fileOperationRunning.value = true;
  error.value = '';

  try {
    await restoreMediaFile(fileId);
    await Promise.all([refreshLibrary(), refreshTrash()]);
  } catch (requestError) {
    error.value = readRequestError(
      requestError,
      'Не удалось восстановить файл.',
    );
  } finally {
    fileOperationRunning.value = false;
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

  fileOperationRunning.value = true;
  error.value = '';

  try {
    await permanentlyDeleteMediaFile(fileId);
    await refreshTrash();
  } catch (requestError) {
    error.value = readRequestError(
      requestError,
      'Не удалось окончательно удалить файл.',
    );
  } finally {
    fileOperationRunning.value = false;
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
    selectedTrashIds.value.size === trash.value.files.length
      ? new Set()
      : new Set(trash.value.files.map((file) => file.id));
}

async function deleteSelectedTrashItems(): Promise<void> {
  const ids = [...selectedTrashIds.value];

  if (
    ids.length === 0 ||
    !window.confirm(
      `Окончательно удалить выбранные файлы (${ids.length})? Это действие нельзя отменить.`,
    )
  ) {
    return;
  }

  fileOperationRunning.value = true;
  error.value = '';
  const failed = new Set<number>();

  for (const id of ids) {
    try {
      await permanentlyDeleteMediaFile(id);
    } catch {
      failed.add(id);
    }
  }

  await refreshTrash();
  selectedTrashIds.value = failed;
  fileOperationRunning.value = false;

  if (failed.size > 0) {
    error.value = `Не удалось окончательно удалить ${failed.size} из ${ids.length} файлов. Они остались выбранными.`;
  }
}

function closeDetails(): void {
  selectedFileId.value = null;
  error.value = '';
}

async function submitMovie(): Promise<void> {
  const file = selectedFile.value;

  if (!file) {
    return;
  }

  const input: MovieInput = {
    originalTitle: movieForm.originalTitle.trim(),
    releaseYear: Number(movieForm.releaseYear),
    tmdbId: movieForm.tmdbId ? Number(movieForm.tmdbId) : null,
    imdbId: movieForm.imdbId.trim() || null,
  };
  savingMovie.value = true;
  error.value = '';

  try {
    const saved = await saveFileMovie(file.id, input);
    replaceFile(saved);
    selectFile(saved);
  } catch (requestError) {
    error.value = readRequestError(requestError, 'Не удалось сохранить фильм.');
  } finally {
    savingMovie.value = false;
  }
}

async function searchTmdb(): Promise<void> {
  const file = selectedFile.value;

  if (!file?.movie) {
    return;
  }

  tmdbSearching.value = true;
  error.value = '';

  try {
    const result = await searchMovieOnTmdb(file.movie.id);
    tmdbCandidates.value = result.candidates;
    replaceMovie(result.movie);
  } catch (requestError) {
    error.value = readRequestError(
      requestError,
      'Не удалось найти фильм в TMDB.',
    );
  } finally {
    tmdbSearching.value = false;
  }
}

async function chooseTmdbCandidate(candidate: TmdbCandidate): Promise<void> {
  const file = selectedFile.value;

  if (!file?.movie) {
    return;
  }

  tmdbSearching.value = true;
  error.value = '';

  try {
    const movie = await selectTmdbCandidate(file.movie.id, candidate.tmdbId);
    replaceMovie(movie);
    tmdbCandidates.value = [];
    movieForm.tmdbId = movie.tmdbId?.toString() ?? '';
    movieForm.imdbId = movie.imdbId ?? '';
  } catch (requestError) {
    error.value = readRequestError(
      requestError,
      'Не удалось сохранить выбранный фильм TMDB.',
    );
  } finally {
    tmdbSearching.value = false;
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

function metadataStatusLabel(file: MediaFile): string {
  const status = file.movie?.metadataMatchStatus;

  if (status === 'matched') {
    return 'TMDB сопоставлен';
  }

  if (status === 'needs_review') {
    return 'Нужно выбрать совпадение';
  }

  if (status === 'not_found') {
    return 'Совпадений не найдено';
  }

  if (status === 'error') {
    return 'Ошибка поиска';
  }

  if (status === 'searching') {
    return 'Идёт поиск';
  }

  return 'Поиск ещё не выполнялся';
}

function readRequestError(requestError: unknown, fallback: string): string {
  return requestError instanceof Error ? requestError.message : fallback;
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

  void refreshLibrary();
  void refreshTrash();
});

onBeforeUnmount(() => {
  loadMoreObserver?.disconnect();

  if (pollTimer !== undefined) {
    window.clearTimeout(pollTimer);
  }
});
</script>

<template>
  <section>
    <div class="page-heading library-heading">
      <div>
        <h1>Библиотека</h1>
      </div>
      <RouterLink
        v-if="!library.mediaConfigured"
        class="scan-button"
        to="/settings"
      >
        <FolderOpen :size="17" />
        Настроить медиатеку
      </RouterLink>
      <button
        v-else
        class="scan-button"
        :disabled="scanRunning || startingScan"
        type="button"
        @click="scanLibrary"
      >
        <LoaderCircle
          v-if="scanRunning || startingScan"
          class="is-spinning"
          :size="17"
        />
        <RefreshCw
          v-else
          :size="17"
        />
        {{ scanRunning ? 'Сканирование…' : 'Сканировать' }}
      </button>
    </div>

    <div class="library-summary">
      <div>
        <strong>{{ statusText }}</strong>
        <span v-if="library.scan?.completedAt">
          Последнее сканирование {{ formatDate(library.scan.completedAt) }}
        </span>
      </div>
      <CheckCircle2
        v-if="library.scan?.status === 'completed'"
        class="library-summary-status status-ok"
        :size="22"
      />
      <AlertTriangle
        v-else-if="
          library.scan?.status === 'failed' ||
          library.scan?.status === 'completed_with_errors'
        "
        class="library-summary-status status-error"
        :size="22"
      />
    </div>

    <div
      v-if="error"
      class="library-alert"
      role="alert"
    >
      <AlertTriangle :size="18" />
      {{ error }}
    </div>

    <div
      v-if="library.scan?.errors.length"
      class="scan-errors"
    >
      <strong>Не удалось прочитать некоторые пути</strong>
      <ul>
        <li
          v-for="scanError in library.scan.errors"
          :key="`${scanError.relativePath}:${scanError.code}`"
        >
          <code>{{ scanError.relativePath }}</code>
          <span>{{ scanError.message }}</span>
        </li>
      </ul>
    </div>

    <div class="library-toolbar">
      <label class="library-search">
        <Search :size="16" />
        <span class="visually-hidden">Поиск по библиотеке</span>
        <input
          v-model="query"
          placeholder="Название или имя файла"
          type="search"
        />
      </label>
      <label>
        <span>Состояние</span>
        <select v-model="statusFilter">
          <option value="all">Все файлы</option>
          <option value="valid">Корректная структура</option>
          <option value="needs_organization">Требуют организации</option>
          <option value="matched">Есть карточка фильма</option>
          <option value="unmatched">Без карточки фильма</option>
        </select>
      </label>
      <label>
        <span>Сортировка</span>
        <select v-model="sort">
          <option value="title">По названию</option>
          <option value="size">По размеру</option>
          <option value="modified">По дате изменения</option>
        </select>
      </label>
    </div>

    <div class="section-heading">
      <div>
        <h2>Ваша коллекция</h2>
        <span>{{ filteredFiles.length }} из {{ library.files.length }}</span>
      </div>
      <button
        class="trash-open-button"
        type="button"
        @click="trashOpen = true"
      >
        <Trash2 :size="15" />
        Корзина
        <span>{{ trash.files.length }}</span>
      </button>
      <button
        class="secondary-button library-select-button"
        type="button"
        @click="
          librarySelectionMode
            ? closeLibrarySelection()
            : (librarySelectionMode = true)
        "
      >
        <CheckCircle2 :size="15" />
        {{ librarySelectionMode ? 'Отменить выбор' : 'Выбрать фильмы' }}
      </button>
      <div
        aria-label="Вид библиотеки"
        class="view-switcher"
        role="group"
      >
        <button
          aria-label="Показывать карточками"
          :aria-pressed="viewMode === 'cards'"
          class="view-switcher-button"
          :class="{ 'is-active': viewMode === 'cards' }"
          type="button"
          @click="setViewMode('cards')"
        >
          <Grid2X2 :size="16" />
          Карточки
        </button>
        <button
          aria-label="Показывать таблицей"
          :aria-pressed="viewMode === 'table'"
          class="view-switcher-button"
          :class="{ 'is-active': viewMode === 'table' }"
          type="button"
          @click="setViewMode('table')"
        >
          <List :size="17" />
          Таблица
        </button>
      </div>
    </div>

    <div
      v-if="librarySelectionMode"
      class="library-bulk-bar"
    >
      <strong>Выбрано: {{ selectedLibraryCount }}</strong>
      <button
        type="button"
        @click="toggleAllFilteredFiles"
      >
        Выбрать все найденные
      </button>
      <button
        class="library-bulk-danger"
        :disabled="selectedLibraryCount === 0 || fileOperationRunning"
        type="button"
        @click="moveSelectedFilesToTrash"
      >
        <LoaderCircle
          v-if="fileOperationRunning"
          class="is-spinning"
          :size="15"
        />
        <Trash2
          v-else
          :size="15"
        />
        Переместить в корзину
      </button>
    </div>

    <div
      v-if="loading"
      class="empty-state"
    >
      <LoaderCircle
        class="is-spinning empty-loader"
        :size="28"
      />
      <h3>Загружаем библиотеку</h3>
    </div>

    <div
      v-else-if="!library.mediaConfigured"
      class="empty-state"
    >
      <div class="empty-icon">
        <FolderOpen :size="27" />
      </div>
      <h3>Каталог медиатеки не настроен</h3>
      <p>Укажите доступный каталог, прежде чем запускать сканирование.</p>
      <RouterLink
        class="secondary-link"
        to="/settings"
      >
        Перейти в настройки
      </RouterLink>
    </div>

    <div
      v-else-if="library.files.length === 0"
      class="empty-state"
    >
      <div class="empty-icon">
        <FolderOpen :size="27" />
      </div>
      <h3>Видеофайлы пока не найдены</h3>
      <p>
        Разместите фильм как
        <code>Original Title (Year)/Original Title (Year).ext</code>
        и запустите сканирование.
      </p>
    </div>

    <div
      v-else-if="filteredFiles.length === 0"
      class="empty-state"
    >
      <div class="empty-icon">
        <FileQuestion :size="27" />
      </div>
      <h3>Ничего не найдено</h3>
      <p>Измените запрос или выбранный фильтр.</p>
    </div>

    <div
      v-else-if="viewMode === 'cards'"
      class="movie-grid"
    >
      <button
        v-for="file in visibleFiles"
        :key="file.id"
        class="movie-card"
        :class="{ 'is-selected': selectedLibraryIds.has(file.id) }"
        type="button"
        @click="
          librarySelectionMode
            ? toggleLibrarySelection(file.id)
            : selectFile(file)
        "
      >
        <span
          v-if="librarySelectionMode"
          class="library-selection-indicator"
        >
          <CheckCircle2 :size="17" />
        </span>
        <span class="movie-card-poster">
          <img
            v-if="file.movie?.posterPath"
            :alt="`Постер фильма ${file.displayName}`"
            decoding="async"
            loading="lazy"
            :src="posterUrl(file.movie.posterPath, 'w342')"
          />
          <span
            v-else
            class="movie-card-placeholder"
          >
            <ImageOff :size="30" />
          </span>
          <span
            v-if="file.movie?.voteAverage"
            class="movie-card-rating"
          >
            <Star :size="12" />
            {{ file.movie.voteAverage.toFixed(1) }}
          </span>
          <span class="movie-card-copy">
            <strong>
              {{ file.movie?.localizedTitle ?? file.displayName }}
            </strong>
            <span>
              {{ file.movie?.releaseYear ?? 'Год не указан' }}
              <template v-if="file.movie?.runtimeMinutes">
                · {{ formatRuntime(file.movie.runtimeMinutes) }}
              </template>
            </span>
          </span>
        </span>
      </button>
    </div>

    <div
      v-else-if="viewMode === 'table'"
      class="media-list"
    >
      <button
        v-for="file in visibleFiles"
        :key="file.id"
        class="media-row"
        :class="{ 'is-selected': selectedLibraryIds.has(file.id) }"
        type="button"
        @click="
          librarySelectionMode
            ? toggleLibrarySelection(file.id)
            : selectFile(file)
        "
      >
        <span
          v-if="librarySelectionMode"
          class="library-selection-indicator"
        >
          <CheckCircle2 :size="17" />
        </span>
        <span class="media-file-thumbnail">
          <img
            v-if="file.movie?.posterPath"
            :alt="`Постер фильма ${file.displayName}`"
            decoding="async"
            loading="lazy"
            :src="posterUrl(file.movie.posterPath, 'w342')"
          />
          <FileVideo2
            v-else
            :size="22"
          />
        </span>
        <span class="media-file-copy">
          <strong>{{ file.movie?.localizedTitle ?? file.displayName }}</strong>
          <span
            v-if="
              file.movie?.localizedTitle &&
              file.movie.localizedTitle !== file.movie.originalTitle
            "
          >
            {{ file.movie.originalTitle }}
          </span>
        </span>
        <span class="media-table-facts">
          <strong>{{ file.movie?.releaseYear ?? 'Год не указан' }}</strong>
          <small v-if="file.movie?.runtimeMinutes">
            {{ formatRuntime(file.movie.runtimeMinutes) }}
          </small>
        </span>
        <span
          v-if="file.movie?.voteAverage"
          class="media-table-rating"
        >
          <Star :size="14" />
          {{ file.movie.voteAverage.toFixed(1) }}
        </span>
        <span
          v-else
          class="media-table-rating is-empty"
        >
          Нет рейтинга
        </span>
      </button>
    </div>

    <div
      v-if="hasMoreFiles"
      :key="visibleCount"
      ref="loadMoreSentinel"
      aria-live="polite"
      class="library-load-sentinel"
    >
      <LoaderCircle
        class="is-spinning"
        :size="18"
      />
      <span>
        Показано {{ visibleFiles.length }} из {{ filteredFiles.length }}
      </span>
    </div>

    <div
      v-if="selectedFile"
      class="details-backdrop"
      @click.self="closeDetails"
    >
      <aside
        aria-label="Сведения о файле"
        class="file-details"
      >
        <div class="file-details-heading">
          <div>
            <h2>{{ selectedFile.displayName }}</h2>
          </div>
          <button
            aria-label="Закрыть сведения"
            type="button"
            @click="closeDetails"
          >
            <X :size="19" />
          </button>
        </div>

        <div
          v-if="selectedFile.movie"
          class="movie-details-hero"
        >
          <div class="movie-details-poster">
            <img
              v-if="selectedFile.movie.posterPath"
              :alt="`Постер фильма ${selectedFile.displayName}`"
              :src="posterUrl(selectedFile.movie.posterPath)"
            />
            <span v-else>
              <ImageOff :size="30" />
              Постер отсутствует
            </span>
          </div>
          <div class="movie-details-copy">
            <p class="movie-details-original-title">
              {{
                selectedFile.movie.localizedTitle ??
                selectedFile.movie.originalTitle
              }}
            </p>
            <div class="movie-details-facts">
              <span>
                {{ selectedFile.movie.releaseYear }}
              </span>
              <span v-if="selectedFile.movie.runtimeMinutes">
                <Timer :size="14" />
                {{ formatRuntime(selectedFile.movie.runtimeMinutes) }}
              </span>
              <span v-if="selectedFile.movie.originalLanguage">
                <Languages :size="14" />
                {{ selectedFile.movie.originalLanguage.toUpperCase() }}
              </span>
              <span v-if="selectedFile.movie.voteAverage">
                <Star :size="14" />
                {{ selectedFile.movie.voteAverage.toFixed(1) }}
              </span>
            </div>
            <p
              v-if="selectedFile.movie.overview"
              class="movie-details-overview"
            >
              {{ selectedFile.movie.overview }}
            </p>
            <p
              v-else
              class="movie-details-overview is-muted"
            >
              Описание появится после успешного сопоставления с TMDB.
            </p>
          </div>
        </div>

        <dl class="file-properties">
          <div>
            <dt>Структура</dt>
            <dd>{{ structureLabel(selectedFile.structureStatus) }}</dd>
          </div>
          <div>
            <dt>Исходное имя</dt>
            <dd>{{ selectedFile.originalFileName }}</dd>
          </div>
          <div>
            <dt>Расширение</dt>
            <dd>{{ selectedFile.extension }}</dd>
          </div>
          <div>
            <dt>Размер</dt>
            <dd>{{ formatSize(selectedFile.sizeBytes) }}</dd>
          </div>
          <div class="file-property-wide">
            <dt>Путь</dt>
            <dd>{{ selectedFile.relativePath }}</dd>
          </div>
        </dl>

        <form
          class="movie-form"
          @submit.prevent="submitMovie"
        >
          <div class="movie-form-heading">
            <Pencil :size="16" />
            <div>
              <h3>Карточка фильма</h3>
              <p>Файл на диске не будет перемещён или переименован.</p>
            </div>
          </div>

          <label for="movie-title">Оригинальное название</label>
          <input
            id="movie-title"
            v-model="movieForm.originalTitle"
            maxlength="200"
            required
            type="text"
          />

          <label for="movie-year">Год выпуска</label>
          <input
            id="movie-year"
            v-model.number="movieForm.releaseYear"
            :max="maximumReleaseYear"
            min="1888"
            required
            type="number"
          />

          <div class="external-id-grid">
            <div>
              <label for="movie-tmdb">TMDB ID</label>
              <input
                id="movie-tmdb"
                v-model="movieForm.tmdbId"
                min="1"
                placeholder="Необязательно"
                type="number"
              />
            </div>
            <div>
              <label for="movie-imdb">IMDb ID</label>
              <input
                id="movie-imdb"
                v-model="movieForm.imdbId"
                pattern="tt[0-9]{7,10}"
                placeholder="tt0133093"
                type="text"
              />
            </div>
          </div>

          <button
            class="movie-save-button"
            :disabled="savingMovie"
            type="submit"
          >
            <LoaderCircle
              v-if="savingMovie"
              class="is-spinning"
              :size="16"
            />
            <Save
              v-else
              :size="16"
            />
            Сохранить карточку
          </button>
        </form>

        <section
          v-if="selectedFile.movie"
          class="file-operations"
        >
          <div class="file-operations-heading">
            <FolderPen :size="17" />
            <div>
              <h3>Организация файла</h3>
              <p>Привести каталог и файл к каноническому имени карточки.</p>
            </div>
          </div>

          <button
            class="rename-preview-button"
            :disabled="fileOperationRunning"
            type="button"
            @click="previewRename"
          >
            <FolderPen :size="16" />
            Предпросмотр имени
          </button>

          <div
            v-if="renamePreview"
            class="rename-preview"
          >
            <div>
              <span>Сейчас</span>
              <code>{{ renamePreview.currentPath }}</code>
            </div>
            <div>
              <span>После переименования</span>
              <code>{{ renamePreview.targetPath }}</code>
            </div>
            <p
              v-if="renamePreview.conflict"
              class="rename-conflict"
            >
              Итоговый путь уже занят. Переименование заблокировано.
            </p>
            <button
              class="rename-apply-button"
              :disabled="fileOperationRunning || renamePreview.conflict"
              type="button"
              @click="applyRename"
            >
              <LoaderCircle
                v-if="fileOperationRunning"
                class="is-spinning"
                :size="16"
              />
              <FolderPen
                v-else
                :size="16"
              />
              Переименовать файл
            </button>
          </div>

          <div class="file-danger-zone">
            <div>
              <strong>Переместить в корзину</strong>
              <span>
                Файл можно будет восстановить до окончательного удаления.
              </span>
            </div>
            <button
              :disabled="fileOperationRunning"
              type="button"
              @click="moveSelectedFileToTrash"
            >
              <Trash2 :size="15" />
              В корзину
            </button>
          </div>
        </section>

        <section
          v-if="selectedFile.movie"
          class="tmdb-panel"
        >
          <div class="tmdb-panel-heading">
            <div>
              <span>TMDB</span>
              <h3>Внешнее сопоставление</h3>
              <p>{{ metadataStatusLabel(selectedFile) }}</p>
            </div>
            <button
              :disabled="!library.tmdbConfigured || tmdbSearching"
              :title="
                library.tmdbConfigured
                  ? 'Повторить поиск в TMDB'
                  : 'Добавьте TMDB_API_TOKEN в .env'
              "
              type="button"
              @click="searchTmdb"
            >
              <LoaderCircle
                v-if="tmdbSearching"
                class="is-spinning"
                :size="15"
              />
              <Search
                v-else
                :size="15"
              />
              Найти
            </button>
          </div>

          <p
            v-if="!library.tmdbConfigured"
            class="tmdb-disabled"
          >
            Автоматический поиск отключён. Добавьте `TMDB_API_TOKEN` в `.env`.
          </p>

          <div
            v-if="selectedFile.movie.tmdbId"
            class="tmdb-linked"
          >
            <span>TMDB {{ selectedFile.movie.tmdbId }}</span>
            <span v-if="selectedFile.movie.imdbId">
              IMDb {{ selectedFile.movie.imdbId }}
            </span>
          </div>

          <div
            v-if="tmdbCandidates.length"
            class="tmdb-candidates"
          >
            <p>Выберите подходящий результат:</p>
            <button
              v-for="candidate in tmdbCandidates"
              :key="candidate.tmdbId"
              type="button"
              @click="chooseTmdbCandidate(candidate)"
            >
              <span class="tmdb-candidate-poster">
                <img
                  v-if="candidate.posterPath"
                  alt=""
                  :src="posterUrl(candidate.posterPath, 'w342')"
                />
                <ImageOff
                  v-else
                  :size="18"
                />
              </span>
              <span>
                <strong>{{ candidate.originalTitle }}</strong>
                <small v-if="candidate.title !== candidate.originalTitle">
                  {{ candidate.title }}
                </small>
              </span>
              <span>
                {{ candidate.releaseYear ?? 'Год неизвестен' }} ·
                {{ candidate.originalLanguage.toUpperCase() }}
              </span>
            </button>
          </div>
        </section>
      </aside>
    </div>

    <div
      v-if="trashOpen"
      class="details-backdrop"
      @click.self="trashOpen = false"
    >
      <aside
        aria-label="Корзина ReelShelf"
        class="file-details trash-drawer"
      >
        <div class="file-details-heading">
          <div>
            <span>БЕЗОПАСНОЕ УДАЛЕНИЕ</span>
            <h2>Корзина</h2>
          </div>
          <button
            aria-label="Закрыть корзину"
            type="button"
            @click="trashOpen = false"
          >
            <X :size="19" />
          </button>
        </div>

        <div
          v-if="trash.files.length === 0"
          class="trash-empty"
        >
          <Trash2 :size="26" />
          <strong>Корзина пуста</strong>
          <p>Удалённые из библиотеки фильмы появятся здесь.</p>
        </div>

        <div
          v-else
          class="trash-list"
        >
          <div class="trash-bulk-bar">
            <button
              type="button"
              @click="toggleAllTrashItems"
            >
              {{
                selectedTrashCount === trash.files.length
                  ? 'Снять выбор'
                  : 'Выбрать всё'
              }}
            </button>
            <span>Выбрано: {{ selectedTrashCount }}</span>
            <button
              class="trash-delete-button"
              :disabled="selectedTrashCount === 0 || fileOperationRunning"
              type="button"
              @click="deleteSelectedTrashItems"
            >
              <Trash2 :size="15" />
              Удалить выбранные
            </button>
          </div>
          <article
            v-for="file in trash.files"
            :key="file.id"
            :class="{ 'is-selected': selectedTrashIds.has(file.id) }"
          >
            <button
              :aria-label="`Выбрать ${file.displayName}`"
              class="trash-select-toggle"
              type="button"
              @click="toggleTrashSelection(file.id)"
            >
              <CheckCircle2 :size="17" />
            </button>
            <div>
              <strong>{{ file.displayName }}</strong>
              <span>{{ file.originalRelativePath }}</span>
              <small>
                {{ formatSize(file.sizeBytes) }} ·
                {{ formatDate(file.trashedAt) }}
              </small>
            </div>
            <div class="trash-actions">
              <button
                :disabled="fileOperationRunning"
                type="button"
                @click="restoreTrashItem(file.id)"
              >
                <RotateCcw :size="15" />
                Восстановить
              </button>
              <button
                class="trash-delete-button"
                :disabled="fileOperationRunning"
                type="button"
                @click="deleteTrashItem(file.id, file.displayName)"
              >
                <Trash2 :size="15" />
                Удалить
              </button>
            </div>
          </article>
        </div>
      </aside>
    </div>
  </section>
</template>
