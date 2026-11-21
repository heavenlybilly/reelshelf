import { createRouter, createWebHistory } from 'vue-router';

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    {
      path: '/',
      component: () => import('./views/LibraryView.vue'),
    },
    {
      path: '/downloads',
      component: () => import('./views/DownloadsView.vue'),
    },
    {
      path: '/settings',
      component: () => import('./views/SettingsView.vue'),
    },
    {
      path: '/:pathMatch(.*)*',
      redirect: '/',
    },
  ],
});
