<script lang="ts" setup>
import { computed, onBeforeUnmount, ref } from 'vue';
import type {
  DownloadedFile,
  FileImportJob,
  FileImportPreview,
  ImportMovieSelection,
} from '@reelshelf/contracts';
import { enqueueFileImport, previewFileImport } from '@/api/fileImports';
import { canImportDownloaded } from '@/lib/downloadedFileFormatting';
import { formatBytes } from '@/lib/downloadFormatting';
import SideDrawer from '@/components/ui/SideDrawer.vue';
import ImportMoviePicker from './ImportMoviePicker.vue';

const props = defineProps<{ file: DownloadedFile; stale: boolean }>();
const emit = defineEmits<{
  close: [];
  queued: [job: FileImportJob];
  changed: [];
  failed: [message: string];
}>();
const selection = ref<ImportMovieSelection | null>(null);
const preview = ref<FileImportPreview | null>(null);
const confirmedSelection = ref<ImportMovieSelection | null>(null);
const completenessConfirmed = ref(false);
const loading = ref(false);
const busy = ref(false);
const error = ref('');
let request: AbortController | undefined;
let disposed = false;
type SourceSnapshot = Pick<
  DownloadedFile,
  'id' | 'version' | 'relativePath' | 'sizeBytes' | 'completeness'
>;
function sameSource(
  source: FileImportPreview['source'],
  file: SourceSnapshot,
): boolean {
  return (
    source.id === file.id &&
    source.version === file.version &&
    source.relativePath === file.relativePath &&
    source.sizeBytes === file.sizeBytes &&
    source.completeness === file.completeness
  );
}
const stalePreview = computed(
  () => preview.value !== null && !sameSource(preview.value.source, props.file),
);
const available = computed(
  () => !props.stale && canImportDownloaded(props.file),
);
const canConfirm = computed(
  () =>
    available.value &&
    !loading.value &&
    !busy.value &&
    preview.value !== null &&
    confirmedSelection.value !== null &&
    !stalePreview.value &&
    (!preview.value.requiresCompletenessConfirmation ||
      completenessConfirmed.value),
);
function invalidate(): void {
  request?.abort();
  request = undefined;
  preview.value = null;
  confirmedSelection.value = null;
  completenessConfirmed.value = false;
  loading.value = false;
  error.value = '';
}
function changeSelection(value: ImportMovieSelection | null): void {
  invalidate();
  selection.value = value;
}
async function check(): Promise<void> {
  if (!available.value || busy.value || !selection.value) {
    return;
  }
  invalidate();
  const current = new AbortController();
  request = current;
  loading.value = true;
  const choice = selection.value;
  const source = {
    id: props.file.id,
    version: props.file.version,
    relativePath: props.file.relativePath,
    sizeBytes: props.file.sizeBytes,
    completeness: props.file.completeness,
  };

  try {
    const result = await previewFileImport(source.id, choice, current.signal);

    if (request !== current || disposed) {
      return;
    }

    if (
      !result.token ||
      !result.targetPath ||
      !result.source.fileIdentity ||
      !result.source.rootIdentity ||
      !result.targetRootIdentity ||
      result.requiresCompletenessConfirmation !==
        (source.completeness !== 'confirmed_complete') ||
      !sameSource(result.source, source) ||
      !sameSource(result.source, props.file)
    ) {
      error.value =
        'Файл изменился. Обновите сведения и повторите предпросмотр.';
      emit('changed');

      return;
    }
    preview.value = result;
    confirmedSelection.value = choice;
  } catch (reason) {
    if (request === current && !disposed) {
      error.value =
        reason instanceof Error
          ? reason.message
          : 'Не удалось подготовить импорт.';
    }
  } finally {
    if (request === current && !disposed) {
      request = undefined;
      loading.value = false;
    }
  }
}
async function confirm(): Promise<void> {
  if (!canConfirm.value || !preview.value || !confirmedSelection.value) {
    return;
  }
  const snapshot = preview.value;
  const choice = confirmedSelection.value;
  busy.value = true;
  error.value = '';

  try {
    const job = await enqueueFileImport(snapshot.source.id, {
      selection: choice,
      token: snapshot.token,
      confirmCompleteness: completenessConfirmed.value,
    });

    if (
      job.sourceId !== snapshot.source.id ||
      job.targetPath !== snapshot.targetPath
    ) {
      throw new Error('Сервер вернул неизвестный результат импорта.');
    }

    if (!disposed) {
      emit('queued', job);
    }
  } catch (reason) {
    if (!disposed) {
      error.value =
        reason instanceof Error
          ? reason.message
          : 'Не удалось запустить импорт.';
      preview.value = null;
      confirmedSelection.value = null;
      completenessConfirmed.value = false;
      emit('failed', error.value);
    }
  } finally {
    busy.value = false;
  }
}
onBeforeUnmount(() => {
  disposed = true;
  request?.abort();
});
</script>

<template>
  <SideDrawer
    title="Импорт в медиатеку"
    :busy="busy"
    @close="emit('close')"
  >
    <div class="downloaded-operation-file">
      <strong>{{ file.name }}</strong>
      <small>{{ file.relativePath }} · {{ formatBytes(file.sizeBytes) }}</small>
      <small v-if="file.comment">{{ file.comment }}</small>
    </div>
    <ImportMoviePicker
      :file="file"
      :disabled="busy"
      @selection="changeSelection"
    />
    <button
      class="import-secondary"
      type="button"
      :disabled="!selection || !available || loading || busy"
      @click="check"
    >
      {{ loading ? 'Проверяем…' : 'Предпросмотр импорта' }}
    </button>
    <template v-if="preview">
      <div class="import-preview">
        <h3>
          {{ preview.movie.originalTitle }} ({{ preview.movie.releaseYear }})
        </h3>
        <p>
          {{
            preview.movieAction === 'link'
              ? 'Привязать к существующей карточке'
              : 'Создать карточку фильма'
          }}
        </p>
        <dl class="downloaded-preview">
          <dt>Исходный файл</dt>
          <dd>{{ preview.source.relativePath }}</dd>
          <dt>Путь в медиатеке</dt>
          <dd>{{ preview.targetPath }}</dd>
        </dl>
      </div>
      <label
        v-if="preview.requiresCompletenessConfirmation"
        class="torrent-check-option"
      >
        <input
          v-model="completenessConfirmed"
          type="checkbox"
          :disabled="busy || stalePreview || !available"
        />
        <span>
          Подтверждаю, что файл скачан полностью
          <small>Полнота этого файла не подтверждена сервером.</small>
        </span>
      </label>
    </template>
    <p
      v-if="stalePreview || !available"
      role="status"
    >
      Файл изменился или недоступен. Обновите сведения и повторите предпросмотр.
    </p>
    <p
      v-if="error"
      class="form-message form-message--error"
      role="alert"
    >
      {{ error }}
    </p>
    <button
      type="button"
      class="scan-button"
      :disabled="!canConfirm"
      @click="confirm"
    >
      {{ busy ? 'Ставим в очередь…' : 'Импортировать' }}
    </button>
  </SideDrawer>
</template>
