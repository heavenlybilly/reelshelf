<script lang="ts" setup>
import { computed } from 'vue';
import { RouterLink, RouterView, useRoute, useRouter } from 'vue-router';
import {
  Clapperboard,
  LibraryBig,
  Download,
  Settings2,
  LogOut,
  History,
} from 'lucide-vue-next';
import { logout, useAuthState } from '@/api/auth';

const auth = useAuthState();
const route = useRoute();
const router = useRouter();
const usesPublicLayout = computed(() => Boolean(route.meta.public));

async function signOut(): Promise<void> {
  await logout();
  await router.replace('/login');
}
</script>

<template>
  <RouterView v-if="usesPublicLayout" />
  <div
    v-else
    class="app-shell"
  >
    <aside class="sidebar">
      <RouterLink
        aria-label="ReelShelf — главная"
        class="brand"
        to="/"
      >
        <span class="brand-icon">
          <Clapperboard :size="23" />
        </span>
        <span>
          reel
          <span class="brand-light">shelf</span>
          <span class="brand-dot">.</span>
        </span>
      </RouterLink>
      <nav
        aria-label="Основная навигация"
        class="navigation"
      >
        <RouterLink
          active-class="is-active"
          class="nav-item"
          to="/history"
        >
          <History :size="19" />
          <span>История</span>
        </RouterLink>
        <RouterLink
          class="nav-item"
          exact-active-class="is-active"
          to="/"
        >
          <LibraryBig :size="19" />
          <span>Библиотека</span>
        </RouterLink>
        <RouterLink
          active-class="is-active"
          class="nav-item"
          to="/downloads"
        >
          <Download :size="19" />
          <span>Загрузки</span>
        </RouterLink>
        <RouterLink
          active-class="is-active"
          class="nav-item"
          to="/settings"
        >
          <Settings2 :size="19" />
          <span>Настройки</span>
        </RouterLink>
      </nav>
      <div class="sidebar-bottom">
        <button
          class="logout-button"
          type="button"
          @click="signOut"
        >
          <LogOut :size="17" />
          Выйти
          <span>{{ auth.user?.username }}</span>
        </button>
      </div>
    </aside>
    <div class="workspace">
      <main
        id="main-content"
        class="page-content"
      >
        <RouterView />
      </main>
    </div>
  </div>
</template>
