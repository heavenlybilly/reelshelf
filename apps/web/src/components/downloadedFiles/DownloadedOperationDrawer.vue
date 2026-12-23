<script lang="ts" setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import type {
  DownloadedFile,
  DownloadedFileOperation,
  DownloadedFileOperationPreview,
  DownloadedFileTrashEntry,
} from '@reelshelf/contracts';
import {
  confirmDownloadedOperation,
  previewDownloadedOperation,
} from '@/api/downloadedFiles';
import SideDrawer from '@/components/ui/SideDrawer.vue';

type File = DownloadedFile | DownloadedFileTrashEntry;
const props = defineProps<{
  file: File;
  operation: DownloadedFileOperation;
  stale: boolean;
}>();
const emit = defineEmits<{
  close: [];
  completed: [];
  changed: [];
  failed: [message: string];
}>();
const titleLabels: Record<DownloadedFileOperation, string> = {
  rename: 'Переименование файла',
  trash: 'Перемещение в корзину',
  restore: 'Восстановление файла',
  delete: 'Окончательное удаление',
};
const confirmLabels: Record<DownloadedFileOperation, string> = {
  rename: 'Переименовать',
  trash: 'Переместить в корзину',
  restore: 'Восстановить',
  delete: 'Удалить навсегда',
};
const name = ref(props.file.name);
const preview = ref<DownloadedFileOperationPreview | null>(null);
const previewName = ref('');
const loading = ref(false);
const busy = ref(false);
const error = ref('');
let request: AbortController | undefined;
let disposed = false;
const sourcePath = computed(() =>
  'trashRelativePath' in props.file
    ? props.file.trashRelativePath
    : props.file.relativePath,
);
const originalPath = computed(() =>
  'originalRelativePath' in props.file
    ? props.file.originalRelativePath
    : props.file.relativePath,
);
const previewStale = computed(
  () =>
    preview.value !== null &&
    (preview.value.expectedVersion !== props.file.version ||
      preview.value.sourcePath !== sourcePath.value),
);
const canConfirm = computed(
  () =>
    !props.stale &&
    !loading.value &&
    !busy.value &&
    preview.value !== null &&
    !previewStale.value &&
    (props.operation !== 'rename' || previewName.value === name.value),
);

function invalidate(): void {
  request?.abort();
  request = undefined;
  preview.value = null;
  loading.value = false;
  error.value = '';
}

async function check(): Promise<void> {
  if (
    busy.value ||
    props.stale ||
    (props.operation === 'rename' && !name.value.trim())
  ) {
    return;
  }
  invalidate();
  const current = new AbortController();
  request = current;
  const requestedVersion = props.file.version;
  const requestedSource = sourcePath.value;
  const requestedName = name.value;
  loading.value = true;

  try {
    const result = await previewDownloadedOperation(
      props.file.id,
      props.operation,
      requestedName,
      current.signal,
    );

    if (request !== current || disposed) {
      return;
    }

    if (
      result.id !== props.file.id ||
      result.operation !== props.operation ||
      !result.fileIdentity ||
      !result.rootIdentity ||
      result.expectedVersion !== requestedVersion ||
      result.expectedVersion !== props.file.version ||
      result.sourcePath !== requestedSource ||
      result.sourcePath !== sourcePath.value
    ) {
      error.value = 'Файл изменился. Обновите сведения и повторите проверку.';
      emit('changed');

      return;
    }
    preview.value = result;
    previewName.value = requestedName;
  } catch (reason) {
    if (request === current && !disposed) {
      error.value =
        reason instanceof Error
          ? reason.message
          : 'Не удалось проверить операцию.';
    }
  } finally {
    if (request === current && !disposed) {
      loading.value = false;
      request = undefined;
    }
  }
}

async function confirm(): Promise<void> {
  if (!canConfirm.value || !preview.value) {
    return;
  }
  const snapshot = preview.value;
  const confirmedName = previewName.value;
  busy.value = true;
  error.value = '';

  try {
    const result = await confirmDownloadedOperation(snapshot, confirmedName);

    if (result.id !== snapshot.id) {
      throw new Error('Сервер вернул неизвестный результат операции.');
    }

    if (!disposed) {
      emit('completed');
    }
  } catch (reason) {
    if (!disposed) {
      error.value =
        reason instanceof Error
          ? reason.message
          : 'Не удалось выполнить операцию.';
      preview.value = null;
      emit('failed', error.value);
    }
  } finally {
    busy.value = false;
  }
}
onMounted(() => {
  if (props.operation !== 'rename') {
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
    :title="titleLabels[operation]"
    :busy="busy"
    @close="emit('close')"
  >
    <div class="downloaded-operation-file">
      <strong>{{ file.name }}</strong>
      <small>{{ originalPath }}</small>
    </div>
    <form
      v-if="operation === 'rename'"
      class="torrent-task-form"
      @submit.prevent="check"
    >
      <label class="torrent-field">
        <span>Новое имя файла (с расширением)</span>
        <input
          v-model="name"
          type="text"
          maxlength="255"
          :disabled="busy"
          @input="invalidate"
        />
      </label>
      <button
        type="submit"
        class="secondary-button"
        :disabled="
          stale || busy || loading || !name.trim() || name === file.name
        "
      >
        Проверить новое имя
      </button>
    </form>
    <p
      v-if="operation === 'delete'"
      class="downloaded-warning"
    >
      Файл будет безвозвратно удалён с диска.
    </p>
    <p v-else-if="operation === 'trash'">
      Файл будет перемещён в корзину скачанных файлов. Его можно восстановить.
    </p>
    <p
      v-if="loading"
      role="status"
    >
      Проверяем файл и путь на диске…
    </p>
    <dl
      v-if="preview"
      class="downloaded-preview"
    >
      <dt>Исходный путь</dt>
      <dd>{{ preview.sourcePath }}</dd>
      <template v-if="preview.targetPath !== null">
        <dt>Путь назначения</dt>
        <dd>{{ preview.targetPath }}</dd>
      </template>
    </dl>
    <p
      v-if="previewStale || stale"
      role="status"
    >
      Сведения изменились или устарели. Повторите проверку после обновления
      списка.
    </p>
    <p
      v-if="error"
      class="form-message form-message--error"
      role="alert"
    >
      {{ error }}
    </p>
    <button
      v-if="operation !== 'rename' && (!preview || previewStale) && !loading"
      type="button"
      class="secondary-button"
      :disabled="stale || busy"
      @click="check"
    >
      Повторить проверку
    </button>
    <button
      type="button"
      :class="operation === 'delete' ? 'torrent-danger-button' : 'scan-button'"
      :disabled="!canConfirm"
      @click="confirm"
    >
      {{ busy ? 'Выполняем…' : confirmLabels[operation] }}
    </button>
  </SideDrawer>
</template>
