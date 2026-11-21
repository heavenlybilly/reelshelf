<script setup lang="ts">
import { computed } from 'vue';
import { Server, RefreshCw, FolderOpen, PlugZap } from 'lucide-vue-next';
import { useQuery } from '@tanstack/vue-query';
import type { Health } from '@reelshelf/contracts';
import Button from '@/components/ui/button/Button.vue';

const { data, isPending, isError, isFetching, refetch } = useQuery({
  queryKey: ['health'],
  queryFn: async (): Promise<Health> => {
    const response = await fetch('/api/health');

    if (!response.ok) {
      throw new Error('Сервер недоступен');
    }

    return response.json();
  },
  retry: 1,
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
      class="settings-panel"
      aria-live="polite"
    >
      <div class="settings-icon"><Server :size="24" /></div>
      <div class="settings-copy">
        <h2>Сервер и база данных</h2>
        <p>{{ connectionStatus }}</p>
        <span
          class="status-tag"
          :class="{
            'status-error': isError,
            'status-ok': data && !isError && !isPending,
          }"
        >
          <span></span>
          {{ isPending ? 'Проверяем' : isError ? 'Недоступен' : 'Подключено' }}
        </span>
      </div>
      <Button
        :disabled="isFetching"
        @click="refetch()"
      >
        <RefreshCw
          :size="16"
          :class="{ 'is-spinning': isFetching }"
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
          <span class="feature-icon"><FolderOpen :size="22" /></span>
          <span class="soft-badge">В разработке</span>
        </div>
        <h3>Каталог медиатеки</h3>
        <p>Подключение локальной папки с фильмами и сериалами.</p>
      </article>
      <article class="connection-card">
        <div class="connection-top">
          <span class="feature-icon"><PlugZap :size="22" /></span>
          <span class="soft-badge">В разработке</span>
        </div>
        <h3>qBittorrent</h3>
        <p>Подключение торрент-клиента для управления загрузками.</p>
      </article>
    </div>
  </section>
</template>
