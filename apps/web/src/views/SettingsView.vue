<script lang="ts" setup>
import { computed, ref, watch } from 'vue';
import {
  ExternalLink,
  Server,
  RefreshCw,
  FolderOpen,
  PlugZap,
} from 'lucide-vue-next';
import { useQuery } from '@tanstack/vue-query';
import { fetchHealth, fetchReadiness } from '@/api/health';
import { loadSettings, saveDownloadsPath, saveMediaPath } from '@/api/settings';
import Button from '@/components/ui/button/Button.vue';

const { data, isPending, isError, isFetching, refetch } = useQuery({
  queryKey: ['health'],
  queryFn: ({ signal }) => {
    return fetchHealth(signal);
  },
  retry: 1,
});

const readiness = useQuery({
  queryKey: ['readiness'],
  queryFn: ({ signal }) => {
    return fetchReadiness(signal);
  },
  retry: 1,
});

const settings = useQuery({
  queryFn: () => {
    return loadSettings();
  },
  queryKey: ['settings'],
});
const mediaPath = ref('');
const mediaPathError = ref('');
const mediaPathSaved = ref('');
const savingMediaPath = ref(false);
const downloadsPath = ref('');
const downloadsPathError = ref('');
const downloadsPathSaved = ref('');
const savingDownloadsPath = ref(false);

watch(
  () => settings.data.value?.mediaPath,
  (value) => {
    mediaPath.value = value ?? '';
  },
  {
    immediate: true,
  },
);

watch(
  () => settings.data.value?.downloadsPath,
  (value) => {
    downloadsPath.value = value ?? '';
  },
  {
    immediate: true,
  },
);

async function submitMediaPath(): Promise<void> {
  const revision = settings.data.value?.revision;

  if (!revision) {
    mediaPathError.value = 'Не удалось получить текущие настройки.';

    return;
  }

  savingMediaPath.value = true;
  mediaPathError.value = '';
  mediaPathSaved.value = '';

  try {
    const updated = await saveMediaPath(mediaPath.value, revision);
    mediaPath.value = updated.mediaPath ?? '';
    mediaPathSaved.value = 'Каталог сохранён и доступен приложению.';
    await Promise.all([settings.refetch(), readiness.refetch()]);
  } catch (error) {
    mediaPathError.value =
      error instanceof Error ? error.message : 'Не удалось сохранить каталог.';
  } finally {
    savingMediaPath.value = false;
  }
}

async function submitDownloadsPath(): Promise<void> {
  const revision = settings.data.value?.revision;

  if (!revision) {
    downloadsPathError.value = 'Не удалось получить текущие настройки.';

    return;
  }

  savingDownloadsPath.value = true;
  downloadsPathError.value = '';
  downloadsPathSaved.value = '';

  try {
    const updated = await saveDownloadsPath(downloadsPath.value, revision);
    downloadsPath.value = updated.downloadsPath ?? '';
    downloadsPathSaved.value =
      'Каталог загрузок сохранён и доступен приложению.';
    await settings.refetch();
  } catch (error) {
    downloadsPathError.value =
      error instanceof Error
        ? error.message
        : 'Не удалось сохранить каталог загрузок.';
  } finally {
    savingDownloadsPath.value = false;
  }
}

async function refreshStatus(): Promise<void> {
  await Promise.all([refetch(), readiness.refetch()]);
}

const mediaStatus = computed(() => {
  if (readiness.isPending.value) {
    return 'Проверяем доступность каталога…';
  }

  if (readiness.isError.value) {
    return 'Не удалось получить состояние каталога.';
  }

  return readiness.data.value?.media.message ?? 'Состояние неизвестно.';
});

const connectionStatus = computed(() => {
  if (isPending.value) {
    return 'Проверяем соединение…';
  }

  if (isError.value) {
    return 'Не удалось подключиться к серверу.';
  }

  if (data.value?.database === 'ok') {
    return 'API доступен. SQLite работает.';
  }

  return 'Состояние неизвестно.';
});

const statusLabel = computed(() => {
  if (isPending.value) {
    return 'Проверяем';
  }

  if (isError.value) {
    return 'Недоступен';
  }

  return 'Подключено';
});

const statusClasses = computed(() => {
  return {
    'status-error': isError.value,
    'status-ok': Boolean(data.value) && !isError.value && !isPending.value,
  };
});

