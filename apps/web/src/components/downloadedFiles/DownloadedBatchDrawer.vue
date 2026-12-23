<script lang="ts" setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import type {
  DownloadedFile,
  DownloadedFileOperationPreview,
  FileImportJob,
  FileImportPreview,
  ImportMovieSelection,
} from '@reelshelf/contracts';
import {
  confirmDownloadedOperation,
  previewDownloadedOperation,
} from '@/api/downloadedFiles';
import { enqueueFileImport, previewFileImport } from '@/api/fileImports';
import {
  batchEligible,
  batchSourcePath,
  sameBatchFile,
  type BatchAction,
  type BatchFile,
} from '@/lib/downloadedBatch';
import SideDrawer from '@/components/ui/SideDrawer.vue';
import ImportMoviePicker from '@/components/fileImports/ImportMoviePicker.vue';

const props = defineProps<{
  action: BatchAction;
  files: BatchFile[];
  current: BatchFile[];
  imports: Map<number, FileImportJob>;
  stale: boolean;
}>();
const emit = defineEmits<{
  close: [];
  queued: [job: FileImportJob];
  changed: [];
  finished: [successful: number[]];
}>();
type Row = {
  file: BatchFile;
  selection: ImportMovieSelection | null;
  preview: FileImportPreview | DownloadedFileOperationPreview | null;
  confirmed: boolean;
  state: 'pending' | 'ready' | 'running' | 'done' | 'failed';
  message: string;
};
const rows = ref<Row[]>(
  props.files.map((file) => ({
    file: {
      ...file,
    },
    selection: null,
    preview: null,
    confirmed: false,
    state: 'pending',
    message: '',
  })),
);
const title = {
  import: 'Пакетный импорт',
  trash: 'Перемещение файлов в корзину',
  delete: 'Окончательное удаление файлов',
}[props.action];
const checking = ref(false);
const running = ref(false);
const finished = ref(false);
let disposed = false;
let request: AbortController | undefined;

function available(row: Row): boolean {
  const file = props.current.find((item) => item.id === row.file.id);

  return (
    !props.stale &&
    !!file &&
    sameBatchFile(row.file, file) &&
    batchEligible(file, props.action, props.imports)
  );
}
function changeSelection(
  row: Row,
  selection: ImportMovieSelection | null,
): void {
  row.selection = selection;
  row.preview = null;
  row.confirmed = false;
  row.state = 'pending';
  row.message = '';
}
function fail(row: Row, reason: unknown): void {
  row.state = 'failed';
  row.message =
    reason instanceof Error ? reason.message : 'Операция не выполнена.';
}
function ready(row: Row): boolean {
  return (
    row.state === 'ready' &&
    !!row.preview &&
    available(row) &&
    (!('source' in row.preview) ||
      !row.preview.requiresCompletenessConfirmation ||
      row.confirmed)
  );
}
const readyCount = computed(() => rows.value.filter(ready).length);
const canCheck = computed(
  () =>
    !finished.value &&
    !running.value &&
    !checking.value &&
    !props.stale &&
    rows.value.some(
      (row) => available(row) && (props.action !== 'import' || row.selection),
    ),
);

async function check(): Promise<void> {
  if (!canCheck.value) {
    return;
  }
  checking.value = true;
  const controller = new AbortController();
  request = controller;
  const targets = new Map<string, Row>();

  try {
    for (const row of rows.value) {
      if (disposed) {
        return;
      }
      row.preview = null;
      row.confirmed = false;
      row.message = '';
      row.state = 'pending';

      try {
        if (!available(row)) {
          throw new Error('Файл изменился или недоступен.');
        }

        if (props.action === 'import') {
          if (!row.selection) {
            throw new Error('Выберите фильм.');
          }
          const preview = await previewFileImport(
            row.file.id,
            row.selection,
            controller.signal,
          );

          if (
            !sameBatchFile(row.file, {
              ...row.file,
              ...preview.source,
            }) ||
            !preview.token ||
            !preview.source.fileIdentity ||
            !preview.source.rootIdentity ||
            !preview.targetRootIdentity ||
            !preview.targetPath ||
            preview.requiresCompletenessConfirmation !==
              (row.file.completeness !== 'confirmed_complete')
          ) {
            throw new Error(
              'Получен устаревший или некорректный предпросмотр.',
            );
          }
          const conflict = targets.get(preview.targetPath);

          if (conflict) {
            fail(
              conflict,
              new Error('Совпадает путь назначения другого файла.'),
            );
            throw new Error('Совпадает путь назначения другого файла.');
          }
          targets.set(preview.targetPath, row);
          row.preview = preview;
        } else {
          const preview = await previewDownloadedOperation(
            row.file.id,
            props.action,
            undefined,
            controller.signal,
          );

          if (
            preview.id !== row.file.id ||
            preview.operation !== props.action ||
            preview.expectedVersion !== row.file.version ||
            preview.sourcePath !== batchSourcePath(row.file) ||
            !preview.fileIdentity ||
            !preview.rootIdentity
          ) {
            throw new Error(
              'Получен устаревший или некорректный предпросмотр.',
            );
          }
          row.preview = preview;
        }

        if (!available(row)) {
          throw new Error('Файл изменился или недоступен.');
        }
        row.state = 'ready';
      } catch (reason) {
        if (!disposed) {
          fail(row, reason);
        }
      }
    }
  } finally {
    request = undefined;
    checking.value = false;
  }
}

