<script lang="ts" setup>
import type { TorrentDownload } from '@reelshelf/contracts';
import {
  Download,
  LoaderCircle,
  Pause,
  Play,
  RefreshCw,
  Trash2,
  Upload,
  Wifi,
  WifiOff,
} from 'lucide-vue-next';
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import {
  addTorrent,
  changeTorrentState,
  loadDownloads,
} from '../api/downloads';

const POLL_INTERVAL_MS = 3000;
const INFINITE_ETA_SECONDS = 8_640_000;

const connection = ref({
  message: 'Проверяем подключение…',
  status: 'not_configured' as 'connected' | 'not_configured' | 'unavailable',
  version: null as string | null,
});
const torrents = ref<TorrentDownload[]>([]);
const errorMessage = ref('');
const loading = ref(true);
const pendingHash = ref<string | null>(null);
const originalTitle = ref('');
const releaseYear = ref<number | null>(null);
const selectedTorrent = ref<File | null>(null);
const uploading = ref(false);
let pollTimer: ReturnType<typeof setInterval> | undefined;

const connectionLabel = computed(() => {
  if (connection.value.status === 'connected') {
    return connection.value.version
      ? `Transmission ${connection.value.version}`
      : 'Transmission подключён';
  }

  if (connection.value.status === 'unavailable') {
    return 'Transmission недоступен';
  }

  return 'Подключение не настроено';
});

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
  return `${Math.round(progress * 100)}%`;
}

function isStopped(torrent: TorrentDownload): boolean {
  return torrent.state.toLowerCase().includes('stopped');
}

