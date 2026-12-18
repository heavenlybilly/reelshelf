<script lang="ts" setup>
import type {
  TmdbCandidate,
  TorrentDownload,
  TorrentFile,
  TorrentPreview,
} from '@reelshelf/contracts';
import {
  Download,
  Ellipsis,
  LoaderCircle,
  Pause,
  Play,
  Plus,
  RefreshCw,
  Radio,
  Search,
  FileUp,
  File as FileIcon,
  FileVideo2,
  HardDrive,
  Trash2,
  BadgeCheck,
  Upload,
  WifiOff,
  X,
} from 'lucide-vue-next';
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import {
  addTorrent,
  changeTorrentState,
  loadDownloads,
  loadDownloadMovieByTmdbId,
  loadTorrentFiles,
  previewTorrent,
  searchDownloadMovie,
} from '../api/downloads';

const POLL_INTERVAL_MS = 2000;
const INFINITE_ETA_SECONDS = 8_640_000;

const connection = ref({
  freeSpaceBytes: null as number | null,
  message: '',
  staleSince: null as string | null,
  status: null as 'connected' | 'not_configured' | 'unavailable' | null,
  version: null as string | null,
});
const torrents = ref<TorrentDownload[]>([]);
const errorMessage = ref('');
const queueError = ref('');
const loading = ref(true);
const refreshing = ref(false);
const pendingHash = ref<string | null>(null);
const actionFeedback = ref<{
  text: string;
  type: 'error' | 'success';
} | null>(null);
const movieQuery = ref('');
const releaseYear = ref<number | null>(null);
const tmdbId = ref<number | null>(null);
const movieCandidates = ref<TmdbCandidate[]>([]);
const selectedMovie = ref<TmdbCandidate | null>(null);
const searchingMovie = ref(false);
const selectedTorrent = ref<File | null>(null);
const torrentPreview = ref<TorrentPreview | null>(null);
const selectedFileIndex = ref<number | null>(null);
const previewingTorrent = ref(false);
const torrentInput = ref<HTMLInputElement | null>(null);
const uploading = ref(false);
const addPanelOpen = ref(false);
const actionMenuHash = ref<string | null>(null);
const detailsTorrent = ref<TorrentDownload | null>(null);
const detailsFiles = ref<TorrentFile[]>([]);
const detailsLoading = ref(false);
let pollTimer: ReturnType<typeof setInterval> | undefined;
let feedbackTimer: ReturnType<typeof setTimeout> | undefined;

const connectionLabel = computed(() => {
  if (queueError.value) {
    return 'Не удалось обновить очередь';
  }

  if (connection.value.status === 'connected') {
    return 'Transmission';
  }

  if (connection.value.status === 'unavailable') {
    return torrents.value.length
      ? 'Transmission · данные устарели'
      : 'Transmission недоступен';
  }

  return connection.value.status === 'not_configured'
    ? 'Подключение не настроено'
    : 'Проверяем подключение…';
});

const finalMovieName = computed(() => {
  const title = movieQuery.value.trim();

  return title && releaseYear.value ? `${title} (${releaseYear.value})` : '';
});

const selectedPreviewFile = computed(() => {
  return (
    torrentPreview.value?.files.find(
      (file) => file.index === selectedFileIndex.value,
    ) ?? null
  );
});

const selectedFileFits = computed(() => {
  const available = connection.value.freeSpaceBytes;
  const required = selectedPreviewFile.value?.sizeBytes;

  return available === null || required === undefined || required <= available;
});

const totalRemainingBytes = computed(() =>
  torrents.value.reduce(
    (total, torrent) => total + torrent.leftUntilDoneBytes,
    0,
  ),
);

function formatBytes(bytes: number): string {
  if (bytes <= 0) {
    return '0 Б';
  }

  const units = ['Б', 'КБ', 'МБ', 'ГБ', 'ТБ'];
  const unitIndex = Math.min(
    Math.floor(Math.log(bytes) / Math.log(1024)),
    units.length - 1,
  );
  const value = bytes / 1024 ** unitIndex;

  return `${value.toLocaleString('ru-RU', {
    maximumFractionDigits: unitIndex === 0 ? 0 : 1,
  })} ${units[unitIndex]}`;
}

function formatSpeed(bytes: number): string {
  return `${formatBytes(bytes)}/с`;
}

function formatEta(seconds: number): string {
  if (seconds <= 0 || seconds >= INFINITE_ETA_SECONDS) {
    return '—';
  }

  const hours = Math.floor(seconds / 3600);
  const minutes = Math.ceil((seconds % 3600) / 60);

  if (hours > 0) {
    return `${hours} ч ${minutes} мин`;
  }

  return `${Math.max(1, minutes)} мин`;
}