async function confirm(): Promise<void> {
  if (!readyCount.value || checking.value || running.value || finished.value) {
    return;
  }
  // Freeze consent before the first mutation. Each mutation is revalidated by its API.
  const approved = rows.value.filter(ready);
  running.value = true;
  const successful: number[] = [];

  try {
    for (const row of rows.value) {
      if (disposed) {
        return;
      }

      if (!approved.includes(row)) {
        if (row.state !== 'failed') {
          fail(row, new Error('Нет актуального подтверждения.'));
        }
        continue;
      }

      if (!ready(row) || !row.preview) {
        fail(row, new Error('Файл изменился или недоступен.'));
        continue;
      }
      row.state = 'running';

      try {
        if ('source' in row.preview) {
          if (!row.selection) {
            throw new Error('Выберите фильм.');
          }
          const job = await enqueueFileImport(row.file.id, {
            selection: row.selection,
            token: row.preview.token,
            confirmCompleteness: row.confirmed,
          });

          if (
            job.sourceId !== row.file.id ||
            job.targetPath !== row.preview.targetPath
          ) {
            throw new Error('Сервер вернул неизвестный результат импорта.');
          }

          if (!disposed) {
            emit('queued', job);
          }
          row.message = `Импорт в очереди · №${job.id}`;
        } else {
          const result = await confirmDownloadedOperation(row.preview);

          if (result.id !== row.file.id) {
            throw new Error('Сервер вернул неизвестный результат операции.');
          }
          row.message =
            props.action === 'trash' ? 'Перемещён в корзину.' : 'Удалён.';
        }
        row.state = 'done';
        successful.push(row.file.id);
      } catch (reason) {
        if (!disposed) {
          fail(row, reason);
        }
      }
    }
    finished.value = true;

    if (!disposed) {
      emit('finished', successful);
    }
  } finally {
    running.value = false;

    if (!disposed) {
      emit('changed');
    }
  }
}
onMounted(() => {
  if (props.action !== 'import') {
    void check();
  }
});
onBeforeUnmount(() => {
  disposed = true;
  request?.abort();
});
</script>

<template>
  <SideDrawer
    :title="title"
    :busy="running"
    @close="emit('close')"
  >
    <p
      v-if="action === 'delete'"
      class="downloaded-warning"
    >
      Подтверждённые файлы будут безвозвратно удалены с диска.
    </p>
    <p v-else-if="action === 'trash'">
      Подтверждённые файлы можно будет восстановить из корзины.
    </p>
    <p v-else>
      Выберите фильм для каждого файла. Импорт будет поставлен в очередь.
    </p>
    <section
      v-for="row in rows"
      :key="row.file.id"
      class="downloaded-batch-row"
      :aria-label="row.file.name"
    >
      <h3>{{ row.file.name }}</h3>
      <small>{{ batchSourcePath(row.file) }}</small>
      <ImportMoviePicker
        v-if="action === 'import' && !finished"
        :file="row.file as DownloadedFile"
        :disabled="checking || running"
        @selection="changeSelection(row, $event)"
      />
      <dl
        v-if="row.preview"
        class="downloaded-preview"
      >
        <template v-if="'source' in row.preview">
          <dt>Фильм</dt>
          <dd>
            {{ row.preview.movie.originalTitle }} ({{
              row.preview.movie.releaseYear
            }}) ·
            {{
              row.preview.movieAction === 'link'
                ? 'Привязать карточку'
                : 'Создать карточку'
            }}
          </dd>
        </template>
        <dt v-if="row.preview.targetPath">Путь назначения</dt>
        <dd v-if="row.preview.targetPath">{{ row.preview.targetPath }}</dd>
      </dl>
      <label
        v-if="
          row.preview &&
          'source' in row.preview &&
          row.preview.requiresCompletenessConfirmation &&
          !finished
        "
        class="torrent-check-option"
      >
        <input
          v-model="row.confirmed"
          type="checkbox"
          :disabled="
            checking || running || !available(row) || row.state !== 'ready'
          "
        />
        Подтверждаю, что файл скачан полностью
      </label>
      <p
        v-if="row.state === 'ready' && !available(row)"
        role="status"
      >
        Файл изменился или недоступен.
      </p>
      <p
        v-if="row.state === 'running'"
        role="status"
      >
        Выполняем…
      </p>
      <p
        v-if="row.message"
        :role="row.state === 'failed' ? 'alert' : 'status'"
        :class="
          row.state === 'failed'
            ? 'form-message form-message--error'
            : 'torrent-feedback'
        "
      >
        {{ row.message }}
      </p>
    </section>
    <template v-if="!finished">
      <button
        type="button"
        class="secondary-button"
        :disabled="!canCheck"
        @click="check"
      >
        {{ checking ? 'Проверяем…' : 'Проверить файлы' }}
      </button>
      <p role="status">
        Готово к подтверждению: {{ readyCount }} из {{ rows.length }}. Остальные
        файлы будут пропущены.
      </p>
      <button
        type="button"
        :class="action === 'delete' ? 'torrent-danger-button' : 'scan-button'"
        :disabled="!readyCount || checking || running"
        @click="confirm"
      >
        {{ running ? 'Выполняем…' : `Подтвердить (${readyCount})` }}
      </button>
    </template>
    <button
      v-else
      type="button"
      class="secondary-button"
      @click="emit('close')"
    >
      Готово
    </button>
  </SideDrawer>
</template>
