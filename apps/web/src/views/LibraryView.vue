<script lang="ts" setup>
import { RouterLink } from 'vue-router';
import {
  FolderOpen,
  Film,
  Download,
  SlidersHorizontal,
  Sparkles,
  Play,
} from 'lucide-vue-next';
</script>

<template>
  <section>
    <div class="page-heading">
      <div>
        <p class="eyebrow">ВСЁ НА СВОИХ МЕСТАХ</p>
        <h1>Библиотека</h1>
        <p class="page-description">Дом для ваших фильмов и сериалов.</p>
      </div>
      <span class="soft-badge">
        <FolderOpen :size="15" />
        Каталог не подключён
      </span>
    </div>
    <div class="library-hero">
      <div class="hero-copy">
        <span class="hero-label">
          <Sparkles :size="15" />
          Ваша следующая коллекция
        </span>
        <h2>
          Хорошее кино.
          <br />
          <span>В полном порядке.</span>
        </h2>
        <p>
          Соберите фильмы и сериалы в одном месте.
          <br class="desktop-break" />
          Больше порядка — больше времени на кино.
        </p>
        <RouterLink
          class="primary-link"
          to="/settings"
        >
          <SlidersHorizontal :size="17" />
          Открыть настройки
        </RouterLink>
      </div>
      <div
        aria-hidden="true"
        class="poster-scene"
      >
        <div class="poster poster-back">
          <div class="poster-orbit" />
          <span>
            BEYOND
            <br />
            THE HORIZON
          </span>
        </div>
        <div class="poster poster-front">
          <div class="poster-sun" />
          <div class="poster-mountain" />
          <span class="poster-small">A WORLD WAITING TO BE FOUND</span>
          <strong>
            THE
            <br />
            QUIET
            <br />
            EARTH
          </strong>
          <span class="poster-bottom">STORIES LIVE HERE</span>
        </div>
        <div class="scene-play">
          <Play
            fill="currentColor"
            :size="19"
          />
        </div>
      </div>
    </div>
    <div class="section-heading">
      <h2>Ваша коллекция</h2>
      <span>Локальные файлы</span>
    </div>
    <div class="empty-state">
      <div class="empty-icon">
        <FolderOpen :size="27" />
      </div>
      <h3>Библиотека ещё не подключена</h3>
      <p>
        Здесь появятся фильмы и сериалы из вашего каталога.
        <br />
        Сканирование файлов будет доступно в следующей версии.
      </p>
      <span class="subtle-label">Всё начинается с вашей коллекции</span>
    </div>
    <div class="feature-grid">
      <article class="feature-card">
        <span class="feature-icon">
          <Film :size="20" />
        </span>
        <div>
          <h3>Единая библиотека</h3>
          <p>Фильмы и сериалы в одном пространстве.</p>
        </div>
      </article>
      <article class="feature-card">
        <span class="feature-icon">
          <Download :size="20" />
        </span>
        <div>
          <h3>Загрузки под контролем</h3>
          <p>Интеграция с qBittorrent — в разработке.</p>
        </div>
      </article>
    </div>
  </section>
</template>
