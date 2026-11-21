<script lang="ts" setup>
import { RouterLink } from 'vue-router';
import { Download, PlugZap, FolderCheck, ListVideo } from 'lucide-vue-next';
</script>

<template>
  <section>
    <div class="page-heading">
      <div>
        <p class="eyebrow">ПУТЬ В ВАШУ КОЛЛЕКЦИЮ</p>
        <h1>Загрузки</h1>
        <p class="page-description">
          От торрент-файла до аккуратной медиатеки.
        </p>
      </div>
      <span class="soft-badge">
        <PlugZap :size="15" />
        Не подключено
      </span>
    </div>
    <div class="integration-banner">
      <div class="integration-icon">
        <Download :size="26" />
      </div>
      <div>
        <h2>Знакомый клиент. Единое пространство.</h2>
        <p>Управляйте загрузками qBittorrent прямо из своей медиатеки.</p>
      </div>
      <span class="soft-badge">Скоро</span>
    </div>
    <div class="section-heading">
      <h2>Очередь загрузок</h2>
      <span>qBittorrent</span>
    </div>
    <div class="empty-state download-empty">
      <div class="empty-icon">
        <PlugZap :size="28" />
      </div>
      <h3>Интеграция пока не подключена</h3>
      <p>
        Добавление торрентов, прогресс и управление загрузками
        <br />
        появятся на следующем этапе разработки.
      </p>
      <RouterLink
        class="secondary-link"
        to="/settings"
      >
        Состояние приложения
      </RouterLink>
    </div>
    <div class="feature-grid">
      <article class="feature-card">
        <span class="feature-icon">
          <ListVideo :size="20" />
        </span>
        <div>
          <h3>Вся очередь на виду</h3>
          <p>Прогресс и состояния в одном списке.</p>
        </div>
      </article>
      <article class="feature-card">
        <span class="feature-icon">
          <FolderCheck :size="20" />
        </span>
        <div>
          <h3>Сразу в коллекцию</h3>
          <p>Завершённые загрузки станут частью библиотеки.</p>
        </div>
      </article>
    </div>
  </section>
</template>
