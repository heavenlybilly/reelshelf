<script lang="ts" setup>
import type { DownloadScan } from '@reelshelf/contracts';
import { LoaderCircle } from 'lucide-vue-next';
import { formatDate } from '@/lib/downloadFormatting';

defineProps<{ scan: DownloadScan }>();
const labels: Record<DownloadScan['status'], string> = {
  running: 'Сканирование выполняется',
  completed: 'Сканирование завершено',
  completed_with_errors: 'Сканирование завершено с ошибками',
  failed: 'Сканирование не удалось',
};
</script>

<template>
  <div
    class="download-scan-status"
    role="status"
  >
    <div>
      <LoaderCircle
        v-if="scan.status === 'running'"
        class="is-spinning"
        :size="16"
      />
      <strong>{{ labels[scan.status] }}</strong>
      <small>{{ formatDate(scan.completedAt || scan.startedAt) }}</small>
    </div>
    <p v-if="scan.status !== 'running'">
      Обнаружено {{ scan.discoveredFiles }} · добавлено {{ scan.addedFiles }} ·
      изменено {{ scan.changedFiles }} · отсутствуют {{ scan.missingFiles }}
    </p>
    <p
      v-if="scan.errorMessage"
      class="download-scan-error"
    >
      {{ scan.errorMessage }}
    </p>
    <details v-if="scan.errorCount">
      <summary>Ошибки: {{ scan.errorCount }}</summary>
      <ul>
        <li
          v-for="(error, index) in scan.errors"
          :key="index"
        >
          {{ error.relativePath }} — {{ error.message }}
        </li>
      </ul>
    </details>
  </div>
</template>
