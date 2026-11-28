import { createApp } from 'vue';
import App from './App.vue';
import router from './router';
import { api, currentUser } from './api';

router.beforeEach(async (to) => {
  if (to.meta.public) return true;
  if (currentUser.value) return true;
  try {
    const me = await api<{ username: string }>('GET', '/api/auth/me');
    currentUser.value = me.username;
    return true;
  } catch {
    return { path: '/login', query: { redirect: to.fullPath } };
  }
});

createApp(App).use(router).mount('#app');
