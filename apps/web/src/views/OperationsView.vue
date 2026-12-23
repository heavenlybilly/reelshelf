<script lang="ts" setup>
import type { OperationHistoryItem } from '@reelshelf/contracts';
import {
  AlertCircle,
  Check,
  Clock3,
  LoaderCircle,
  RefreshCw,
} from 'lucide-vue-next';
import { onBeforeUnmount, onMounted, ref } from 'vue';
import { loadOperations } from '../api/operations';

const operations = ref<OperationHistoryItem[]>([]);
const loading = ref(true);
const error = ref('');
let timer: ReturnType<typeof setInterval> | undefined;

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

async function refresh(silent = false): Promise<void> {
  if (!silent) {
    loading.value = true;
  }

  try {
    operations.value = (await loadOperations()).operations;
    error.value = '';
  } catch (reason) {
    error.value =
      reason instanceof Error ? reason.message : 'Не удалось обновить историю.';
  } finally {
    loading.value = false;
  }
}

onMounted(async () => {
  await refresh();
  timer = setInterval(() => void refresh(true), 5000);
});

onBeforeUnmount(() => {
  if (timer) {
    clearInterval(timer);
  }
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
        @click="refresh()"
      >
        <RefreshCw :size="17" />
        Обновить
      </button>
    </header>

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
      v-else-if="operations.length === 0"
      class="operations-empty"
    >
      <Clock3 :size="26" />
      <h2>История пока пуста</h2>
      <p>Здесь появятся сканирования и операции с файлами.</p>
    </div>
    <div
      v-else
      class="operations-list"
    >
      <article
        v-for="operation in operations"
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