function stateLabel(torrent: TorrentDownload): string {
  const state = torrent.state.toLowerCase();

  if (state.includes('error') || state.includes('missing')) {
    return 'Ошибка';
  }

  if (state.includes('stopped')) {
    return 'Остановлено';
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

function selectTorrent(event: Event): void {
  const input = event.target as HTMLInputElement;
  selectedTorrent.value = input.files?.[0] ?? null;
}

async function submitTorrent(): Promise<void> {
  if (
    !selectedTorrent.value ||
    !releaseYear.value ||
    !originalTitle.value.trim()
  ) {
    errorMessage.value = 'Укажите название, год и выберите .torrent-файл.';

    return;
  }

  uploading.value = true;
  errorMessage.value = '';

  try {
    await addTorrent(
      selectedTorrent.value,
      originalTitle.value.trim(),
      releaseYear.value,
    );
    originalTitle.value = '';
    releaseYear.value = null;
    selectedTorrent.value = null;
    await refresh(true);
  } catch (error) {
    errorMessage.value =
      error instanceof Error ? error.message : 'Не удалось добавить торрент.';
  } finally {
    uploading.value = false;
  }
}

async function refresh(silent: boolean = false): Promise<void> {
  if (!silent) {
    loading.value = true;
  }

  try {
    const state = await loadDownloads();
    connection.value = state.connection;
    torrents.value = state.torrents;
    errorMessage.value = '';
  } catch (error) {
    errorMessage.value =
      error instanceof Error ? error.message : 'Не удалось обновить загрузки.';
  } finally {
    loading.value = false;
  }
}

async function runAction(
  torrent: TorrentDownload,
  action: 'remove' | 'start' | 'stop',
): Promise<void> {
  if (
    action === 'remove' &&
    !window.confirm(
      `Убрать задачу «${torrent.name}» из Transmission? Скачанные файлы останутся на диске.`,
    )
  ) {
    return;
  }

  pendingHash.value = torrent.hash;
  errorMessage.value = '';

  try {
    await changeTorrentState(torrent.hash, action);
    await refresh(true);
  } catch (error) {
    errorMessage.value =
      error instanceof Error ? error.message : 'Не удалось изменить загрузку.';
  } finally {
    pendingHash.value = null;
  }
}

onMounted(async () => {
  await refresh();
  pollTimer = setInterval(() => {
    void refresh(true);
  }, POLL_INTERVAL_MS);
});

onBeforeUnmount(() => {
  if (pollTimer) {
    clearInterval(pollTimer);
  }
});
</script>

<template>
  <section>
    <div class="downloads-heading page-heading">
      <div>
        <p class="eyebrow">ЦЕНТР ЗАГРУЗОК</p>
        <h1>Загрузки</h1>
        <p class="page-description">
          Добавляйте фильмы и управляйте загрузками Transmission.
        </p>
      </div>
      <div class="downloads-heading-actions">
        <span
          class="connection-badge"
          :class="`connection-badge--${connection.status}`"
        >
          <Wifi
            v-if="connection.status === 'connected'"
            :size="15"
          />
          <WifiOff
            v-else
            :size="15"
          />
          {{ connectionLabel }}
        </span>
        <button
          aria-label="Обновить список загрузок"
          class="downloads-refresh"
          :disabled="loading"
          title="Обновить"
          type="button"
          @click="refresh()"
        >
          <RefreshCw
            :class="{ 'is-spinning': loading }"
            :size="17"
          />
        </button>
      </div>
    </div>

    <form
      class="torrent-upload-card"
      @submit.prevent="submitTorrent"
    >
      <div class="torrent-upload-heading">
        <div>
          <h2>Добавить фильм</h2>
          <p>Файл будет сохранён как «Название (Год)».</p>
        </div>
        <Upload :size="22" />
      </div>
      <div class="torrent-upload-fields">
        <label>
          <span>Оригинальное название</span>
          <input
            v-model="originalTitle"
            autocomplete="off"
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
            max="3000"
            min="1888"
            placeholder="1999"
            required
            type="number"
          />
        </label>
        <label class="torrent-file-field">
          <span>Torrent-файл</span>
          <input
            accept=".torrent,application/x-bittorrent"
            required
            type="file"
            @change="selectTorrent"
          />
        </label>
        <button
          class="scan-button torrent-submit"
          :disabled="uploading || connection.status !== 'connected'"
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
    </form>

    <p
      v-if="errorMessage"
      class="form-message form-message--error"
      role="alert"
    >
      {{ errorMessage }}
    </p>

    <div class="section-heading">
      <h2>Очередь загрузок</h2>
      <span>{{ torrents.length }}</span>
    </div>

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
      v-else-if="connection.status !== 'connected'"
      class="empty-state download-empty"
    >
      <div class="empty-icon">
        <WifiOff :size="28" />
      </div>
      <h3>{{ connectionLabel }}</h3>
      <p>{{ connection.message }}</p>
    </div>

    <div
      v-else-if="torrents.length === 0"
      class="empty-state download-empty"
    >
      <div class="empty-icon">
        <Download :size="28" />
      </div>
      <h3>Очередь пуста</h3>
      <p>Добавьте первый фильм через форму выше.</p>
    </div>

    <div
      v-else
      class="downloads-list"
    >
      <article
        v-for="torrent in torrents"
        :key="torrent.hash"
        class="download-card"
      >
        <div class="download-copy">
          <div>
            <h3>{{ torrent.name }}</h3>
            <span>{{ stateLabel(torrent) }}</span>
          </div>
          <strong>{{ formatProgress(torrent.progress) }}</strong>
        </div>

        <div
          aria-hidden="true"
          class="download-progress-track"
        >
          <span :style="{ width: formatProgress(torrent.progress) }" />
        </div>

        <div class="download-transfer">
          <span>
            {{ formatBytes(torrent.downloadedBytes) }} из
            {{ formatBytes(torrent.sizeBytes) }}
          </span>
          <span>Скорость {{ formatSpeed(torrent.downloadSpeedBytes) }}</span>
          <span>Пиры {{ torrent.peersConnected }}</span>
          <span>Сиды {{ torrent.seedsAvailable }}</span>
          <span>Осталось {{ formatEta(torrent.etaSeconds) }}</span>
        </div>

        <div class="download-actions">
          <button
            v-if="isStopped(torrent)"
            :disabled="pendingHash === torrent.hash"
            type="button"
            @click="runAction(torrent, 'start')"
          >
            <Play :size="15" />
            Продолжить
          </button>
          <button
            v-else
            :disabled="pendingHash === torrent.hash"
            type="button"
            @click="runAction(torrent, 'stop')"
          >
            <Pause :size="15" />
            Остановить
          </button>
          <button
            class="download-remove"
            :disabled="pendingHash === torrent.hash"
            type="button"
            @click="runAction(torrent, 'remove')"
          >
            <Trash2 :size="15" />
            Убрать задачу
          </button>
        </div>
      </article>
    </div>
  </section>
</template>
