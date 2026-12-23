<script lang="ts" setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import type {
  TorrentRemoval,
  TorrentRemovalPreview,
  TorrentTask,
  TorrentTaskFile,
} from '@reelshelf/contracts';
import {
  editTorrentTask,
  loadTaskFiles,
  previewTorrentRemoval,
  removeTorrentTask,
} from '@/api/torrents';
import { usePolling } from '@/composables/usePolling';
import { formatBytes, formatProgress } from '@/lib/downloadFormatting';
import {
  completenessLabels,
  taskProgress,
  taskStatus,
} from '@/lib/torrentTaskFormatting';
import SideDrawer from '@/components/ui/SideDrawer.vue';

const props = defineProps<{
  task: TorrentTask;
  initialMode: 'details' | 'remove';
}>();
const emit = defineEmits<{
  close: [];
  changed: [];
  removed: [];
}>();
const panel = ref(props.initialMode);
const comment = ref(props.task.comment);
const auto = ref(props.task.autoRemoveAfterComplete);
const revision = ref(props.task.revision);
const files = ref<TorrentTaskFile[]>([]);
const filesLoading = ref(true);
const filesError = ref('');
const busy = ref(false);
const error = ref('');
const notice = ref('');
const mode = ref<TorrentRemoval['mode'] | null>(null);
const removalRevision = ref<number | null>(null);
const removalPreview = ref<TorrentRemovalPreview | null>(null);
const previewLoading = ref(false);
let filesRequest: AbortController | undefined;
let previewRequest: AbortController | undefined;
let disposed = false;
const canRemove = computed(() =>
  ['active', 'pending_add'].includes(props.task.operationState),
);
const editStale = computed(() => revision.value !== props.task.revision);
const canConfirmRemoval = computed(
  () =>
    canRemove.value &&
    !busy.value &&
    !previewLoading.value &&
    removalRevision.value === props.task.revision &&
    (mode.value === 'keep_files' ||
      (mode.value === 'delete_files' && removalPreview.value !== null)),
);

function resetEdit(): void {
  revision.value = props.task.revision;
  comment.value = props.task.comment;
  auto.value = props.task.autoRemoveAfterComplete;
  error.value = '';
  notice.value = '';
}

async function save(): Promise<void> {
  if (busy.value || editStale.value || props.task.operationState !== 'active') {
    return;
  }
  busy.value = true;
  error.value = '';
  notice.value = '';

  try {
    const result = await editTorrentTask(
      props.task.id,
      revision.value,
      comment.value,
      auto.value,
    );

    if (disposed) {
      return;
    }
    revision.value = result.revision;
    comment.value = result.comment;
    auto.value = result.autoRemoveAfterComplete;
    notice.value = 'Настройки загрузки сохранены.';
    emit('changed');
  } catch (reason) {
    if (!disposed) {
      error.value =
        reason instanceof Error
          ? reason.message
          : 'Не удалось сохранить загрузку.';
      emit('changed');
    }
  } finally {
    busy.value = false;
  }
}

function showDetails(): void {
  previewRequest?.abort();
  previewRequest = undefined;
  mode.value = null;
  removalRevision.value = null;
  removalPreview.value = null;
  previewLoading.value = false;
  error.value = '';
  panel.value = 'details';
  void refreshFiles();
}

async function chooseRemoval(choice: TorrentRemoval['mode']): Promise<void> {
  if (busy.value || !canRemove.value) {
    return;
  }
  previewRequest?.abort();
  mode.value = choice;
  removalRevision.value = props.task.revision;
  removalPreview.value = null;
  error.value = '';
  previewLoading.value = false;

  if (choice === 'keep_files') {
    return;
  }
  const current = new AbortController();
  previewRequest = current;
  previewLoading.value = true;

  try {
    const result = await previewTorrentRemoval(props.task.id, current.signal);

    if (
      previewRequest !== current ||
      disposed ||
      mode.value !== 'delete_files'
    ) {
      return;
    }
    removalRevision.value = result.revision;
    removalPreview.value = result;

    if (result.revision !== props.task.revision) {
      emit('changed');
    }
  } catch (reason) {
    if (
      previewRequest === current &&
      !disposed &&
      mode.value === 'delete_files'
    ) {
      error.value =
        reason instanceof Error
          ? reason.message
          : 'Не удалось проверить удаляемые файлы.';
    }
  } finally {
    if (previewRequest === current && !disposed) {
      previewLoading.value = false;
    }
  }
}

