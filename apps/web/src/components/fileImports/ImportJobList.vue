<script lang="ts" setup>
import type { FileImportJob } from '@reelshelf/contracts';
import { importPhase, importStateLabels } from '@/lib/fileImportFormatting';

defineProps<{ jobs: FileImportJob[]; error: string; historyLink?: boolean }>();
const emit = defineEmits<{ details: [id: number] }>();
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
        class="legacy-download-link"
        to="/history"
      >
        Вся история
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
      class="import-job-row"
    >
      <div class="import-job-info">
        <strong>{{ job.targetPath }}</strong>
        <small>
          {{ importStateLabels[job.state] }} · {{ importPhase(job.phase) }} ·
          Попыток: {{ job.attemptCount }}
        </small>
        <small>{{ new Date(job.createdAt).toLocaleString('ru-RU') }}</small>
        <p
          v-if="job.errorMessage"
          class="downloaded-warning"
        >
          {{ job.errorMessage }}
        </p>
        <div class="torrent-progress">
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
        class="import-secondary"
        :aria-label="`Подробнее об импорте ${job.id}`"
        @click="emit('details', job.id)"
      >
        Подробнее
      </button>
    </article>
  </section>
</template>
