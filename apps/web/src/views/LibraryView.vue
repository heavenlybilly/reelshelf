<script lang="ts" setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import {
  AlertTriangle,
  CheckCircle2,
  FileVideo2,
  FolderOpen,
  LoaderCircle,
  RefreshCw,
} from 'lucide-vue-next';
import type { LibraryState, MediaFile } from '@reelshelf/contracts';
import { loadLibrary, startLibraryScan } from '../api/library';

const library = ref<LibraryState>({
  files: [],
  scan: null,
});
const error = ref('');
const loading = ref(true);
const startingScan = ref(false);
let pollTimer: number | undefined;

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

async function refreshLibrary(): Promise<void> {
  try {
    library.value = await loadLibrary();
    error.value = '';
  } catch (requestError) {
    error.value =
      requestError instanceof Error
        ? requestError.message
        : 'Не удалось обновить библиотеку.';
  } finally {
    loading.value = false;
  }

  schedulePoll();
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
    error.value =
      requestError instanceof Error
        ? requestError.message
        : 'Не удалось запустить сканирование.';
  } finally {
    startingScan.value = false;
  }
}

function fileKey(file: MediaFile): number {
  return file.id;
}

onMounted(() => {
  void refreshLibrary();
});

onBeforeUnmount(() => {
  if (pollTimer !== undefined) {
    window.clearTimeout(pollTimer);
  }
});
</script>

<template>
  <section>
    <div class="page-heading library-heading">
      <div>
        <p class="eyebrow">ЛОКАЛЬНАЯ КОЛЛЕКЦИЯ</p>
        <h1>Библиотека</h1>
        <p class="page-description">
          Видео из подключённого каталога медиатеки.
        </p>
      </div>
      <button
        class="scan-button"
        @click="scanLibrary"
        :disabled="scanRunning || startingScan"
        type="button"
      >
        <LoaderCircle
          class="is-spinning"
          :size="17"
          v-if="scanRunning || startingScan"
        />
        <RefreshCw
          :size="17"
          v-else
        />
        {{ scanRunning ? 'Сканирование…' : 'Сканировать' }}
      </button>
    </div>

    <div class="library-summary">
      <div class="library-summary-icon">
        <FolderOpen :size="25" />
      </div>
      <div>
        <span class="library-summary-label">СОСТОЯНИЕ КАТАЛОГА</span>
        <strong>{{ statusText }}</strong>
        <span v-if="library.scan?.completedAt">
          Последнее сканирование {{ formatDate(library.scan.completedAt) }}
        </span>
      </div>
      <CheckCircle2
        class="library-summary-status status-ok"
        :size="22"
        v-if="library.scan?.status === 'completed'"
      />
      <AlertTriangle
        class="library-summary-status status-error"
        :size="22"
        v-else-if="
          library.scan?.status === 'failed' ||
          library.scan?.status === 'completed_with_errors'
        "
      />
    </div>

    <div
      class="library-alert"
      role="alert"
      v-if="error"
    >
      <AlertTriangle :size="18" />
      {{ error }}
    </div>

    <div
      class="library-alert"
      role="status"
      v-if="library.scan?.errorMessage"
    >
      <AlertTriangle :size="18" />
      {{ library.scan.errorMessage }}
    </div>

    <div
      class="scan-errors"
      v-if="library.scan?.errors.length"
    >
      <strong>Не удалось прочитать некоторые пути</strong>
      <ul>
        <li
          :key="`${scanError.relativePath}:${scanError.code}`"
          v-for="scanError in library.scan.errors"
        >
          <code>{{ scanError.relativePath }}</code>
          <span>{{ scanError.message }}</span>
        </li>
      </ul>
    </div>

    <div class="section-heading">
      <h2>Ваша коллекция</h2>
      <span>{{ library.files.length }} файлов</span>
    </div>

    <div
      class="empty-state"
      v-if="loading"
    >
      <LoaderCircle
        class="is-spinning empty-loader"
        :size="28"
      />
      <h3>Загружаем библиотеку</h3>
    </div>

    <div
      class="empty-state"
      v-else-if="library.files.length === 0"
    >
      <div class="empty-icon">
        <FolderOpen :size="27" />
      </div>
      <h3>Видеофайлы пока не найдены</h3>
      <p>
        Добавьте фильмы в подключённый каталог и запустите сканирование.
        <br />
        Вложенные папки будут обработаны автоматически.
      </p>
      <span class="subtle-label">Поддерживаются популярные видеоформаты</span>
    </div>

    <div
      class="media-list"
      v-else
    >
      <article
        class="media-row"
        :key="fileKey(file)"
        v-for="file in library.files"
      >
        <span class="media-file-icon">
          <FileVideo2 :size="22" />
        </span>
        <div class="media-file-copy">
          <h3>{{ file.displayName }}</h3>
          <p :title="file.relativePath">{{ file.relativePath }}</p>
        </div>
        <span class="media-file-meta">{{ formatSize(file.sizeBytes) }}</span>
        <time
          class="media-file-date"
          :datetime="file.modifiedAt"
        >
          {{ formatDate(file.modifiedAt) }}
        </time>
      </article>
    </div>
  </section>
</template>