async function confirmRemoval(): Promise<void> {
  if (
    !canConfirmRemoval.value ||
    mode.value === null ||
    removalRevision.value === null
  ) {
    return;
  }
  const confirmation: TorrentRemoval = {
    mode: mode.value,
    revision: removalRevision.value,
  };

  if (mode.value === 'delete_files' && removalPreview.value) {
    confirmation.token = removalPreview.value.token;
  }
  busy.value = true;
  error.value = '';

  try {
    await removeTorrentTask(props.task.id, confirmation);

    if (!disposed) {
      emit('removed');
    }
  } catch (reason) {
    if (!disposed) {
      error.value =
        reason instanceof Error
          ? reason.message
          : 'Не удалось удалить загрузку.';
      removalPreview.value = null;
      removalRevision.value = null;
      emit('changed');
    }
  } finally {
    busy.value = false;
  }
}

async function refreshFiles(): Promise<void> {
  if (filesRequest || panel.value !== 'details' || disposed) {
    return;
  }
  const current = new AbortController();
  filesRequest = current;

  try {
    const result = await loadTaskFiles(props.task.id, current.signal);

    if (!disposed) {
      files.value = result;
      filesError.value = '';
    }
  } catch (reason) {
    if (!disposed) {
      filesError.value =
        reason instanceof Error
          ? reason.message
          : 'Не удалось прочитать список файлов.';
    }
  } finally {
    if (!disposed) {
      filesLoading.value = false;
      filesRequest = undefined;
    }
  }
}
const polling = usePolling(refreshFiles, 3000);
onMounted(() => {
  if (panel.value === 'details') {
    void refreshFiles();
  }
  polling.start();
});
onBeforeUnmount(() => {
  disposed = true;
  filesRequest?.abort();
  previewRequest?.abort();
});
</script>

