<script lang="ts" setup>
import { computed } from 'vue';
import { Server, RefreshCw, FolderOpen, PlugZap } from 'lucide-vue-next';
import { useQuery } from '@tanstack/vue-query';
import { fetchHealth, fetchReadiness } from '@/api/health';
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
        @click="refreshStatus"
        :disabled="isFetching || readiness.isFetching.value"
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
      <article class="connection-card">
        <div class="connection-top">
          <span class="feature-icon">
            <FolderOpen :size="22" />
          </span>
          <span class="soft-badge">Диагностика</span>
        </div>
        <h3>Каталог медиатеки</h3>
        <p>{{ mediaStatus }}</p>
      </article>
      <article class="connection-card">
        <div class="connection-top">
          <span class="feature-icon">
            <PlugZap :size="22" />
          </span>
          <span class="soft-badge">В разработке</span>
        </div>
        <h3>qBittorrent</h3>
        <p>Подключение торрент-клиента для управления загрузками.</p>
      </article>
    </div>
  </section>
</template>
