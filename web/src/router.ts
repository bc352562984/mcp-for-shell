import { createRouter, createWebHistory } from 'vue-router';

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/login', component: () => import('./views/Login.vue'), meta: { public: true } },
    { path: '/', component: () => import('./views/Dashboard.vue'), meta: { title: '概览' } },
    { path: '/servers', component: () => import('./views/Servers.vue'), meta: { title: '服务器' } },
    { path: '/tokens', component: () => import('./views/Tokens.vue'), meta: { title: 'API 令牌' } },
    { path: '/audit', component: () => import('./views/Audit.vue'), meta: { title: '执行记录' } },
    { path: '/tasks', component: () => import('./views/Tasks.vue'), meta: { title: '后台任务' } },
    { path: '/sudo', component: () => import('./views/Sudo.vue'), meta: { title: 'sudo 请求' } },
    { path: '/sudo/:id', component: () => import('./views/Sudo.vue'), meta: { title: 'sudo 请求' } },
    { path: '/settings', component: () => import('./views/Settings.vue'), meta: { title: '设置' } },
    { path: '/:pathMatch(.*)*', redirect: '/' },
  ],
});

export default router;