function formatProgress(progress: number): string {
  if (progress >= 1) {
    return '100%';
  }

  const percent = progress * 100;
  const digits = percent >= 99 && percent < 100 ? 3 : 1;

  return `${percent.toLocaleString('ru-RU', {
    maximumFractionDigits: digits,
    minimumFractionDigits: digits,
  })}%`;
}

function progressWidth(progress: number): string {
  return `${Math.min(1, Math.max(0, progress)) * 100}%`;
}

function formatDate(value: string | null): string {
  if (!value) {
    return '—';
  }

  return new Intl.DateTimeFormat('ru-RU', {
    dateStyle: 'medium',
    timeStyle: 'short',
  }).format(new Date(value));
}

function formatRetry(at: string): string {
  return new Intl.DateTimeFormat('ru-RU', {
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  }).format(new Date(at));
}

function isStopped(torrent: TorrentDownload): boolean {
  return torrent.state.toLowerCase().includes('stopped');
}

function hasInsufficientSpace(torrent: TorrentDownload): boolean {
  return (
    connection.value.freeSpaceBytes !== null &&
    torrent.leftUntilDoneBytes > connection.value.freeSpaceBytes
  );
}

function stateLabel(torrent: TorrentDownload): string {
  if (torrent.importStatus === 'completed') {
    return 'В библиотеке';
  }

  if (torrent.importStatus === 'importing') {
    return 'Добавляется в библиотеку';
  }

  if (torrent.importStatus === 'ready') {
    return 'Готов к переносу';
  }

  if (torrent.importStatus === 'seeding') {
    return 'Оставлен на раздаче';
  }

  if (torrent.importStatus === 'seeding_library') {
    return 'В медиатеке · раздаётся';
  }

  if (torrent.importStatus === 'orphaned') {
    return 'Осиротевшая задача';
  }

  if (torrent.importStatus === 'error') {
    return 'Ошибка импорта';
  }

  if (torrent.transmissionError) {
    return 'Ошибка Transmission';
  }

  if (hasInsufficientSpace(torrent)) {
    return 'Недостаточно места';
  }

  const state = torrent.state.toLowerCase();

  if (state.includes('error') || state.includes('missing')) {
    return 'Ошибка';
  }

  if (state.includes('stopped')) {
    return 'Остановлено';
  }

  if (torrent.isStalled && torrent.peersSendingToUs === 0) {
    return torrent.peersConnected === 0 ? 'Нет источников' : 'Нет передачи';
  }

  if (state.includes('upload')) {
    return 'Раздаётся';
  }

  if (state.includes('download')) {
    return 'Загружается';
  }

  if (state.includes('checking')) {
    return 'Проверяется';
  }

  if (torrent.progress >= 1) {
    return 'Завершено';
  }

  return 'В очереди';
}

async function selectTorrent(event: Event): Promise<void> {
  const input = event.target as HTMLInputElement;
  const torrent = input.files?.[0] ?? null;
  selectedTorrent.value = torrent;
  torrentPreview.value = null;
  selectedFileIndex.value = null;

  if (!torrent) {
    return;
  }

  previewingTorrent.value = true;
  errorMessage.value = '';

  try {
    const preview = await previewTorrent(torrent);
    torrentPreview.value = preview;
    selectedFileIndex.value = preview.suggestedFileIndex;
  } catch (error) {
    selectedTorrent.value = null;
    input.value = '';
    errorMessage.value =
      error instanceof Error
        ? error.message
        : 'Не удалось прочитать torrent-файл.';
  } finally {
    previewingTorrent.value = false;
  }
}

async function submitTorrent(): Promise<void> {
  if (!selectedTorrent.value) {
    errorMessage.value = 'Выберите .torrent-файл.';

    return;
  }

  if (!movieQuery.value.trim() || !releaseYear.value) {
    errorMessage.value = 'Укажите название фильма и год.';

    return;
  }

  if (
    !torrentPreview.value ||
    selectedFileIndex.value === null ||
    !selectedPreviewFile.value?.isVideo
  ) {
    errorMessage.value = 'Выберите основной видеофайл.';

    return;
  }

  uploading.value = true;
  errorMessage.value = '';

  try {
    await addTorrent(selectedTorrent.value, {
      infoHash: torrentPreview.value.infoHash,
      originalTitle: movieQuery.value.trim(),
      releaseYear: releaseYear.value,
      selectedFileIndex: selectedFileIndex.value,
      tmdbId: selectedMovie.value?.tmdbId,
    });
    movieQuery.value = '';
    releaseYear.value = null;
    tmdbId.value = null;
    movieCandidates.value = [];
    selectedMovie.value = null;
    selectedTorrent.value = null;
    torrentPreview.value = null;
    selectedFileIndex.value = null;

    if (torrentInput.value) {
      torrentInput.value.value = '';
    }

    addPanelOpen.value = false;
    await refresh(true);
  } catch (error) {
    errorMessage.value =
      error instanceof Error ? error.message : 'Не удалось добавить торрент.';
  } finally {
    uploading.value = false;
  }
}