const refreshIconClasses = computed(() => {
  return {
    'is-spinning': isFetching.value,
  };
});
</script>

<template>
  <section>
    <div class="page-heading">
      <div>
        <h1>Настройки</h1>
      </div>
    </div>
    <div class="settings-list">
      <section class="settings-group">
        <header>
          <h2>Хранилище</h2>
          <p>Где ReelShelf читает и сохраняет фильмы.</p>
        </header>
        <form
          class="settings-row settings-path-row"
          @submit.prevent="submitMediaPath"
        >
          <span class="settings-row-icon">
            <FolderOpen :size="19" />
          </span>
          <div class="settings-row-copy">
            <label for="media-path">Медиатека</label>
            <p>{{ mediaStatus }}</p>
          </div>
          <input
            id="media-path"
            v-model="mediaPath"
            autocomplete="off"
            placeholder="/mnt/storage/movies"
            required
            type="text"
          />
          <Button
            :disabled="savingMediaPath || settings.isPending.value"
            type="submit"
          >
            {{ savingMediaPath ? 'Проверяем…' : 'Сохранить' }}
          </Button>
          <p
            v-if="mediaPathError"
            class="form-message form-message--error settings-row-message"
            role="alert"
          >
            {{ mediaPathError }}
          </p>
          <p
            v-if="mediaPathSaved"
            class="form-message form-message--success settings-row-message"
          >
            {{ mediaPathSaved }}
          </p>
        </form>

        <form
          class="settings-row settings-path-row"
          @submit.prevent="submitDownloadsPath"
        >
          <span class="settings-row-icon">
            <FolderOpen :size="19" />
          </span>
          <div class="settings-row-copy">
            <label for="downloads-path">Загрузки</label>
            <p>Каталог для новых фильмов.</p>
          </div>
          <input
            id="downloads-path"
            v-model="downloadsPath"
            autocomplete="off"
            placeholder="/var/cache/reelshelf/downloads"
            required
            type="text"
          />
          <Button
            :disabled="savingDownloadsPath || settings.isPending.value"
            type="submit"
          >
            {{ savingDownloadsPath ? 'Проверяем…' : 'Сохранить' }}
          </Button>
          <p
            v-if="downloadsPathError"
            class="form-message form-message--error settings-row-message"
            role="alert"
          >
            {{ downloadsPathError }}
          </p>
          <p
            v-if="downloadsPathSaved"
            class="form-message form-message--success settings-row-message"
          >
            {{ downloadsPathSaved }}
          </p>
        </form>
      </section>

      <section class="settings-group">
        <header>
          <h2>Сервисы</h2>
          <p>Подключения, которые используются приложением.</p>
        </header>
        <div
          aria-live="polite"
          class="settings-row"
        >
          <span class="settings-row-icon">
            <Server :size="19" />
          </span>
          <div class="settings-row-copy">
            <strong>ReelShelf</strong>
            <p>{{ connectionStatus }}</p>
          </div>
          <span
            class="status-tag settings-row-status"
            :class="statusClasses"
          >
            <span />
            {{ statusLabel }}
          </span>
          <button
            aria-label="Проверить соединение"
            class="settings-refresh"
            :disabled="isFetching || readiness.isFetching.value"
            type="button"
            @click="refreshStatus"
          >
            <RefreshCw
              :class="refreshIconClasses"
              :size="16"
            />
          </button>
        </div>
        <div class="settings-row">
          <span class="settings-row-icon">
            <PlugZap :size="19" />
          </span>
          <div class="settings-row-copy">
            <strong>Transmission</strong>
            <p>Управляет загрузкой torrent-файлов.</p>
          </div>
          <span class="settings-row-note">Настраивается через .env</span>
        </div>
        <div class="settings-row">
          <span class="settings-row-icon settings-row-icon--tmdb">TM</span>
          <div class="settings-row-copy">
            <strong>TMDB</strong>
            <p>Карточки, постеры и сведения о фильмах.</p>
          </div>
          <a
            class="settings-external"
            href="https://www.themoviedb.org"
            rel="noreferrer"
            target="_blank"
          >
            Открыть
            <ExternalLink :size="14" />
          </a>
        </div>
        <p class="tmdb-note">
          This product uses the TMDB API but is not endorsed or certified by
          TMDB.
        </p>
      </section>
    </div>
  </section>
</template>
