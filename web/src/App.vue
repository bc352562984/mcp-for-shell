<script setup lang="ts">
import { computed, h, onMounted, onUnmounted, ref, watch } from 'vue';
import { RouterLink, RouterView, useRoute, useRouter } from 'vue-router';
import {
  NConfigProvider,
  NMessageProvider,
  NDialogProvider,
  NLayout,
  NLayoutSider,
  NLayoutHeader,
  NLayoutContent,
  NMenu,
  NDrawer,
  NDrawerContent,
  NBadge,
  NButton,
  NSpace,
  zhCN,
  dateZhCN,
  type MenuOption, type GlobalThemeOverrides,
} from 'naive-ui';
import { api, currentUser } from './api';

const route = useRoute();
const router = useRouter();
const pendingSudo = ref(0);

const isPublic = computed(() => !!route.meta.public);
const mobileMenu = ref(false);
const theme: GlobalThemeOverrides = {
  common: {
    primaryColor: '#17664f', primaryColorHover: '#217b60', primaryColorPressed: '#104e3c', primaryColorSuppl: '#17664f',
    borderRadius: '7px', fontFamily: "Inter, 'Segoe UI', 'PingFang SC', 'Microsoft YaHei', sans-serif",
  },
};
watch(() => route.fullPath, () => { mobileMenu.value = false; });

const link = (path: string, label: string, badge = false) => () =>
  h(RouterLink, { to: path }, { default: () => (badge && pendingSudo.value ? h(NBadge, { value: pendingSudo.value, offset: [12, 0] }, { default: () => label }) : label) });

const menu = computed<MenuOption[]>(() => [
  { key: '/', label: link('/', '概览') },
  { key: '/environments', label: link('/environments', '环境管理') },
  { key: '/tokens', label: link('/tokens', 'API 令牌') },
  { key: '/audit', label: link('/audit', '执行记录') },
  { key: '/tasks', label: link('/tasks', '后台任务') },
  { key: '/sudo', label: link('/sudo', 'sudo 请求', true) },
  { key: '/settings', label: link('/settings', '设置') },
]);
const activeKey = computed(() => route.path.startsWith('/sudo') ? '/sudo' : route.path.startsWith('/environments') ? '/environments' : route.path);

// Poll pending sudo requests so the admin notices them from any page.
let timer: number | undefined;
let lastCount = 0;
async function pollSudo() {
  if (!currentUser.value) return;
  try {
    const list = await api<unknown[]>('GET', '/api/sudo');
    pendingSudo.value = list.length;
    if (list.length > lastCount) {
      document.title = `(${list.length}) sudo 待输入 - MCP Shell`;
      if ('Notification' in window && Notification.permission === 'granted') new Notification('MCP Shell：有命令在等待 sudo 密码');
    } else if (!list.length) {
      document.title = 'MCP Shell 管理面板';
    }
    lastCount = list.length;
  } catch {
    /* ignore */
  }
}
onMounted(() => {
  timer = window.setInterval(pollSudo, 2000);
  if ('Notification' in window && Notification.permission === 'default') void Notification.requestPermission();
});
onUnmounted(() => clearInterval(timer));
watch(currentUser, () => void pollSudo());

async function logout() {
  await api('POST', '/api/auth/logout');
  currentUser.value = null;
  await router.push('/login');
}
</script>

<template>
  <NConfigProvider :locale="zhCN" :date-locale="dateZhCN" :theme-overrides="theme">
    <NMessageProvider>
      <NDialogProvider>
        <RouterView v-if="isPublic" />
        <NLayout v-else has-sider style="height: 100vh">
          <NLayoutSider class="desktop-sider" bordered :width="200" content-style="padding: 12px 0">
            <div class="brand"><span aria-hidden="true">›_</span>MCP Shell</div>
            <NMenu :options="menu" :value="activeKey" />
          </NLayoutSider>
          <NLayout>
            <NLayoutHeader bordered class="header">
              <div class="page-location"><button type="button" class="mobile-menu" aria-label="打开导航" @click="mobileMenu = true">☰</button><span class="title">{{ route.meta.title }}</span></div>
              <NSpace align="center">
                <span class="muted">{{ currentUser }}</span>
                <NButton size="small" quaternary @click="logout">退出</NButton>
              </NSpace>
            </NLayoutHeader>
            <NLayoutContent class="panel-content" :native-scrollbar="false" style="height: calc(100vh - 53px)">
              <RouterView />
            </NLayoutContent>
          </NLayout>
        </NLayout>
        <NDrawer v-if="!isPublic" v-model:show="mobileMenu" placement="left" :width="234">
          <NDrawerContent title="MCP Shell" closable><NMenu :options="menu" :value="activeKey" @update:value="mobileMenu = false" /></NDrawerContent>
        </NDrawer>
      </NDialogProvider>
    </NMessageProvider>
  </NConfigProvider>
</template>

<style>
body {
  margin: 0;
  font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Microsoft YaHei', sans-serif;
}
.brand {
  display: flex;
  align-items: center;
  gap: 10px;
  font-weight: 700;
  font-size: 18px;
  padding: 4px 24px 16px;
}
.brand > span { display: grid; place-items: center; width: 30px; height: 30px; background: #193f33; color: #d4efb9; border-radius: 8px; font: 700 18px/1 Consolas,monospace; letter-spacing: -2px; text-indent: -2px; }
.page-location { display: flex; align-items:center; gap: 12px; }
.mobile-menu { display: none; background: none; border: 0; font-size: 20px; cursor: pointer; }
.panel-content.n-layout { background: #f4f7f4; }
.panel-content > .n-scrollbar > .n-scrollbar-container > .n-scrollbar-content { box-sizing: border-box; padding: clamp(14px, 2.3vw, 34px); }
@media (max-width: 700px) {
  .desktop-sider.n-layout-sider { display: none; }
  .mobile-menu { display: inline-block; }
}
.header {
  height: 52px;
  padding: 0 20px;
  display: flex;
  align-items: center;
  justify-content: space-between;
}
.title {
  font-size: 16px;
  font-weight: 600;
}
.muted {
  color: #888;
}
.mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
}
pre.output {
  background: #1e1e1e;
  color: #ddd;
  padding: 12px;
  border-radius: 4px;
  max-height: 60vh;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-all;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
  margin: 0;
}
</style>