async function searchMovie(): Promise<void> {
  const query = movieQuery.value.trim();

  if (!tmdbId.value && !query) {
    errorMessage.value = 'Введите название фильма или TMDB ID.';

    return;
  }

  searchingMovie.value = true;
  errorMessage.value = '';

  try {
    if (tmdbId.value) {
      movieCandidates.value = [await loadDownloadMovieByTmdbId(tmdbId.value)];
    } else {
      const result = await searchDownloadMovie(
        query,
        releaseYear.value ?? undefined,
      );
      movieCandidates.value = result.candidates;
    }
    selectedMovie.value = null;
  } catch (error) {
    errorMessage.value =
      error instanceof Error ? error.message : 'Не удалось выполнить поиск.';
  } finally {
    searchingMovie.value = false;
  }
}

function selectMovie(candidate: TmdbCandidate): void {
  if (!candidate.releaseYear) {
    return;
  }

  selectedMovie.value = candidate;
  movieQuery.value = candidate.originalTitle;
  releaseYear.value = candidate.releaseYear;
  tmdbId.value = candidate.tmdbId;
  movieCandidates.value = [];
}

function clearMovie(): void {
  selectedMovie.value = null;
  tmdbId.value = null;
}

function openTorrentPicker(): void {
  torrentInput.value?.click();
}

function closeAddPanel(): void {
  if (!uploading.value) {
    addPanelOpen.value = false;
  }
}

function closeActionMenu(): void {
  actionMenuHash.value = null;
}

function showFeedback(text: string, type: 'error' | 'success' = 'success') {
  actionFeedback.value = {
    text,
    type,
  };

  if (feedbackTimer) {
    clearTimeout(feedbackTimer);
  }

  feedbackTimer = setTimeout(() => {
    actionFeedback.value = null;
  }, 2600);
}

function handleGlobalKeydown(event: KeyboardEvent): void {
  if (event.key === 'Escape') {
    closeActionMenu();
  }
}

function posterUrl(path: string | null): string | undefined {
  return path ? `https://image.tmdb.org/t/p/w92${path}` : undefined;
}

async function refresh(silent: boolean = false): Promise<void> {
  if (refreshing.value) {
    return;
  }

  refreshing.value = true;

  if (!silent) {
    loading.value = true;
  }

  try {
    const state = await loadDownloads();
    connection.value = {
      ...state.connection,
      freeSpaceBytes: state.connection.freeSpaceBytes ?? null,
    };
    torrents.value = state.torrents;

    if (detailsTorrent.value) {
      detailsTorrent.value =
        state.torrents.find(
          (torrent) => torrent.hash === detailsTorrent.value?.hash,
        ) ?? null;
    }
    queueError.value = '';
  } catch (error) {
    queueError.value =
      error instanceof Error ? error.message : 'Не удалось обновить загрузки.';
  } finally {
    loading.value = false;
    refreshing.value = false;
  }
}

async function runAction(
  torrent: TorrentDownload,
  action:
    | 'finish'
    | 'keep-seeding'
    | 'move-and-seed'
    | 'delete-download'
    | 'recover-orphan'
    | 'delete-orphan'
    | 'dismiss-missing'
    | 'reannounce'
    | 'remove'
    | 'retry-import'
    | 'start'
    | 'stop'
    | 'verify',
): Promise<void> {
  if (
    action === 'delete-orphan' &&
    !window.confirm(
      `Удалить осиротевшую задачу «${torrent.name}» и все её данные?`,
    )
  ) {
    return;
  }

  if (
    action === 'delete-download' &&
    !window.confirm(
      `Удалить «${torrent.name}» из Transmission вместе со всеми скачанными данными? Это действие нельзя отменить.`,
    )
  ) {
    return;
  }

  if (
    action === 'finish' &&
    !window.confirm(
      torrent.importStatus === 'seeding_library'
        ? `Завершить раздачу «${torrent.name}» и удалить задачу Transmission? Фильм останется в медиатеке.`
        : `Перенести «${torrent.name}» в медиатеку? Задача Transmission и оставшиеся файлы исходной загрузки будут удалены после успешной каталогизации.`,
    )
  ) {
    return;
  }

  if (
    action === 'remove' &&
    !window.confirm(
      `Убрать задачу «${torrent.name}» из Transmission? Скачанные файлы останутся на диске.`,
    )
  ) {
    return;
  }

  pendingHash.value = torrent.hash;
  actionMenuHash.value = null;
  errorMessage.value = '';

  try {
    await changeTorrentState(torrent.hash, action);
    await refresh(true);
    const messages: Record<typeof action, string> = {
      finish: 'Фильм перенесён в медиатеку',
      'keep-seeding': 'Фильм оставлен на раздаче',
      'move-and-seed': 'Фильм перенесён и продолжает раздаваться',
      'delete-download': 'Загрузка и её данные удалены',
      'recover-orphan': 'Связь с загрузкой восстановлена',
      'delete-orphan': 'Осиротевшая задача удалена',
      'dismiss-missing': 'Неактуальная запись удалена',
      reannounce: 'Трекеры обновлены',
      remove: 'Задача убрана',
      'retry-import': 'Фильм перенесён в медиатеку',
      start: 'Загрузка продолжена',
      stop: 'Загрузка остановлена',
      verify: 'Проверка данных запущена',
    };
    showFeedback(messages[action]);
  } catch (error) {
    errorMessage.value =
      error instanceof Error ? error.message : 'Не удалось изменить загрузку.';
    showFeedback(errorMessage.value, 'error');
  } finally {
    pendingHash.value = null;
  }
}

