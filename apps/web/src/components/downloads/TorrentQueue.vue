<script lang="ts" setup>
import type { TorrentDownload } from '@reelshelf/contracts';
import {
  BadgeCheck,
  Download,
  Ellipsis,
  LoaderCircle,
  Pause,
  Play,
  Plus,
  Radio,
  RefreshCw,
  Trash2,
  WifiOff,
} from 'lucide-vue-next';
import type {
  DownloadsConnection,
  TorrentAction,
} from '../../lib/downloadTypes';
import {
  formatBytes,
  formatEta,
  formatProgress,
  formatRetry,
  formatSpeed,
  isStopped,
  progressWidth,
  stateLabel,
} from '../../lib/downloadFormatting';

defineProps<{
  actionMenuHash: string | null;
  connection: DownloadsConnection;
  connectionLabel: string;
  loading: boolean;
  pendingHash: string | null;
  queueError: string;
  torrents: TorrentDownload[];
}>();
const emit = defineEmits<{
  action: [torrent: TorrentDownload, action: TorrentAction];
  add: [];
  openDetails: [torrent: TorrentDownload];
  toggleMenu: [hash: string];
}>();
</script>

<template>
  <div class="downloads-queue-heading">
    <div>
      <h2>Очередь</h2>
      <p v-if="!queueError && connection.status === 'connected'">
        <span class="queue-live-dot" />
        Данные обновляются каждые две секунды
      </p>
    </div>
    <div
      v-if="
        torrents.length || (!queueError && connection.status === 'connected')
      "
      class="downloads-queue-summary"
    >
      <small v-if="connection.freeSpaceBytes !== null">
        {{ formatBytes(connection.freeSpaceBytes) }} свободно
      </small>
      <span>{{ torrents.length }}</span>
    </div>
  </div>

  <p
    v-if="
      torrents.length > 0 && (queueError || connection.status === 'unavailable')
    "
    class="form-message form-message--error"
    role="status"
  >
    {{
      queueError
        ? `${queueError} Показано последнее полученное состояние.`
        : connection.message
    }}
  </p>

  <div
    v-if="loading && torrents.length === 0"
    class="empty-state download-empty"
  >
    <LoaderCircle
      class="is-spinning"
      :size="30"
    />
    <h3>Получаем состояние Transmission</h3>
  </div>

  <div
    v-else-if="
      torrents.length === 0 && (queueError || connection.status !== 'connected')
    "
    class="empty-state download-empty"
  >
    <div class="empty-icon">
      <WifiOff :size="28" />
    </div>
    <h3>{{ connectionLabel }}</h3>
    <p>{{ queueError || connection.message }}</p>
  </div>

  <div
    v-else-if="torrents.length === 0"
    class="empty-state download-empty"
  >
    <div class="empty-icon">
      <Download :size="28" />
    </div>
    <h3>Очередь пуста</h3>
    <p>Новые фильмы появятся здесь после добавления.</p>
    <button
      class="secondary-button"
      type="button"
      @click="emit('add')"
    >
      <Plus :size="16" />
      Добавить фильм
    </button>
  </div>

  <div
    v-else
    aria-label="Очередь загрузок"
    class="download-queue"
    role="table"
  >
    <div
      class="download-queue-header"
      role="row"
    >
      <span role="columnheader">Фильм</span>
      <span role="columnheader">Размер</span>
      <span role="columnheader">Скорость</span>
      <span role="columnheader">Источники</span>
      <span role="columnheader">Осталось</span>
      <span
        class="sr-only"
        role="columnheader"
      >
        Действия
      </span>
    </div>
    <div
      v-for="torrent in torrents"
      :key="torrent.hash"
      class="download-queue-row"
      :class="{
        'has-open-menu': actionMenuHash === torrent.hash,
        'is-pending': pendingHash === torrent.hash,
      }"
      role="row"
      tabindex="0"
      @click="emit('openDetails', torrent)"
      @keydown.enter="emit('openDetails', torrent)"
    >
      <div
        class="download-queue-movie"
        role="cell"
      >
        <div class="download-queue-title">
          <strong>{{ torrent.name }}</strong>
          <span
            :class="{
              'is-warning':
                torrent.importStatus !== 'ready' &&
                torrent.isStalled &&
                torrent.peersSendingToUs === 0,
              'is-error': Boolean(torrent.transmissionError),
            }"
          >
            {{ stateLabel(torrent) }}
          </span>
        </div>
        <div class="download-queue-progress">
          <div
            aria-hidden="true"
            class="download-progress-track"
          >
            <span :style="{ width: progressWidth(torrent.progress) }" />
          </div>
          <b>{{ formatProgress(torrent.progress) }}</b>
        </div>
        <p
          v-if="torrent.importError"
          class="download-import-error"
        >
          {{ torrent.importError }}
          <span v-if="torrent.nextImportAttemptAt">
            Повтор в {{ formatRetry(torrent.nextImportAttemptAt) }}.
          </span>
        </p>
      </div>
      <div
        class="download-queue-metric"
        role="cell"
        data-label="Размер"
      >
        <strong>{{ formatBytes(torrent.downloadedBytes) }}</strong>
        <span>из {{ formatBytes(torrent.sizeBytes) }}</span>
      </div>
      <div
        class="download-queue-metric"
        role="cell"
        data-label="Скорость"
      >
        <strong>↓ {{ formatSpeed(torrent.downloadSpeedBytes) }}</strong>
        <span v-if="torrent.uploadSpeedBytes">
          ↑ {{ formatSpeed(torrent.uploadSpeedBytes) }}
        </span>
      </div>
      <div
        class="download-queue-metric"
        role="cell"
        data-label="Источники"
      >
        <strong>
          {{ torrent.peersSendingToUs }} / {{ torrent.seedsAvailable }}
        </strong>
        <span>передают / сиды</span>
      </div>
      <div
        class="download-queue-metric"
        role="cell"
        data-label="Осталось"
      >
        <strong>{{ formatEta(torrent.etaSeconds) }}</strong>
      </div>
      <div
        class="download-queue-actions"
        role="cell"
        @click.stop
      >
        <button
          :disabled="pendingHash === torrent.hash"
          aria-label="Действия с загрузкой"
          title="Действия"
          type="button"
          @click="emit('toggleMenu', torrent.hash)"
        >
          <LoaderCircle
            v-if="pendingHash === torrent.hash"
            class="is-spinning"
            :size="16"
          />
          <Ellipsis
            v-else
            :size="17"
          />
        </button>
        <div
          v-if="actionMenuHash === torrent.hash"
          class="download-action-menu"
        >
          <button
            v-if="torrent.importStatus === 'orphaned'"
            type="button"
            @click="emit('action', torrent, 'recover-orphan')"
          >
            <RefreshCw :size="15" />
            Восстановить связь
          </button>
          <button
            v-if="torrent.importStatus === 'orphaned'"
            class="download-remove"
            type="button"
            @click="emit('action', torrent, 'delete-orphan')"
          >
            <Trash2 :size="15" />
            Удалить задачу и данные
          </button>
          <button
            v-if="torrent.state === 'missing'"
            class="download-remove"
            type="button"
            @click="emit('action', torrent, 'dismiss-missing')"
          >
            <Trash2 :size="15" />
            Удалить неактуальную запись
          </button>
          <button
            v-if="
              torrent.importStatus === 'ready' ||
              torrent.importStatus === 'seeding' ||
              torrent.importStatus === 'seeding_library'
            "
            type="button"
            @click="emit('action', torrent, 'finish')"
          >
            <Download :size="15" />
            {{
              torrent.importStatus === 'seeding_library'
                ? 'Завершить раздачу'
                : 'Перенести в медиатеку и завершить'
            }}
          </button>
          <button
            v-if="torrent.importStatus === 'ready'"
            type="button"
            @click="emit('action', torrent, 'keep-seeding')"
          >
            <Radio :size="15" />
            Оставить на раздаче
          </button>
          <button
            v-if="
              torrent.importStatus === 'ready' ||
              torrent.importStatus === 'seeding'
            "
            type="button"
            @click="emit('action', torrent, 'move-and-seed')"
          >
            <Download :size="15" />
            Перенести и продолжить раздачу
          </button>
          <button
            v-if="isStopped(torrent)"
            type="button"
            @click="emit('action', torrent, 'start')"
          >
            <Play :size="15" />
            Продолжить
          </button>
          <button
            v-else
            type="button"
            @click="emit('action', torrent, 'stop')"
          >
            <Pause :size="15" />
            Остановить
          </button>
          <button
            type="button"
            @click="emit('action', torrent, 'verify')"
          >
            <BadgeCheck :size="15" />
            Проверить данные
          </button>
          <button
            type="button"
            @click="emit('action', torrent, 'reannounce')"
          >
            <Radio :size="15" />
            Обновить трекеры
          </button>
          <button
            v-if="torrent.importStatus === 'error'"
            type="button"
            @click="emit('action', torrent, 'retry-import')"
          >
            <RefreshCw :size="15" />
            Повторить импорт
          </button>
          <button
            v-if="
              torrent.importStatus !== 'seeding_library' &&
              torrent.importStatus !== 'completed' &&
              torrent.importStatus !== 'importing' &&
              torrent.importAttemptCount === 0
            "
            class="download-remove"
            type="button"
            @click="emit('action', torrent, 'delete-download')"
          >
            <Trash2 :size="15" />
            Удалить загрузку и данные
          </button>
          <button
            v-if="torrent.importStatus === null"
            class="download-remove"
            type="button"
            @click="emit('action', torrent, 'remove')"
          >
            <Trash2 :size="15" />
            Убрать задачу
          </button>
        </div>
      </div>
    </div>
  </div>
</template>
