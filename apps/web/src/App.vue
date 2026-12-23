<script lang="ts" setup>
import { computed, ref } from 'vue';
import { RouterLink, RouterView, useRoute, useRouter } from 'vue-router';
import {
  Clapperboard,
  LibraryBig,
  Download,
  FolderDown,
  Settings2,
  LogOut,
  History,
} from 'lucide-vue-next';
import { logout, useAuthState } from '@/api/auth';

const auth = useAuthState();
const route = useRoute();
const router = useRouter();
const usesPublicLayout = computed(() => Boolean(route.meta.public));
const logoutError = ref('');
const isSigningOut = ref(false);

async function signOut(): Promise<void> {
  logoutError.value = '';
  isSigningOut.value = true;

  try {
    await logout();
    await router.replace('/login');
  } catch (error) {
    logoutError.value =
      error instanceof Error
        ? error.message
        : 'Не удалось подтвердить выход. Повторите попытку.';
  } finally {
    isSigningOut.value = false;
  }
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
          :class="{ 'is-active': route.path === '/downloads/legacy' }"
        >
          <Download :size="19" />
          <span>Загрузки</span>
        </RouterLink>
        <RouterLink
          active-class="is-active"
          class="nav-item"
          to="/downloaded-files"
        >
          <FolderDown :size="19" />
          <span>Скачанные файлы</span>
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
        <p
          v-if="logoutError"
          class="logout-error"
          role="alert"
        >
          {{ logoutError }}
        </p>
        <button
          :disabled="isSigningOut"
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
