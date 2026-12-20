<script lang="ts" setup>
import type { TorrentDownload, TorrentFile } from '@reelshelf/contracts';
import { LoaderCircle, X } from 'lucide-vue-next';
import {
  formatBytes,
  formatDate,
  formatEta,
  formatProgress,
  formatSpeed,
  progressWidth,
  stateLabel,
} from '../../lib/downloadFormatting';

defineProps<{
  files: TorrentFile[];
  freeSpaceBytes: number | null;
  loading: boolean;
  torrent: TorrentDownload;
}>();
const emit = defineEmits<{
  close: [];
}>();
</script>

<template>
  <div
    class="downloads-drawer-backdrop"
    @click.self="emit('close')"
  >
    <aside
      aria-labelledby="download-details-title"
      aria-modal="true"
      class="downloads-drawer download-details-drawer"
      role="dialog"
      @keydown.esc="emit('close')"
    >
      <header class="downloads-drawer-header">
        <div>
          <span>Сведения о загрузке</span>
          <h2 id="download-details-title">{{ torrent.name }}</h2>
        </div>
        <button
          aria-label="Закрыть"
          type="button"
          @click="emit('close')"
        >
          <X :size="19" />
        </button>
      </header>
      <div class="download-details-content">
        <div class="download-details-progress">
          <strong>{{ formatProgress(torrent.progress) }}</strong>
          <span>{{ stateLabel(torrent) }}</span>
          <div class="download-progress-track">
            <span :style="{ width: progressWidth(torrent.progress) }" />
          </div>
          <small>
            {{ formatBytes(torrent.downloadedBytes) }} из
            {{ formatBytes(torrent.sizeBytes) }} · осталось
            {{ formatBytes(torrent.leftUntilDoneBytes) }}
          </small>
        </div>
        <dl class="download-details-grid">
          <div>
            <dt>Скачивание</dt>
            <dd>{{ formatSpeed(torrent.downloadSpeedBytes) }}</dd>
          </div>
          <div>
            <dt>Отдача</dt>
            <dd>{{ formatSpeed(torrent.uploadSpeedBytes) }}</dd>
          </div>
          <div>
            <dt>Передают данные</dt>
            <dd>
              {{ torrent.peersSendingToUs }} из {{ torrent.peersConnected }}
            </dd>
          </div>
          <div>
            <dt>Доступно сидов</dt>
            <dd>{{ torrent.seedsAvailable }}</dd>
          </div>
          <div>
            <dt>Осталось</dt>
            <dd>{{ formatEta(torrent.etaSeconds) }}</dd>
          </div>
          <div>
            <dt>Свободно на диске</dt>
            <dd>
              {{ freeSpaceBytes === null ? '—' : formatBytes(freeSpaceBytes) }}
            </dd>
          </div>
          <div>
            <dt>Коэффициент</dt>
            <dd>
              {{
                torrent.ratio.toLocaleString('ru-RU', {
                  maximumFractionDigits: 2,
                })
              }}
            </dd>
          </div>
          <div>
            <dt>Добавлено</dt>
            <dd>{{ formatDate(torrent.addedAt) }}</dd>
          </div>
          <div>
            <dt>Активность</dt>
            <dd>{{ formatDate(torrent.activityAt) }}</dd>
          </div>
        </dl>
        <p
          v-if="torrent.transmissionError"
          class="download-import-error"
        >
          {{ torrent.transmissionError }}
        </p>
        <section class="download-details-files">
          <h3>Файлы</h3>
          <LoaderCircle
            v-if="loading"
            class="is-spinning"
            :size="20"
          />
          <div
            v-for="file in files"
            v-else
            :key="file.index"
          >
            <span>{{ file.name }}</span>
            <strong>{{ formatProgress(file.progress) }}</strong>
          </div>
        </section>
      </div>
    </aside>
  </div>
</template>
