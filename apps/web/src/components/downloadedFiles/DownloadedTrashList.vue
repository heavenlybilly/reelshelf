<script lang="ts" setup>
import type { DownloadedFileTrashEntry } from '@reelshelf/contracts';
import { RotateCcw, Trash2 } from 'lucide-vue-next';
import { formatBytes, formatDate } from '@/lib/downloadFormatting';
import { availabilityLabels } from '@/lib/downloadedFileFormatting';
import { completenessLabels } from '@/lib/torrentTaskFormatting';

import { batchLimit } from '@/lib/downloadedBatch';

defineProps<{
  checkedIds: number[];
  eligibleIds: number[];
  files: DownloadedFileTrashEntry[];
  stale: boolean;
}>();
const emit = defineEmits<{
  toggle: [id: number];
  operation: [file: DownloadedFileTrashEntry, operation: 'restore' | 'delete'];
}>();
</script>

<template>
  <div
    class="downloaded-list"
    aria-label="Корзина скачанных файлов"
  >
    <article
      v-for="file in files"
      :key="file.id"
      class="downloaded-row"
    >
      <div class="downloaded-info">
        <div class="downloaded-selection">
          <input
            type="checkbox"
            :aria-label="`Выбрать ${file.name}`"
            :checked="checkedIds.includes(file.id)"
            :disabled="
              stale ||
              !eligibleIds.includes(file.id) ||
              (checkedIds.length >= batchLimit && !checkedIds.includes(file.id))
            "
            @change="emit('toggle', file.id)"
          />
          <strong class="downloaded-name">{{ file.name }}</strong>
        </div>
        <small class="downloaded-path">{{ file.originalRelativePath }}</small>
        <p
          v-if="file.comment"
          class="downloaded-comment"
        >
          {{ file.comment }}
        </p>
        <div class="downloaded-badges">
          <span class="downloaded-badge">
            {{ availabilityLabels[file.availability] }}
          </span>
          <span class="downloaded-badge">
            {{ completenessLabels[file.completeness] }}
          </span>
        </div>
      </div>
      <div class="downloaded-metrics">
        <strong>{{ formatBytes(file.sizeBytes) }}</strong>
        <small>Удалён {{ formatDate(file.trashedAt) }}</small>
      </div>
      <div class="downloaded-actions">
        <button
          class="downloaded-action"
          type="button"
          :aria-label="`Восстановить ${file.name}`"
          :disabled="stale || file.availability !== 'trashed'"
          @click="emit('operation', file, 'restore')"
        >
          <RotateCcw :size="16" />
          Восстановить
        </button>
        <button
          class="downloaded-action downloaded-action-danger"
          type="button"
          :aria-label="`Удалить навсегда ${file.name}`"
          :disabled="stale || file.availability !== 'trashed'"
          @click="emit('operation', file, 'delete')"
        >
          <Trash2 :size="16" />
          Удалить
        </button>
      </div>
    </article>
  </div>
</template>
