<script setup lang="ts">
import { RouterLink, RouterView } from 'vue-router';
import {
  Clapperboard,
  LibraryBig,
  Download,
  Settings2,
  HardDrive,
  ChevronRight,
} from 'lucide-vue-next';
</script>

<template>
  <div class="app-shell">
    <aside class="sidebar">
      <RouterLink
        to="/"
        class="brand"
        aria-label="ReelShelf — главная"
      >
        <span class="brand-icon"><Clapperboard :size="23" /></span>
        <span>
          reel
          <span class="brand-light">shelf</span>
          <span class="brand-dot">.</span>
        </span>
      </RouterLink>
      <p class="nav-caption">МЕДИАТЕКА</p>
      <nav
        aria-label="Основная навигация"
        class="navigation"
      >
        <RouterLink
          to="/"
          class="nav-item"
          exact-active-class="is-active"
        >
          <LibraryBig :size="19" />
          <span>Библиотека</span>
        </RouterLink>
        <RouterLink
          to="/downloads"
          class="nav-item"
          active-class="is-active"
        >
          <Download :size="19" />
          <span>Загрузки</span>
        </RouterLink>
        <RouterLink
          to="/settings"
          class="nav-item"
          active-class="is-active"
        >
          <Settings2 :size="19" />
          <span>Настройки</span>
        </RouterLink>
      </nav>
      <div class="sidebar-bottom">
        <div class="local-note">
          <HardDrive :size="19" />
          <div>
            <strong>Ваше пространство</strong>
            <span>Медиатека в вашем хомлабе</span>
          </div>
        </div>
        <p>
          ReelShelf
          <span>Начальная версия</span>
        </p>
      </div>
    </aside>
    <div class="workspace">
      <header class="topbar">
        <span>Личное пространство</span>
        <ChevronRight :size="14" />
        <span class="topbar-label">Медиатека</span>
        <span class="workspace-badge">SELF-HOSTED</span>
      </header>
      <main
        id="main-content"
        class="page-content"
      >
        <RouterView />
      </main>
      <footer class="page-footer">
        <span>Ваши файлы. Ваша коллекция.</span>
        <span>Сделано для домашнего сервера</span>
      </footer>
    </div>
  </div>
</template>
