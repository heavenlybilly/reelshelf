<script lang="ts" setup>
import { computed, onBeforeUnmount, ref } from 'vue';
import type { TorrentPreview } from '@reelshelf/contracts';
import { addTorrentTask, previewTorrentTask } from '@/api/torrents';
import { formatBytes } from '@/lib/downloadFormatting';
import SideDrawer from '@/components/ui/SideDrawer.vue';

const emit = defineEmits<{
  close: [];
  added: [];
  changed: [];
}>();
const selectedFile = ref<File | null>(null);
const preview = ref<TorrentPreview | null>(null);
const indices = ref<number[]>([]);
const comment = ref('');
const auto = ref(false);
const loading = ref(false);
const busy = ref(false);
const error = ref('');
let request: AbortController | undefined;
let disposed = false;
const selectedSize = computed(
  () =>
    preview.value?.files
      .filter((file) => indices.value.includes(file.index))
      .reduce((sum, file) => sum + file.sizeBytes, 0) ?? 0,
);

async function selectFile(event: Event): Promise<void> {
  request?.abort();
  request = undefined;
  preview.value = null;
  indices.value = [];
  error.value = '';
  const file = (event.target as HTMLInputElement).files?.[0] ?? null;
  selectedFile.value = file;
  loading.value = false;

  if (!file) {
    return;
  }
  const current = new AbortController();
  request = current;
  loading.value = true;

  try {
    const result = await previewTorrentTask(file, current.signal);

    if (request !== current || disposed) {
      return;
    }
    preview.value = result;

    if (
      result.suggestedFileIndex !== null &&
      result.files.some((entry) => entry.index === result.suggestedFileIndex)
    ) {
      indices.value = [result.suggestedFileIndex];
    }
  } catch (reason) {
    if (request === current && !disposed) {
      error.value =
        reason instanceof Error
          ? reason.message
          : 'Не удалось прочитать torrent-файл.';
    }
  } finally {
    if (request === current && !disposed) {
      loading.value = false;
    }
  }
}

async function submit(): Promise<void> {
  if (
    !selectedFile.value ||
    !preview.value ||
    indices.value.length === 0 ||
    busy.value ||
    loading.value
  ) {
    return;
  }
  busy.value = true;
  error.value = '';

  try {
    await addTorrentTask(
      selectedFile.value,
      preview.value.infoHash,
      indices.value,
      comment.value,
      auto.value,
    );

    if (!disposed) {
      emit('added');
    }
  } catch (reason) {
    if (!disposed) {
      error.value =
        reason instanceof Error
          ? reason.message
          : 'Не удалось добавить загрузку.';
      emit('changed');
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
    title="Добавить загрузку"
    :busy="busy"
    @close="emit('close')"
  >
    <form
      class="torrent-task-form"
      @submit.prevent="submit"
    >
      <label class="torrent-field">
        <span>Torrent-файл</span>
        <input
          type="file"
          accept=".torrent"
          :disabled="busy"
          @change="selectFile"
        />
      </label>
      <p
        v-if="loading"
        role="status"
      >
        Читаем torrent-файл…
      </p>
      <template v-if="preview">
        <div class="torrent-section-heading">
          <div>
            <h3>{{ preview.name }}</h3>
            <small>
              {{ formatBytes(selectedSize) }} · {{ indices.length }} из
              {{ preview.files.length }} файлов
            </small>
          </div>
          <button
            type="button"
            class="secondary-button"
            :disabled="busy"
            @click="indices = preview.files.map((file) => file.index)"
          >
            Выбрать все
          </button>
        </div>
        <div class="torrent-file-list">
          <label
            v-for="file in preview.files"
            :key="file.index"
            class="torrent-file-option"
          >
            <input
              v-model="indices"
              type="checkbox"
              :value="file.index"
              :disabled="busy"
            />
            <span>{{ file.name }}</span>
            <small>{{ formatBytes(file.sizeBytes) }}</small>
          </label>
        </div>
      </template>
      <label class="torrent-field">
        <span>Комментарий</span>
        <textarea
          v-model="comment"
          maxlength="500"
          rows="3"
          :disabled="busy"
          placeholder="Например, название фильма или примечание"
        />
      </label>
      <label class="torrent-check-option">
        <input
          v-model="auto"
          type="checkbox"
          :disabled="busy"
        />
        <span>
          Автоматически удалить задачу после скачивания
          <small>Скачанные файлы останутся на диске.</small>
        </span>
      </label>
      <p
        v-if="error"
        class="form-message form-message--error"
        role="alert"
      >
        {{ error }}
      </p>
      <button
        class="scan-button"
        type="submit"
        :disabled="!preview || !indices.length || busy || loading"
      >
        {{ busy ? 'Добавляем…' : 'Начать загрузку' }}
      </button>
    </form>
  </SideDrawer>
</template>
