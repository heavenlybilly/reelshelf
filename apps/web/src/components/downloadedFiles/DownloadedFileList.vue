<script lang="ts" setup>
import type { DownloadedFile, FileImportJob } from '@reelshelf/contracts';
import { FolderInput, Pencil, Trash2 } from 'lucide-vue-next';
import { formatBytes, formatDate } from '@/lib/downloadFormatting';
import { completenessLabels } from '@/lib/torrentTaskFormatting';
import {
  availabilityLabels,
  blockingReason,
  canImportDownloaded,
  canRenameDownloaded,
  canTrashDownloaded,
  usageLabels,
} from '@/lib/downloadedFileFormatting';

import { batchLimit } from '@/lib/downloadedBatch';

defineProps<{
  checkedIds: number[];
  eligibleIds: number[];
  files: DownloadedFile[];
  stale: boolean;
  imports: Map<number, FileImportJob>;
}>();
const emit = defineEmits<{
  toggle: [id: number];
  operation: [file: DownloadedFile, operation: 'rename' | 'trash'];
  import: [file: DownloadedFile];
  importDetails: [id: number];
}>();
</script>

<template>
  <div
    class="downloaded-list"
    aria-label="Скачанные файлы"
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
        <small
          v-if="file.relativePath !== file.name"
          class="downloaded-path"
        >
          {{ file.relativePath }}
        </small>
        <p
          v-if="file.comment"
          class="downloaded-comment"
        >
          {{ file.comment }}
        </p>
        <div class="downloaded-badges">
          <span
            :class="[
              'downloaded-badge',
              file.availability !== 'present' || file.usage !== 'free'
                ? 'downloaded-badge-warning'
                : 'downloaded-badge-free',
            ]"
          >
            {{
              availabilityLabels[file.availability] || usageLabels[file.usage]
            }}
          </span>
          <span class="downloaded-badge">
            {{ completenessLabels[file.completeness] }}
          </span>
        </div>
        <div
          v-if="file.linkedTorrents.length"
          class="downloaded-links"
        >
          <span>Задачи</span>
          <template
            v-for="(link, index) in file.linkedTorrents"
            :key="`${link.infoHash}-${link.fileIndex}-${index}`"
          >
            <RouterLink
              v-if="link.taskId !== null"
              :to="{ path: '/downloads', query: { task: String(link.taskId) } }"
              class="legacy-download-link"
            >
              {{ link.taskName || `Загрузка №${link.taskId}` }}
            </RouterLink>
            <span v-else>
              {{ link.taskName || link.infoHash.slice(0, 12) }}
            </span>
          </template>
        </div>
        <details
          v-if="file.blockingReasons.length"
          class="downloaded-blockers"
        >
          <summary>Ограничения</summary>
          <ul>
            <li
              v-for="reason in [
                ...new Set(file.blockingReasons.map(blockingReason)),
              ]"
              :key="reason"
            >
              {{ reason }}
            </li>
          </ul>
        </details>
      </div>
      <div class="downloaded-metrics">
        <strong>{{ formatBytes(file.sizeBytes) }}</strong>
        <small>{{ formatDate(file.modifiedAt) }}</small>
      </div>
      <div class="downloaded-actions">
        <button
          v-if="imports.has(file.id)"
          type="button"
          class="downloaded-action"
          @click="emit('importDetails', imports.get(file.id)!.id)"
        >
          Импорт {{ imports.get(file.id)?.progressPercent }}%
        </button>
        <button
          v-else-if="file.fileType === 'video'"
          class="downloaded-action downloaded-action-import"
          type="button"
          :aria-label="`Импортировать ${file.name}`"
          :disabled="stale || !canImportDownloaded(file)"
          @click="emit('import', file)"
        >
          <FolderInput :size="16" />
          Импорт
        </button>

        <button
          class="downloaded-action"
          type="button"
          title="Переименовать"
          :aria-label="`Переименовать ${file.name}`"
          :disabled="
            stale || imports.has(file.id) || !canRenameDownloaded(file)
          "
          @click="emit('operation', file, 'rename')"
        >
          <Pencil :size="16" />
          Переименовать
        </button>
        <button
          class="downloaded-action"
          type="button"
          title="В корзину"
          :aria-label="`В корзину ${file.name}`"
          :disabled="stale || imports.has(file.id) || !canTrashDownloaded(file)"
          @click="emit('operation', file, 'trash')"
        >
          <Trash2 :size="16" />
          В корзину
        </button>
      </div>
    </article>
  </div>
</template>