<template>
  <SideDrawer
    :title="panel === 'details' ? task.name : 'Удаление загрузки'"
    :busy="busy"
    @close="emit('close')"
  >
    <template v-if="panel === 'details'">
      <div class="torrent-section-heading">
        <h3>{{ taskStatus(task) }}</h3>
        <button
          v-if="canRemove"
          type="button"
          class="secondary-button"
          :disabled="busy"
          @click="panel = 'remove'"
        >
          Удалить задачу
        </button>
      </div>
      <p
        v-if="task.errorMessage"
        class="form-message form-message--error"
        role="status"
      >
        {{ task.errorMessage }}
      </p>
      <form
        class="torrent-task-form"
        @submit.prevent="save"
      >
        <label class="torrent-field">
          <span>Комментарий</span>
          <textarea
            v-model="comment"
            rows="3"
            maxlength="500"
            :disabled="busy || task.operationState !== 'active'"
          />
        </label>
        <label class="torrent-check-option">
          <input
            v-model="auto"
            type="checkbox"
            :disabled="busy || task.operationState !== 'active'"
          />
          <span>
            Автоматически удалить задачу после скачивания
            <small>Скачанные файлы останутся на диске.</small>
          </span>
        </label>
        <p
          v-if="editStale"
          role="status"
        >
          Задача изменилась. Обновите значения перед сохранением.
        </p>
        <button
          v-if="editStale"
          type="button"
          class="secondary-button"
          :disabled="busy"
          @click="resetEdit"
        >
          Обновить значения
        </button>
        <button
          v-else-if="task.operationState === 'active'"
          type="submit"
          class="scan-button"
          :disabled="busy"
        >
          {{ busy ? 'Сохраняем…' : 'Сохранить' }}
        </button>
        <p
          v-if="notice"
          role="status"
        >
          {{ notice }}
        </p>
      </form>
      <h3>Файлы задачи</h3>
      <p
        v-if="filesLoading"
        role="status"
      >
        Получаем список файлов…
      </p>
      <p
        v-else-if="filesError"
        class="form-message form-message--error"
        role="alert"
      >
        {{ filesError }}
      </p>
      <div
        v-else
        class="torrent-file-list"
      >
        <article
          v-for="file in files"
          :key="file.index"
          class="torrent-task-file"
        >
          <strong>{{ file.relativePath }}</strong>
          <small>
            {{ formatBytes(file.sizeBytes) }} ·
            {{
              file.wanted ? completenessLabels[file.completeness] : 'Не выбран'
            }}
            ·
            {{
              formatProgress(taskProgress(file.downloadedBytes, file.sizeBytes))
            }}
          </small>
        </article>
        <p v-if="!files.length">Нет сведений о файлах задачи.</p>
      </div>
    </template>
    <template v-else>
      <h3>{{ task.name }}</h3>
      <p class="torrent-status">{{ taskStatus(task) }}</p>
      <template v-if="canRemove">
        <fieldset
          class="torrent-removal-options"
          :disabled="busy"
        >
          <legend>Действие</legend>
          <label class="torrent-check-option">
            <input
              type="radio"
              name="torrent-removal"
              :checked="mode === 'keep_files'"
              @change="chooseRemoval('keep_files')"
            />
            <span>
              Удалить задачу, сохранить файлы
              <small>Файлы останутся в каталоге загрузок.</small>
            </span>
          </label>
          <label class="torrent-check-option">
            <input
              type="radio"
              name="torrent-removal"
              :checked="mode === 'delete_files'"
              @change="chooseRemoval('delete_files')"
            />
            <span>
              Удалить задачу и файлы
              <small>Удаление данных с диска необратимо.</small>
            </span>
          </label>
        </fieldset>
        <p
          v-if="previewLoading"
          role="status"
        >
          Проверяем файлы на диске…
        </p>
        <div
          v-if="removalPreview"
          class="torrent-file-list"
          aria-label="Файлы для удаления"
        >
          <article
            v-for="file in removalPreview.files"
            :key="file.relativePath"
            class="torrent-task-file"
          >
            <strong>{{ file.relativePath }}</strong>
            <small>{{ formatBytes(file.sizeBytes) }}</small>
          </article>
          <p v-if="!removalPreview.files.length">
            На диске нет файлов этой задачи.
          </p>
        </div>
        <template
          v-if="
            mode !== null &&
            !previewLoading &&
            removalRevision !== task.revision
          "
        >
          <p role="status">Подтверждение устарело. Повторите проверку.</p>
          <button
            type="button"
            class="secondary-button"
            :disabled="busy"
            @click="chooseRemoval(mode)"
          >
            Повторить проверку
          </button>
        </template>
        <button
          v-else-if="
            mode === 'delete_files' && !previewLoading && !removalPreview
          "
          type="button"
          class="secondary-button"
          @click="chooseRemoval('delete_files')"
        >
          Повторить проверку
        </button>
        <button
          type="button"
          :class="
            mode === 'delete_files' ? 'torrent-danger-button' : 'scan-button'
          "
          :disabled="!canConfirmRemoval"
          @click="confirmRemoval"
        >
          {{
            busy
              ? 'Удаляем…'
              : mode === 'delete_files'
                ? 'Подтвердить удаление файлов'
                : 'Подтвердить удаление задачи'
          }}
        </button>
      </template>
      <p v-else>
        Задача недоступна для нового удаления. Проверьте её состояние в списке
        загрузок.
      </p>
      <button
        type="button"
        class="secondary-button"
        :disabled="busy"
        @click="showDetails"
      >
        К сведениям о загрузке
      </button>
    </template>
    <p
      v-if="error"
      class="form-message form-message--error"
      role="alert"
    >
      {{ error }}
    </p>
  </SideDrawer>
</template>
