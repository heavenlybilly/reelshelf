<script lang="ts" setup>
import type { FileImportJob } from '@reelshelf/contracts';
import {
  AlertTriangle,
  ArrowUpRight,
  ChevronRight,
  CircleCheck,
  CircleX,
  Clock3,
  LoaderCircle,
} from 'lucide-vue-next';
import { importPhase, importStateLabels } from '@/lib/fileImportFormatting';

defineProps<{ jobs: FileImportJob[]; error: string; historyLink?: boolean }>();
const emit = defineEmits<{ details: [id: number] }>();

const statusIcons = {
  queued: Clock3,
  running: LoaderCircle,
  completed: CircleCheck,
  error: CircleX,
  partial: AlertTriangle,
  recovery_required: AlertTriangle,
  cancelled: CircleX,
};

function fileName(path: string): string {
  return path.slice(path.lastIndexOf('/') + 1);
}
</script>
<template>
  <section
    v-if="jobs.length || error"
    class="import-jobs"
    aria-label="Импорт в медиатеку"
  >
    <div class="import-jobs-heading">
      <h2>Импорт в медиатеку</h2>
      <RouterLink
        v-if="historyLink"
        class="import-history-link"
        to="/history"
      >
        Вся история
        <ArrowUpRight
          :size="14"
          aria-hidden="true"
        />
      </RouterLink>
    </div>
    <p
      v-if="error"
      class="form-message form-message--error"
      role="alert"
    >
      {{ error }}
    </p>
    <article
      v-for="job in jobs"
      :key="job.id"
      class="import-job-card"
      :data-state="job.state"
    >
      <span
        class="import-job-icon"
        aria-hidden="true"
      >
        <component
          :is="statusIcons[job.state]"
          :size="19"
        />
      </span>
      <div class="import-job-body">
        <div class="import-job-title">
          <strong :title="job.targetPath">
            {{ fileName(job.targetPath) }}
          </strong>
          <span class="import-job-status">
            {{ importStateLabels[job.state] }}
          </span>
        </div>
        <div class="import-job-meta">
          <span>{{ importPhase(job.phase) }}</span>
          <span>Попыток: {{ job.attemptCount }}</span>
          <time :datetime="new Date(job.createdAt).toISOString()">
            {{ new Date(job.createdAt).toLocaleString('ru-RU') }}
          </time>
          <span
            v-if="job.state === 'completed'"
            class="import-job-complete"
          >
            {{ job.progressPercent }}%
          </span>
        </div>
        <p
          v-if="job.errorMessage"
          class="import-job-error"
        >
          {{ job.errorMessage }}
        </p>
        <div
          v-if="job.state !== 'completed'"
          class="torrent-progress import-job-progress"
        >
          <progress
            :value="job.progressPercent"
            max="100"
            :aria-label="`Прогресс импорта ${job.id}`"
          />
          <strong>{{ job.progressPercent }}%</strong>
        </div>
      </div>
      <button
        type="button"
        class="import-job-details"
        :aria-label="`Подробнее об импорте ${job.id}`"
        title="Подробнее"
        @click="emit('details', job.id)"
      >
        <span>Подробнее</span>
        <ChevronRight
          :size="17"
          aria-hidden="true"
        />
      </button>
    </article>
  </section>
</template>
