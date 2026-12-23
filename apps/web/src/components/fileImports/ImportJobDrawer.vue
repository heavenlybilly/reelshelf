<script lang="ts" setup>
import { onBeforeUnmount, onMounted, ref } from 'vue';
import type { FileImportJob, FileImportAttempts } from '@reelshelf/contracts';
import {
  loadImportJob,
  loadImportAttempts,
  retryFileImport,
} from '@/api/fileImports';
import { usePolling } from '@/composables/usePolling';
import {
  attemptStateLabels,
  canRetryImport,
  importPhase,
  importStateLabels,
} from '@/lib/fileImportFormatting';
import SideDrawer from '@/components/ui/SideDrawer.vue';

const props = defineProps<{ id: number }>();
const emit = defineEmits<{ close: []; changed: [job: FileImportJob] }>();
const job = ref<FileImportJob | null>(null);
const attempts = ref<FileImportAttempts['attempts']>([]);
const loading = ref(true);
const busy = ref(false);
const error = ref('');
const actionError = ref('');
let request: AbortController | null = null;
let disposed = false;
const date = (value: number) => new Date(value).toLocaleString('ru-RU');
async function refresh(replace = false): Promise<void> {
  if (disposed || (request && !replace)) {
    return;
  }
  request?.abort();
  const current = new AbortController();
  request = current;

  try {
    const [currentJob, history] = await Promise.all([
      loadImportJob(props.id, current.signal),
      loadImportAttempts(props.id, current.signal),
    ]);

    if (request === current && !disposed) {
      job.value = currentJob;
      attempts.value = history.attempts;
      error.value = '';
    }
  } catch (reason) {
    if (request === current && !disposed) {
      error.value =
        reason instanceof Error
          ? reason.message
          : 'Не удалось получить сведения об импорте.';
    }
  } finally {
    if (request === current && !disposed) {
      request = null;
      loading.value = false;
    }
  }
}
async function retry(): Promise<void> {
  if (!job.value || !canRetryImport(job.value) || busy.value || error.value) {
    return;
  }
  busy.value = true;
  actionError.value = '';

  try {
    const result = await retryFileImport(props.id);

    if (!disposed) {
      job.value = result;
      emit('changed', result);
      await refresh(true);
    }
  } catch (reason) {
    if (!disposed) {
      actionError.value =
        reason instanceof Error
          ? reason.message
          : 'Не удалось повторить импорт.';
      await refresh(true);
    }
  } finally {
    busy.value = false;
  }
}
const polling = usePolling(refresh, 3000);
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
  <SideDrawer
    title="Состояние импорта"
    :busy="busy"
    @close="emit('close')"
  >
    <p
      v-if="loading"
      role="status"
    >
      Загружаем сведения…
    </p>
    <p
      v-if="error"
      class="form-message form-message--error"
      role="alert"
    >
      {{ error }}
    </p>
    <template v-if="job">
      <div class="import-job-info">
        <strong>{{ job.targetPath }}</strong>
        <span>
          {{ importStateLabels[job.state] }} · {{ importPhase(job.phase) }}
        </span>
        <small>
          Создан {{ date(job.createdAt) }}
          <template v-if="job.completedAt !== null">
            · завершён {{ date(job.completedAt) }}
          </template>
        </small>
        <RouterLink
          v-if="job.state === 'completed'"
          to="/"
          class="legacy-download-link"
        >
          Открыть библиотеку
        </RouterLink>
        <div class="torrent-progress">
          <progress
            :value="job.progressPercent"
            max="100"
            aria-label="Прогресс импорта"
          />
          <strong>{{ job.progressPercent }}%</strong>
        </div>
        <p
          v-if="job.errorMessage"
          class="downloaded-warning"
        >
          {{ job.errorMessage }}
        </p>
      </div>
      <button
        v-if="canRetryImport(job)"
        type="button"
        class="scan-button"
        :disabled="busy || Boolean(error)"
        @click="retry"
      >
        {{ busy ? 'Повторяем…' : 'Повторить восстановление' }}
      </button>
      <p v-else-if="job.state === 'error'">
        Для нового запуска выполните свежий предпросмотр исходного файла.
      </p>
      <p
        v-if="actionError"
        class="form-message form-message--error"
        role="alert"
      >
        {{ actionError }}
      </p>
      <h3>Попытки ({{ job.attemptCount }})</h3>
      <div
        v-if="attempts.length"
        class="torrent-file-list"
      >
        <article
          v-for="attempt in attempts"
          :key="attempt.attempt"
          class="torrent-task-file"
        >
          <strong>
            Попытка {{ attempt.attempt }} ·
            {{ attemptStateLabels[attempt.state] }}
          </strong>
          <small>
            {{ date(attempt.startedAt) }}
            <template v-if="attempt.completedAt !== null">
              – {{ date(attempt.completedAt) }}
            </template>
          </small>
          <p
            v-if="attempt.errorMessage"
            class="downloaded-warning"
          >
            {{ attempt.errorMessage }}
          </p>
        </article>
      </div>
      <p v-else>Попыток пока нет.</p>
    </template>
    <button
      type="button"
      class="import-secondary"
      :disabled="busy"
      @click="refresh(true)"
    >
      Обновить
    </button>
  </SideDrawer>
</template>
