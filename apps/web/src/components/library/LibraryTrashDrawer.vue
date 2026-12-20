<script lang="ts" setup>
import type { TrashState } from '@reelshelf/contracts';
import { CheckCircle2, RotateCcw, Trash2, X } from 'lucide-vue-next';
import { formatDate, formatSize } from '../../lib/libraryFormat';

defineProps<{
  operationRunning: boolean;
  selectedIds: Set<number>;
  selectedCount: number;
  trash: TrashState;
}>();
const emit = defineEmits<{
  close: [];
  delete: [fileId: number, displayName: string];
  deleteSelected: [];
  restore: [fileId: number];
  toggleAll: [];
  toggleSelection: [fileId: number];
}>();
</script>

<template>
  <div
    class="details-backdrop"
    @click.self="emit('close')"
  >
    <aside
      aria-label="Корзина ReelShelf"
      class="file-details trash-drawer"
    >
      <div class="file-details-heading">
        <div>
          <span>БЕЗОПАСНОЕ УДАЛЕНИЕ</span>
          <h2>Корзина</h2>
        </div>
        <button
          aria-label="Закрыть корзину"
          type="button"
          @click="emit('close')"
        >
          <X :size="19" />
        </button>
      </div>

      <div
        v-if="trash.files.length === 0"
        class="trash-empty"
      >
        <Trash2 :size="26" />
        <strong>Корзина пуста</strong>
        <p>Удалённые из библиотеки фильмы появятся здесь.</p>
      </div>

      <div
        v-else
        class="trash-list"
      >
        <div class="trash-bulk-bar">
          <button
            type="button"
            @click="emit('toggleAll')"
          >
            {{
              selectedCount === trash.files.length
                ? 'Снять выбор'
                : 'Выбрать всё'
            }}
          </button>
          <span>Выбрано: {{ selectedCount }}</span>
          <button
            class="trash-delete-button"
            :disabled="selectedCount === 0 || operationRunning"
            type="button"
            @click="emit('deleteSelected')"
          >
            <Trash2 :size="15" />
            Удалить выбранные
          </button>
        </div>
        <article
          v-for="file in trash.files"
          :key="file.id"
          :class="{ 'is-selected': selectedIds.has(file.id) }"
        >
          <button
            :aria-label="`Выбрать ${file.displayName}`"
            class="trash-select-toggle"
            type="button"
            @click="emit('toggleSelection', file.id)"
          >
            <CheckCircle2 :size="17" />
          </button>
          <div>
            <strong>{{ file.displayName }}</strong>
            <span>{{ file.originalRelativePath }}</span>
            <small>
              {{ formatSize(file.sizeBytes) }} ·
              {{ formatDate(file.trashedAt) }}
            </small>
          </div>
          <div class="trash-actions">
            <button
              :disabled="operationRunning"
              type="button"
              @click="emit('restore', file.id)"
            >
              <RotateCcw :size="15" />
              Восстановить
            </button>
            <button
              class="trash-delete-button"
              :disabled="operationRunning"
              type="button"
              @click="emit('delete', file.id, file.displayName)"
            >
              <Trash2 :size="15" />
              Удалить
            </button>
          </div>
        </article>
      </div>
    </aside>
  </div>
</template>
