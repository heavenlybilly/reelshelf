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
import { loadSettings, saveMediaPath } from '@/api/settings';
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

watch(
  () => settings.data.value?.mediaPath,
  (value) => {
    mediaPath.value = value ?? '';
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
        <p class="eyebrow">ПОД КАПОТОМ</p>
        <h1>Настройки</h1>
        <p class="page-description">
          Ваш сервер и подключения — всё в одном месте.
        </p>
      </div>
    </div>
    <div class="section-heading">
      <h2>Система</h2>
      <span>Состояние подключения</span>
    </div>
    <div
      aria-live="polite"
      class="settings-panel"
    >
      <div class="settings-icon">
        <Server :size="24" />
      </div>
      <div class="settings-copy">
        <h2>Сервер и база данных</h2>
        <p>{{ connectionStatus }}</p>
        <span
          class="status-tag"
          :class="statusClasses"
        >
          <span />
          {{ statusLabel }}
        </span>
      </div>
      <Button
        :disabled="isFetching || readiness.isFetching.value"
        @click="refreshStatus"
      >
        <RefreshCw
          :class="refreshIconClasses"
          :size="16"
        />
        Проверить соединение
      </Button>
    </div>
    <div class="section-heading settings-section">
      <h2>Подключения</h2>
      <span>Следующий этап</span>
    </div>
    <div class="connection-grid">
      <article class="connection-card media-path-card">
        <div class="connection-top">
          <span class="feature-icon">
            <FolderOpen :size="22" />
          </span>
          <span class="soft-badge">Диагностика</span>
        </div>
        <h3>Каталог медиатеки</h3>
        <p>{{ mediaStatus }}</p>
        <form @submit.prevent="submitMediaPath">
          <label for="media-path">Абсолютный путь</label>
          <div class="media-path-control">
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
          </div>
          <p
            v-if="mediaPathError"
            class="form-message form-message--error"
            role="alert"
          >
            {{ mediaPathError }}
          </p>
          <p
            v-if="mediaPathSaved"
            class="form-message form-message--success"
          >
            {{ mediaPathSaved }}
          </p>
        </form>
      </article>
      <article class="connection-card">
        <div class="connection-top">
          <span class="feature-icon">
            <PlugZap :size="22" />
          </span>
          <span class="soft-badge">Внутренний сервис</span>
        </div>
        <h3>Transmission</h3>
        <p>RPC-подключение для загрузок управляется сервером ReelShelf.</p>
      </article>
    </div>
    <div class="section-heading settings-section">
      <h2>Источники данных</h2>
      <span>Сведения и идентификаторы</span>
    </div>
    <article class="tmdb-attribution">
      <a
        href="https://www.themoviedb.org"
        rel="noreferrer"
        target="_blank"
      >
        TMDB
        <ExternalLink :size="14" />
      </a>
      <p>
        This product uses the TMDB API but is not endorsed or certified by TMDB.
      </p>
    </article>
  </section>
</template>
