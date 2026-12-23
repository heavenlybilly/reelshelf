<script lang="ts" setup>
import type {
  LegacyDownloads,
  OperationHistoryItem,
} from '@reelshelf/contracts';
import {
  AlertCircle,
  Check,
  Clock3,
  LoaderCircle,
  RefreshCw,
} from 'lucide-vue-next';
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import { loadOperations } from '../api/operations';
import { usePolling } from '@/composables/usePolling';
import { useImportJobs } from '@/composables/useImportJobs';
import ImportJobList from '@/components/fileImports/ImportJobList.vue';
import ImportJobDrawer from '@/components/fileImports/ImportJobDrawer.vue';
import type { FileImportJob } from '@reelshelf/contracts';

const operations = ref<OperationHistoryItem[]>([]);
const legacyDownloads = ref<LegacyDownloads>();
const loading = ref(true);
const error = ref('');
let request: AbortController | null = null;
let disposed = false;
const imports = useImportJobs();
const selectedImport = ref<number | null>(null);
const generalOperations = computed(() => {
  const ids = new Set(imports.jobs.value.map((job) => job.operationHistoryId));

  return operations.value.filter(
    (operation) =>
      operation.type !== 'downloaded_import' || !ids.has(operation.id),
  );
});
function importChanged(job: FileImportJob): void {
  imports.update(job);
  void refresh(true);
}
function refreshAll(): void {
  void imports.refresh(true);
  void refresh(true);
}

const typeLabels: Record<OperationHistoryItem['type'], string> = {
  delete: 'Удаление',
  download_scan: 'Сканирование загрузок',
  downloaded_delete: 'Удаление из корзины загрузок',
  downloaded_import: 'Импорт скачанного файла',
  downloaded_rename: 'Переименование скачанного файла',
  downloaded_restore: 'Восстановление скачанного файла',
  downloaded_trash: 'Корзина загрузок',
  import: 'Импорт',
  rename: 'Переименование',
  restore: 'Восстановление',
  scan: 'Сканирование',
  trash: 'Корзина',
  torrent_remove: 'Удаление загрузки',
};

const statusLabels: Record<OperationHistoryItem['status'], string> = {
  completed: 'Готово',
  error: 'Ошибка',
  partial: 'Частично',
  running: 'Выполняется',
};

function formatDate(value: string): string {
  return new Intl.DateTimeFormat('ru-RU', {
    dateStyle: 'medium',
    timeStyle: 'short',
  }).format(new Date(value));
}

async function refresh(replace = false): Promise<void> {
  if (disposed || (request && !replace)) {
    return;
  }
  request?.abort();
  const current = new AbortController();
  request = current;

  try {
    const response = await loadOperations(current.signal);

    if (request === current && !disposed) {
      operations.value = response.operations;
      legacyDownloads.value = response.legacyDownloads;
      error.value = '';
    }
  } catch (reason) {
    if (request === current && !disposed) {
      error.value =
        reason instanceof Error
          ? reason.message
          : 'Не удалось обновить историю.';
    }
  } finally {
    if (request === current && !disposed) {
      request = null;
      loading.value = false;
    }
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
</script>

<template>
  <section class="operations-page">
    <header class="operations-header">
      <div>
        <span class="page-eyebrow">Системные события</span>
        <h1>История</h1>
        <p>Последние действия с медиатекой и загрузками.</p>
      </div>
      <button
        type="button"
        @click="refreshAll"
      >
        <RefreshCw :size="17" />
        Обновить
      </button>
    </header>

    <section
      v-if="
        legacyDownloads &&
        (legacyDownloads.totalJobs || legacyDownloads.imports)
      "
      class="import-jobs"
      aria-label="Прежние загрузки"
    >
      <h2>Прежние загрузки</h2>
      <p>
        Задач: {{ legacyDownloads.totalJobs }} · Файлов:
        {{ legacyDownloads.files }} · Записей импорта:
        {{ legacyDownloads.imports }}
      </p>
      <p
        v-if="legacyDownloads.unresolvedCount"
        class="downloaded-warning"
        role="status"
      >
        Незавершённых задач: {{ legacyDownloads.unresolvedCount }}. Связанные
        данные защищены; для восстановления требуется проверка прежней базы и
        файлов.
      </p>
      <article
        v-for="job in legacyDownloads.jobs"
        :key="job.hash"
        class="import-job-row"
      >
        <div class="import-job-info">
          <strong>{{ job.title }} ({{ job.year }})</strong>
          <small>{{ job.hash }}</small>
          <small>
            {{ job.status
            }}{{ job.addPending ? ' · Добавление не подтверждено' : '' }}
          </small>
        </div>
      </article>
      <p v-if="legacyDownloads.jobs.length < legacyDownloads.unresolvedCount">
        Показано {{ legacyDownloads.jobs.length }} из
        {{ legacyDownloads.unresolvedCount }}
      </p>
    </section>
    <ImportJobList
      :jobs="imports.jobs.value"
      :error="imports.error.value"
      @details="selectedImport = $event"
    />
    <ImportJobDrawer
      v-if="selectedImport !== null"
      :id="selectedImport"
      :key="selectedImport"
      @close="selectedImport = null"
      @changed="importChanged"
    />
    <p
      v-if="error"
      class="operations-error"
    >
      {{ error }}
    </p>
    <div
      v-if="loading"
      class="operations-empty"
    >
      <LoaderCircle
        class="spin"
        :size="24"
      />
    </div>
    <div
      v-else-if="
        generalOperations.length === 0 && imports.jobs.value.length === 0
      "
      class="operations-empty"
    >
      <Clock3 :size="26" />
      <h2>История пока пуста</h2>
      <p>Здесь появятся сканирования и операции с файлами.</p>
    </div>
    <div
      v-else-if="generalOperations.length"
      class="operations-list"
    >
      <article
        v-for="operation in generalOperations"
        :key="operation.id"
        class="operation-row"
      >
        <span :class="['operation-status-icon', `is-${operation.status}`]">
          <LoaderCircle
            v-if="operation.status === 'running'"
            class="spin"
            :size="17"
          />
          <Check
            v-else-if="operation.status === 'completed'"
            :size="17"
          />
          <AlertCircle
            v-else
            :size="17"
          />
        </span>
        <div class="operation-main">
          <div>
            <h2>{{ operation.title }}</h2>
            <span>{{ typeLabels[operation.type] }}</span>
          </div>
          <p v-if="operation.target">{{ operation.target }}</p>
          <p
            v-if="operation.errorMessage"
            class="operation-error"
          >
            {{ operation.errorMessage }}
          </p>
        </div>
        <div class="operation-meta">
          <strong :class="`is-${operation.status}`">
            {{ statusLabels[operation.status] }}
          </strong>
          <time :datetime="operation.createdAt">
            {{ formatDate(operation.createdAt) }}
          </time>
        </div>
      </article>
    </div>
  </section>
</template>