async function openDetails(torrent: TorrentDownload): Promise<void> {
  detailsTorrent.value = torrent;
  detailsFiles.value = [];
  detailsLoading.value = true;

  try {
    detailsFiles.value = await loadTorrentFiles(torrent.hash);
  } catch (error) {
    errorMessage.value =
      error instanceof Error ? error.message : 'Не удалось получить файлы.';
  } finally {
    detailsLoading.value = false;
  }
}

onMounted(async () => {
  document.addEventListener('click', closeActionMenu);
  document.addEventListener('keydown', handleGlobalKeydown);
  await refresh();
  pollTimer = setInterval(() => {
    void refresh(true);
  }, POLL_INTERVAL_MS);
});

onBeforeUnmount(() => {
  document.removeEventListener('click', closeActionMenu);
  document.removeEventListener('keydown', handleGlobalKeydown);

  if (pollTimer) {
    clearInterval(pollTimer);
  }

  if (feedbackTimer) {
    clearTimeout(feedbackTimer);
  }
});
</script>

<template>
  <section>
    <div class="downloads-heading page-heading">
      <div>
        <h1>Загрузки</h1>
      </div>
      <div class="downloads-heading-actions">
        <span
          class="connection-badge"
          :class="`connection-badge--${queueError ? 'unavailable' : connection.status}`"
        >
          <span
            v-if="!queueError && connection.status === 'connected'"
            class="connection-live-dot"
          />
          <WifiOff
            v-else
            :size="15"
          />
          {{ connectionLabel }}
          <small v-if="!queueError && connection.status === 'connected'">
            live
          </small>
        </span>
        <button
          aria-label="Обновить список загрузок"
          class="downloads-refresh"
          :disabled="refreshing"
          title="Обновить"
          type="button"
          @click="refresh()"
        >
          <RefreshCw
            :class="{ 'is-spinning': refreshing }"
            :size="17"
          />
        </button>
        <button
          class="scan-button downloads-add-button"
          type="button"
          @click="addPanelOpen = true"
        >
          <Plus :size="17" />
          Добавить фильм
        </button>
      </div>
    </div>

    <Transition name="feedback">
      <div
        v-if="actionFeedback"
        class="downloads-feedback"
        :class="`downloads-feedback--${actionFeedback.type}`"
        role="status"
      >
        {{ actionFeedback.text }}
      </div>
    </Transition>

    <div
      v-if="addPanelOpen"
      class="downloads-drawer-backdrop"
      @click.self="closeAddPanel"
    >
      <aside
        aria-labelledby="add-download-title"
        aria-modal="true"
        class="downloads-drawer"
        role="dialog"
        tabindex="-1"
        @keydown.esc="closeAddPanel"
      >
        <header class="downloads-drawer-header">
          <div>
            <span>Новая загрузка</span>
            <h2 id="add-download-title">Добавить фильм</h2>
          </div>
          <button
            aria-label="Закрыть"
            type="button"
            @click="closeAddPanel"
          >
            <X :size="19" />
          </button>
        </header>
        <form
          class="torrent-upload-card"
          @submit.prevent="submitTorrent"
        >
          <p class="downloads-drawer-intro">
            Задайте имя файла, при желании найдите карточку TMDB и выберите
            torrent.
          </p>
          <div class="torrent-movie-fields">
            <label class="torrent-movie-query">
              <span>Оригинальное название</span>
              <input
                v-model="movieQuery"
                autocomplete="off"
                :readonly="Boolean(selectedMovie)"
                maxlength="200"
                placeholder="The Matrix"
                required
                type="text"
              />
            </label>
            <label>
              <span>Год</span>
              <input
                v-model.number="releaseYear"
                :readonly="Boolean(selectedMovie)"
                max="3000"
                min="1888"
                placeholder="1999"
                required
                type="number"
              />
            </label>
            <label>
              <span>TMDB ID · необязательно</span>
              <input
                v-model.number="tmdbId"
                :readonly="Boolean(selectedMovie)"
                min="1"
                placeholder="603"
                type="number"
              />
            </label>
            <button
              class="secondary-button torrent-search"
              :disabled="searchingMovie || (!movieQuery.trim() && !tmdbId)"
              type="button"
              @click="searchMovie"
            >
              <LoaderCircle
                v-if="searchingMovie"
                class="is-spinning"
                :size="16"
              />
              <Search
                v-else
                :size="16"
              />
              {{ tmdbId ? 'Найти по ID' : 'Найти в TMDB' }}
            </button>
          </div>
          <div
            v-if="selectedMovie"
            class="torrent-movie-selected"
          >
            <img
              v-if="posterUrl(selectedMovie.posterPath)"
              :alt="''"
              :src="posterUrl(selectedMovie.posterPath)"
            />
            <div>
              <strong>{{ selectedMovie.originalTitle }}</strong>
              <span>
                {{ selectedMovie.title }} · {{ selectedMovie.releaseYear }} ·
                будет сохранён как «{{ selectedMovie.originalTitle }} ({{
                  selectedMovie.releaseYear
                }})»
              </span>
            </div>
            <button
              type="button"
              @click="clearMovie"
            >
              Изменить
            </button>
          </div>
          <div
            v-else-if="movieCandidates.length"
            class="torrent-movie-results"
          >
            <button
              v-for="candidate in movieCandidates"
              :key="candidate.tmdbId"
              :disabled="!candidate.releaseYear"
              type="button"
              @click="selectMovie(candidate)"
            >
              <img
                v-if="posterUrl(candidate.posterPath)"
                :alt="''"
                :src="posterUrl(candidate.posterPath)"
              />
              <span>
                <strong>{{ candidate.originalTitle }}</strong>
                <small>
                  {{ candidate.title }} ·
                  {{ candidate.releaseYear ?? 'год неизвестен' }}
                </small>
              </span>
            </button>
          </div>
          <div
            v-if="torrentPreview"
            class="torrent-preview"
          >
            <div class="torrent-preview-heading">
              <div>
                <strong>{{ torrentPreview.name }}</strong>
                <span>
                  {{ torrentPreview.files.length }} файлов ·
                  {{ formatBytes(torrentPreview.totalSizeBytes) }}
                </span>
              </div>
              <span>Выберите основной видеофайл</span>
            </div>
            <div class="torrent-preview-files">
              <label
                v-for="file in torrentPreview.files"
                :key="file.index"
                :class="{
                  'is-selected': selectedFileIndex === file.index,
                  'is-unavailable': !file.isVideo,
                }"
              >
                <input
                  v-model="selectedFileIndex"
                  :disabled="!file.isVideo"
                  :value="file.index"
                  type="radio"
                />
                <FileVideo2
                  v-if="file.isVideo"
                  :size="18"
                />
                <FileIcon
                  v-else
                  :size="18"
                />
                <span>
                  <strong>{{ file.name }}</strong>
                  <small>{{ formatBytes(file.sizeBytes) }}</small>
                </span>
              </label>
            </div>
          </div>
          <div
            v-if="finalMovieName && selectedPreviewFile"
            class="torrent-confirmation"
          >
            <div>
              <span>Фильм</span>
              <strong>{{ finalMovieName }}</strong>
            </div>
            <div>
              <span>Файл</span>
              <strong>{{ selectedPreviewFile.name }}</strong>
            </div>
            <div>
              <span>Назначение</span>
              <strong>{{ finalMovieName }}/{{ finalMovieName }}.ext</strong>
            </div>
            <small v-if="selectedMovie">TMDB {{ selectedMovie.tmdbId }}</small>
            <small v-else>Без привязки к TMDB</small>
          </div>
          <div
            v-if="selectedPreviewFile && connection.freeSpaceBytes !== null"
            class="torrent-space-check"
            :class="{ 'is-error': !selectedFileFits }"
          >
            <HardDrive :size="17" />
            <span>
              Нужно {{ formatBytes(selectedPreviewFile.sizeBytes) }} · доступно
              {{ formatBytes(connection.freeSpaceBytes) }}
            </span>
            <strong>
              {{ selectedFileFits ? 'Места достаточно' : 'Недостаточно места' }}
            </strong>
          </div>
          <div class="torrent-upload-actions">
            <input
              ref="torrentInput"
              accept=".torrent,application/x-bittorrent"
              class="torrent-native-file"
              required
              type="file"
              @change="selectTorrent"
            />
            <button
              class="torrent-file-button"
              type="button"
              @click="openTorrentPicker"
            >
              <LoaderCircle
                v-if="previewingTorrent"
                class="is-spinning"
                :size="17"
              />
              <FileUp
                v-else
                :size="17"
              />
              {{
                previewingTorrent
                  ? 'Читаем torrent…'
                  : selectedTorrent
                    ? 'Изменить torrent'
                    : 'Выбрать torrent'
              }}
            </button>
            <span
              class="torrent-file-name"
              :class="{ 'torrent-file-name--selected': selectedTorrent }"
            >
              {{ selectedTorrent?.name ?? 'Файл не выбран' }}
            </span>
            <button
              class="scan-button torrent-submit"
              :disabled="
                uploading ||
                connection.status !== 'connected' ||
                !selectedTorrent ||
                !finalMovieName ||
                !selectedPreviewFile ||
                !selectedFileFits
              "
              type="submit"
            >
              <LoaderCircle
                v-if="uploading"
                class="is-spinning"
                :size="16"
              />
              <Upload
                v-else
                :size="16"
              />
              {{ uploading ? 'Добавляем…' : 'Начать загрузку' }}
            </button>
          </div>
          <p
            v-if="errorMessage"
            class="form-message form-message--error"
            role="alert"
          >
            {{ errorMessage }}
          </p>
        </form>
      </aside>
    </div>

    <p
      v-if="errorMessage && !addPanelOpen"
      class="form-message form-message--error"
      role="alert"
    >
      {{ errorMessage }}
    </p>

    <div class="downloads-queue-heading">
      <div>
        <h2>Очередь</h2>
        <p v-if="!queueError && connection.status === 'connected'">
          <span class="queue-live-dot" />
          Данные обновляются каждые две секунды
        </p>
      </div>
      <div
        v-if="
          torrents.length || (!queueError && connection.status === 'connected')
        "
        class="downloads-queue-summary"
      >
        <small v-if="connection.freeSpaceBytes !== null">
          {{ formatBytes(connection.freeSpaceBytes) }} свободно
          <template v-if="totalRemainingBytes">
            · {{ formatBytes(totalRemainingBytes) }} осталось
          </template>
        </small>
        <span>{{ torrents.length }}</span>
      </div>
    </div>

    <p
      v-if="
        torrents.length > 0 &&
        (queueError || connection.status === 'unavailable')
      "
      class="form-message form-message--error"
      role="status"
    >
      {{
        queueError
          ? `${queueError} Показано последнее полученное состояние.`
          : connection.message
      }}
    </p>

    <div
      v-if="loading && torrents.length === 0"
      class="empty-state download-empty"
    >
      <LoaderCircle
        class="is-spinning"
        :size="30"
      />
      <h3>Получаем состояние Transmission</h3>
    </div>

    <div
      v-else-if="
        torrents.length === 0 &&
        (queueError || connection.status !== 'connected')
      "
      class="empty-state download-empty"
    >
      <div class="empty-icon">
        <WifiOff :size="28" />
      </div>
      <h3>{{ connectionLabel }}</h3>
      <p>{{ queueError || connection.message }}</p>
    </div>

    <div
      v-else-if="torrents.length === 0"
      class="empty-state download-empty"
    >
      <div class="empty-icon">
        <Download :size="28" />
      </div>
      <h3>Очередь пуста</h3>
      <p>Новые фильмы появятся здесь после добавления.</p>
      <button
        class="secondary-button"
        type="button"
        @click="addPanelOpen = true"
      >
        <Plus :size="16" />
        Добавить фильм
      </button>
    </div>

    <div
      v-else
      aria-label="Очередь загрузок"
      class="download-queue"
      role="table"
    >
      <div
        class="download-queue-header"
        role="row"
      >
        <span role="columnheader">Фильм</span>
        <span role="columnheader">Размер</span>
        <span role="columnheader">Скорость</span>
        <span role="columnheader">Источники</span>
        <span role="columnheader">Осталось</span>
        <span
          class="sr-only"
          role="columnheader"
        >
          Действия
        </span>
      </div>
      <div
        v-for="torrent in torrents"
        :key="torrent.hash"
        class="download-queue-row"
        :class="{
          'has-open-menu': actionMenuHash === torrent.hash,
          'is-pending': pendingHash === torrent.hash,
        }"
        role="row"
        tabindex="0"
        @click="openDetails(torrent)"
        @keydown.enter="openDetails(torrent)"
      >
        <div
          class="download-queue-movie"
          role="cell"
        >
          <div class="download-queue-title">
            <strong>{{ torrent.name }}</strong>
            <span
              :class="{
                'is-warning':
                  (torrent.importStatus !== 'ready' &&
                    torrent.isStalled &&
                    torrent.peersSendingToUs === 0) ||
                  hasInsufficientSpace(torrent),
                'is-error': Boolean(torrent.transmissionError),
              }"
            >
              {{ stateLabel(torrent) }}
            </span>
          </div>
          <div class="download-queue-progress">
            <div
              aria-hidden="true"
              class="download-progress-track"
            >
              <span :style="{ width: progressWidth(torrent.progress) }" />
            </div>
            <b>{{ formatProgress(torrent.progress) }}</b>
          </div>
          <p
            v-if="torrent.importError"
            class="download-import-error"
          >
            {{ torrent.importError }}
            <span v-if="torrent.nextImportAttemptAt">
              Повтор в {{ formatRetry(torrent.nextImportAttemptAt) }}.
            </span>
          </p>
        </div>
        <div
          class="download-queue-metric"
          role="cell"
          data-label="Размер"
        >
          <strong>{{ formatBytes(torrent.downloadedBytes) }}</strong>
          <span>из {{ formatBytes(torrent.sizeBytes) }}</span>
        </div>
        <div
          class="download-queue-metric"
          role="cell"
          data-label="Скорость"
        >
          <strong>↓ {{ formatSpeed(torrent.downloadSpeedBytes) }}</strong>
          <span v-if="torrent.uploadSpeedBytes">
            ↑ {{ formatSpeed(torrent.uploadSpeedBytes) }}
          </span>
        </div>
        <div
          class="download-queue-metric"
          role="cell"
          data-label="Источники"
        >
          <strong>
            {{ torrent.peersSendingToUs }} / {{ torrent.seedsAvailable }}
          </strong>
          <span>передают / сиды</span>
        </div>
        <div
          class="download-queue-metric"
          role="cell"
          data-label="Осталось"
        >
          <strong>{{ formatEta(torrent.etaSeconds) }}</strong>
        </div>
        <div
          class="download-queue-actions"
          role="cell"
          @click.stop
        >
          <button
            :disabled="pendingHash === torrent.hash"
            aria-label="Действия с загрузкой"
            title="Действия"
            type="button"
            @click="
              actionMenuHash =
                actionMenuHash === torrent.hash ? null : torrent.hash
            "
          >
            <LoaderCircle
              v-if="pendingHash === torrent.hash"
              class="is-spinning"
              :size="16"
            />
            <Ellipsis
              v-else
              :size="17"
            />
          </button>
          <div
            v-if="actionMenuHash === torrent.hash"
            class="download-action-menu"
          >
            <button
              v-if="torrent.importStatus === 'orphaned'"
              type="button"
              @click="runAction(torrent, 'recover-orphan')"
            >
              <RefreshCw :size="15" />
              Восстановить связь
            </button>
            <button
              v-if="torrent.importStatus === 'orphaned'"
              class="download-remove"
              type="button"
              @click="runAction(torrent, 'delete-orphan')"
            >
              <Trash2 :size="15" />
              Удалить задачу и данные
            </button>
            <button
              v-if="torrent.state === 'missing'"
              class="download-remove"
              type="button"
              @click="runAction(torrent, 'dismiss-missing')"
            >
              <Trash2 :size="15" />
              Удалить неактуальную запись
            </button>
            <button
              v-if="
                torrent.importStatus === 'ready' ||
                torrent.importStatus === 'seeding' ||
                torrent.importStatus === 'seeding_library'
              "
              type="button"
              @click="runAction(torrent, 'finish')"
            >
              <Download :size="15" />
              {{
                torrent.importStatus === 'seeding_library'
                  ? 'Завершить раздачу'
                  : 'Перенести в медиатеку и завершить'
              }}
            </button>
            <button
              v-if="torrent.importStatus === 'ready'"
              type="button"
              @click="runAction(torrent, 'keep-seeding')"
            >
              <Radio :size="15" />
              Оставить на раздаче
            </button>
            <button
              v-if="
                torrent.importStatus === 'ready' ||
                torrent.importStatus === 'seeding'
              "
              type="button"
              @click="runAction(torrent, 'move-and-seed')"
            >
              <Download :size="15" />
              Перенести и продолжить раздачу
            </button>
            <button
              v-if="isStopped(torrent)"
              type="button"
              @click="runAction(torrent, 'start')"
            >
              <Play :size="15" />
              Продолжить
            </button>
            <button
              v-else
              type="button"
              @click="runAction(torrent, 'stop')"
            >
              <Pause :size="15" />
              Остановить
            </button>
            <button
              type="button"
              @click="runAction(torrent, 'verify')"
            >
              <BadgeCheck :size="15" />
              Проверить данные
            </button>
            <button
              type="button"
              @click="runAction(torrent, 'reannounce')"
            >
              <Radio :size="15" />
              Обновить трекеры
            </button>
            <button
              v-if="torrent.importStatus === 'error'"
              type="button"
              @click="runAction(torrent, 'retry-import')"
            >
              <RefreshCw :size="15" />
              Повторить импорт
            </button>
            <button
              v-if="
                torrent.importStatus !== 'seeding_library' &&
                torrent.importStatus !== 'completed' &&
                torrent.importStatus !== 'importing' &&
                torrent.importAttemptCount === 0
              "
              class="download-remove"
              type="button"
              @click="runAction(torrent, 'delete-download')"
            >
              <Trash2 :size="15" />
              Удалить загрузку и данные
            </button>
            <button
              v-if="torrent.importStatus === null"
              class="download-remove"
              type="button"
              @click="runAction(torrent, 'remove')"
            >
              <Trash2 :size="15" />
              Убрать задачу
            </button>
          </div>
        </div>
      </div>
    </div>

    <div
      v-if="detailsTorrent"
      class="downloads-drawer-backdrop"
      @click.self="detailsTorrent = null"
    >
      <aside
        aria-labelledby="download-details-title"
        aria-modal="true"
        class="downloads-drawer download-details-drawer"
        role="dialog"
        @keydown.esc="detailsTorrent = null"
      >
        <header class="downloads-drawer-header">
          <div>
            <span>Сведения о загрузке</span>
            <h2 id="download-details-title">{{ detailsTorrent.name }}</h2>
          </div>
          <button
            aria-label="Закрыть"
            type="button"
            @click="detailsTorrent = null"
          >
            <X :size="19" />
          </button>
        </header>
        <div class="download-details-content">
          <div class="download-details-progress">
            <strong>{{ formatProgress(detailsTorrent.progress) }}</strong>
            <span>{{ stateLabel(detailsTorrent) }}</span>
            <div class="download-progress-track">
              <span
                :style="{ width: progressWidth(detailsTorrent.progress) }"
              />
            </div>
            <small>
              {{ formatBytes(detailsTorrent.downloadedBytes) }} из
              {{ formatBytes(detailsTorrent.sizeBytes) }} · осталось
              {{ formatBytes(detailsTorrent.leftUntilDoneBytes) }}
            </small>
          </div>
          <dl class="download-details-grid">
            <div>
              <dt>Скачивание</dt>
              <dd>{{ formatSpeed(detailsTorrent.downloadSpeedBytes) }}</dd>
            </div>
            <div>
              <dt>Отдача</dt>
              <dd>{{ formatSpeed(detailsTorrent.uploadSpeedBytes) }}</dd>
            </div>
            <div>
              <dt>Передают данные</dt>
              <dd>
                {{ detailsTorrent.peersSendingToUs }} из
                {{ detailsTorrent.peersConnected }}
              </dd>
            </div>
            <div>
              <dt>Доступно сидов</dt>
              <dd>{{ detailsTorrent.seedsAvailable }}</dd>
            </div>
            <div>
              <dt>Осталось</dt>
              <dd>{{ formatEta(detailsTorrent.etaSeconds) }}</dd>
            </div>
            <div>
              <dt>Свободно на диске</dt>
              <dd>
                {{
                  connection.freeSpaceBytes === null
                    ? '—'
                    : formatBytes(connection.freeSpaceBytes)
                }}
              </dd>
            </div>
            <div>
              <dt>Коэффициент</dt>
              <dd>
                {{
                  detailsTorrent.ratio.toLocaleString('ru-RU', {
                    maximumFractionDigits: 2,
                  })
                }}
              </dd>
            </div>
            <div>
              <dt>Добавлено</dt>
              <dd>{{ formatDate(detailsTorrent.addedAt) }}</dd>
            </div>
            <div>
              <dt>Активность</dt>
              <dd>{{ formatDate(detailsTorrent.activityAt) }}</dd>
            </div>
          </dl>
          <p
            v-if="detailsTorrent.transmissionError"
            class="download-import-error"
          >
            {{ detailsTorrent.transmissionError }}
          </p>
          <section class="download-details-files">
            <h3>Файлы</h3>
            <LoaderCircle
              v-if="detailsLoading"
              class="is-spinning"
              :size="20"
            />
            <div
              v-for="file in detailsFiles"
              v-else
              :key="file.index"
            >
              <span>{{ file.name }}</span>
              <strong>{{ formatProgress(file.progress) }}</strong>
            </div>
          </section>
        </div>
      </aside>
    </div>
  </section>
</template>
