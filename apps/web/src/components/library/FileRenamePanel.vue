<script lang="ts" setup>
import type { FileRenamePreview } from '@reelshelf/contracts';
import { FolderPen, LoaderCircle, Trash2 } from 'lucide-vue-next';

defineProps<{
  operationRunning: boolean;
  preview: FileRenamePreview | null;
}>();
const emit = defineEmits<{
  apply: [];
  moveToTrash: [];
  preview: [];
}>();
</script>

<template>
  <section class="file-operations">
    <div class="file-operations-heading">
      <FolderPen :size="17" />
      <div>
        <h3>Организация файла</h3>
        <p>Привести каталог и файл к каноническому имени карточки.</p>
      </div>
    </div>

    <button
      class="rename-preview-button"
      :disabled="operationRunning"
      type="button"
      @click="emit('preview')"
    >
      <FolderPen :size="16" />
      Предпросмотр имени
    </button>

    <div
      v-if="preview"
      class="rename-preview"
    >
      <div>
        <span>Сейчас</span>
        <code>{{ preview.currentPath }}</code>
      </div>
      <div>
        <span>После переименования</span>
        <code>{{ preview.targetPath }}</code>
      </div>
      <p
        v-if="preview.conflict"
        class="rename-conflict"
      >
        Итоговый путь уже занят. Переименование заблокировано.
      </p>
      <button
        class="rename-apply-button"
        :disabled="operationRunning || preview.conflict"
        type="button"
        @click="emit('apply')"
      >
        <LoaderCircle
          v-if="operationRunning"
          class="is-spinning"
          :size="16"
        />
        <FolderPen
          v-else
          :size="16"
        />
        Переименовать файл
      </button>
    </div>

    <div class="file-danger-zone">
      <div>
        <strong>Переместить в корзину</strong>
        <span>Файл можно будет восстановить до окончательного удаления.</span>
      </div>
      <button
        :disabled="operationRunning"
        type="button"
        @click="emit('moveToTrash')"
      >
        <Trash2 :size="15" />
        В корзину
      </button>
    </div>
  </section>
</template>
