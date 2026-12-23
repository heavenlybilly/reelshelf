<script lang="ts" setup>
import type {
  TmdbCandidate,
  TorrentDownload,
  TorrentFile,
  TorrentPreview,
} from '@reelshelf/contracts';
import {
  File as FileIcon,
  FileUp,
  FileVideo2,
  LoaderCircle,
  Plus,
  RefreshCw,
  Search,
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
import TorrentDetailsDrawer from '../components/downloads/TorrentDetailsDrawer.vue';
import TorrentQueue from '../components/downloads/TorrentQueue.vue';
import { usePolling } from '../composables/usePolling';
import { formatBytes } from '../lib/downloadFormatting';
import type { DownloadsConnection, TorrentAction } from '../lib/downloadTypes';

const POLL_INTERVAL_MS = 2000;

const connection = ref<DownloadsConnection>({
  freeSpaceBytes: null,
  message: '',
  staleSince: null,
  status: null,
  version: null,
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

function toggleActionMenu(hash: string): void {
  actionMenuHash.value = actionMenuHash.value === hash ? null : hash;
}

function showFeedback(
  text: string,
  type: 'error' | 'success' = 'success',
): void {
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
  action: TorrentAction,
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
    const messages: Record<TorrentAction, string> = {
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

const polling = usePolling(() => refresh(true), POLL_INTERVAL_MS);

onMounted(async () => {
  document.addEventListener('click', closeActionMenu);
  document.addEventListener('keydown', handleGlobalKeydown);
  await refresh();
  polling.start();
});

onBeforeUnmount(() => {
  document.removeEventListener('click', closeActionMenu);
  document.removeEventListener('keydown', handleGlobalKeydown);

  if (feedbackTimer) {
    clearTimeout(feedbackTimer);
  }
});
</script>

<template>
  <section>
    <div class="downloads-heading page-heading">
      <div>
        <h1>Прежние загрузки</h1>
        <RouterLink
          class="legacy-download-link"
          to="/downloads"
        >
          К текущим загрузкам
        </RouterLink>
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
                !selectedPreviewFile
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

    <TorrentQueue
      :action-menu-hash="actionMenuHash"
      :connection="connection"
      :connection-label="connectionLabel"
      :loading="loading"
      :pending-hash="pendingHash"
      :queue-error="queueError"
      :torrents="torrents"
      @action="runAction"
      @add="addPanelOpen = true"
      @open-details="openDetails"
      @toggle-menu="toggleActionMenu"
    />

    <TorrentDetailsDrawer
      v-if="detailsTorrent"
      :files="detailsFiles"
      :free-space-bytes="connection.freeSpaceBytes"
      :loading="detailsLoading"
      :torrent="detailsTorrent"
      @close="detailsTorrent = null"
    />
  </section>
</template>
