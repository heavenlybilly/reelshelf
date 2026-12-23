import { createApp } from 'vue';
import { VueQueryPlugin } from '@tanstack/vue-query';
import App from './App.vue';
import { setUnauthorizedHandler } from './api/client';
import { router } from './router';
import './style.css';
import './styles/torrents.css';
import './styles/downloadedFiles.css';
import './styles/fileImports.css';

setUnauthorizedHandler(() => {
  const current = router.currentRoute.value;

  if (current.name !== 'login' && current.name !== 'setup') {
    void router.replace({
      name: 'login',
      query: {
        redirect: current.fullPath,
      },
    });
  }
});

createApp(App).use(router).use(VueQueryPlugin).mount('#app');
