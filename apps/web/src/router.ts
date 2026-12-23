import { createRouter, createWebHistory } from 'vue-router';
import { loadAuthState } from './api/auth';

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    {
      path: '/login',
      name: 'login',
      component: () => import('./views/AuthView.vue'),
      meta: {
        public: true,
      },
    },
    {
      path: '/setup',
      name: 'setup',
      component: () => import('./views/AuthView.vue'),
      meta: {
        public: true,
      },
    },
    {
      path: '/',
      component: () => import('./views/LibraryView.vue'),
    },
    {
      path: '/downloads',
      component: () => import('./views/DownloadsView.vue'),
    },
    {
      path: '/downloads/legacy',
      component: () => import('./views/LegacyDownloadsView.vue'),
    },
    {
      path: '/downloaded-files',
      component: () => import('./views/DownloadedFilesView.vue'),
    },
    {
      path: '/settings',
      component: () => import('./views/SettingsView.vue'),
    },
    {
      path: '/history',
      component: () => import('./views/OperationsView.vue'),
    },
    {
      path: '/:pathMatch(.*)*',
      redirect: '/',
    },
  ],
});

router.beforeEach(async (to) => {
  const auth = await loadAuthState();

  if (auth.setupRequired && to.name !== 'setup') {
    return {
      name: 'setup',
    };
  }

  if (!auth.setupRequired && to.name === 'setup') {
    if (auth.authenticated) {
      return {
        path: '/',
      };
    }

    return {
      name: 'login',
    };
  }

  if (!auth.authenticated && !to.meta.public) {
    return {
      name: 'login',
      query: {
        redirect: to.fullPath,
      },
    };
  }

  if (auth.authenticated && to.name === 'login') {
    return {
      path: '/',
    };
  }

  return true;
});
