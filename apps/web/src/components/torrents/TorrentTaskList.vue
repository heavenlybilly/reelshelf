<script lang="ts" setup>
import type { TorrentTask } from '@reelshelf/contracts';
import {
  CheckCircle,
  FileText,
  Pause,
  Play,
  Radio,
  Trash2,
} from 'lucide-vue-next';
import type { TorrentControl } from '@/api/torrents';
import {
  formatBytes,
  formatProgress,
  formatSpeed,
} from '@/lib/downloadFormatting';
import { taskProgress, taskStatus } from '@/lib/torrentTaskFormatting';

defineProps<{
  tasks: TorrentTask[];
  pending: Set<number>;
  stale: boolean;
}>();
const emit = defineEmits<{
  control: [task: TorrentTask, action: TorrentControl];
  details: [task: TorrentTask];
  remove: [task: TorrentTask];
}>();
</script>

<template>
  <div
    class="torrent-task-list"
    aria-label="Очередь загрузок"
  >
    <article
      v-for="task in tasks"
      :key="task.id"
      class="torrent-task-row"
    >
      <div class="torrent-task-info">
        <button
          class="torrent-task-name"
          type="button"
          :disabled="pending.has(task.id)"
          @click="emit('details', task)"
        >
          {{ task.name }}
        </button>
        <span
          class="torrent-status"
          :class="{
            'torrent-status-warning':
              task.operationState !== 'active' ||
              task.technicalState === 'unknown' ||
              task.technicalState === 'error',
          }"
        >
          {{ taskStatus(task) }}
        </span>
        <small
          v-if="task.comment"
          class="torrent-task-comment"
        >
          {{ task.comment }}
        </small>
        <small v-if="task.autoRemoveAfterComplete">Автоудаление включено</small>
        <p
          v-if="task.errorMessage"
          class="torrent-task-error"
        >
          {{ task.errorMessage }}
        </p>
        <div class="torrent-progress">
          <progress
            :value="taskProgress(task.downloadedBytes, task.totalSizeBytes)"
            max="1"
            :aria-label="`Прогресс ${task.name}`"
          />
          <strong>
            {{
              formatProgress(
                taskProgress(task.downloadedBytes, task.totalSizeBytes),
              )
            }}
          </strong>
        </div>
      </div>
      <div class="torrent-task-metric">
        <small>Размер</small>
        <strong>
          {{ formatBytes(task.downloadedBytes) }} /
          {{ formatBytes(task.totalSizeBytes) }}
        </strong>
      </div>
      <div class="torrent-task-metric">
        <small>Скорость ↓ / ↑</small>
        <strong>
          {{ formatSpeed(task.downloadSpeedBytes) }} /
          {{ formatSpeed(task.uploadSpeedBytes) }}
        </strong>
      </div>
      <div class="download-queue-actions torrent-task-actions">
        <template v-if="task.operationState === 'active'">
          <button
            v-if="
              task.technicalState === 'stopped' ||
              task.technicalState === 'error' ||
              task.technicalState === 'unknown'
            "
            type="button"
            title="Запустить"
            :aria-label="`Запустить ${task.name}`"
            :disabled="pending.has(task.id) || stale"
            @click="emit('control', task, 'start')"
          >
            <Play :size="16" />
          </button>
          <button
            v-else
            type="button"
            title="Остановить"
            :aria-label="`Остановить ${task.name}`"
            :disabled="pending.has(task.id) || stale"
            @click="emit('control', task, 'stop')"
          >
            <Pause :size="16" />
          </button>
          <button
            type="button"
            title="Проверить файлы"
            :aria-label="`Проверить ${task.name}`"
            :disabled="pending.has(task.id) || stale"
            @click="emit('control', task, 'verify')"
          >
            <CheckCircle :size="16" />
          </button>
          <button
            type="button"
            title="Обновить трекеры"
            :aria-label="`Обновить трекеры ${task.name}`"
            :disabled="pending.has(task.id) || stale"
            @click="emit('control', task, 'reannounce')"
          >
            <Radio :size="16" />
          </button>
        </template>
        <button
          type="button"
          title="Подробнее"
          :aria-label="`Подробнее ${task.name}`"
          :disabled="pending.has(task.id)"
          @click="emit('details', task)"
        >
          <FileText :size="16" />
        </button>
        <button
          v-if="
            task.operationState === 'active' ||
            task.operationState === 'pending_add'
          "
          type="button"
          title="Удалить задачу"
          :aria-label="`Удалить ${task.name}`"
          :disabled="pending.has(task.id) || stale"
          class="download-remove"
          @click="emit('remove', task)"
        >
          <Trash2 :size="16" />
        </button>
      </div>
    </article>
  </div>
</template>
