<script setup lang="ts">
import { ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { NInput, NButton, NAlert } from 'naive-ui';
import racks from '../assets/server-racks.webp';
import { api, currentUser } from '../api';

const route = useRoute();
const router = useRouter();
const username = ref('admin');
const password = ref('');
const error = ref('');
const loading = ref(false);

async function submit() {
  if (loading.value || !username.value.trim() || !password.value) return;
  error.value = '';
  loading.value = true;
  try {
    const r = await api<{ username: string }>('POST', '/api/auth/login', { username: username.value, password: password.value });
    currentUser.value = r.username;
    await router.replace((route.query.redirect as string) || '/');
  } catch (err) {
    error.value = (err as Error).message;
  } finally {
    loading.value = false;
  }
}
</script>

<template>
  <main class="login-page">
    <section class="login-photo" aria-label="MCP Shell 服务器管理控制台">
      <img :src="racks" alt="" fetchpriority="high" />
      <span class="terminal-mark" aria-hidden="true">›_</span>
      <div class="photo-title"><p>MCP Shell</p><span>服务器管理控制台</span></div>
    </section>
    <section class="login-form" aria-labelledby="login-title">
      <div class="login-fields">
        <h1 id="login-title">管理员登录</h1>
        <form @submit.prevent="submit">
          <div class="login-field">
            <label for="login-user">用户名</label>
            <NInput v-model:value="username" size="large" :input-props="{ id: 'login-user', autocomplete: 'username' }" placeholder="输入用户名" />
          </div>
          <div class="login-field">
            <label for="login-password">密码</label>
            <NInput v-model:value="password" size="large" type="password" show-password-on="click"
              :input-props="{ id: 'login-password', autocomplete: 'current-password' }" placeholder="输入密码" />
          </div>
          <NAlert v-if="error" type="error" :show-icon="false" role="alert">{{ error }}</NAlert>
          <NButton type="primary" size="large" block :loading="loading" :disabled="!username.trim() || !password" attr-type="submit">登录<span class="login-arrow" aria-hidden="true">→</span></NButton>
        </form>
      </div>
    </section>
  </main>
</template>

<style scoped>
.login-page { min-height: 100vh; min-height: 100svh; box-sizing: border-box; display: grid; grid-template-columns: 1.08fr 1fr; padding: clamp(12px, 2.2vw, 32px); background: #f6f8f4; color: #15382d; }
.login-photo { isolation: isolate; position: relative; overflow: hidden; border-radius: 20px; background: #102b24; display: flex; flex-direction: column; align-items: flex-start; justify-content: space-between; padding: clamp(26px, 4.1vw, 68px); min-height: 480px; }
.login-photo img, .login-photo::after { position: absolute; inset: 0; width: 100%; height: 100%; z-index: -2; }
.login-photo img { object-fit: cover; object-position: 48% 50%; }
.login-photo::after { content: ''; z-index: -1; background: linear-gradient(170deg,#06231a44 0%,transparent 34%,#061b16a3 77%,#061b16ed 100%); }
.terminal-mark { width: 43px; height: 43px; border-radius: 12px; background: #c6e9b2; color: #163e2b; display: grid; place-items: center; font: 700 25px/1 'IBM Plex Mono',Consolas,monospace; letter-spacing: -4px; text-indent: -4px; }
.photo-title p { color: #f3fbf1; font: 580 clamp(50px, 6.3vw, 96px)/1.03 'Inter','Segoe UI',sans-serif; letter-spacing: -.065em; margin: 0 0 14px; }
.photo-title span { color: #dfebdf; font-size: clamp(15px,1.6vw,20px); letter-spacing: .08em; }
.login-form { display: grid; place-items: center; padding: 36px; }
.login-fields { width: min(100%, 354px); }
.login-fields h1 { font-size: clamp(29px,3vw,43px); line-height: 1.25; font-weight: 680; letter-spacing: -.05em; margin: 0 0 34px; }
.login-fields form { display: grid; gap: 22px; }
.login-field { display: grid; gap: 8px; }
.login-field label { font-size: 14px; font-weight: 600; }
.login-fields :deep(.n-input), .login-fields :deep(.n-button) { border-radius: 8px; }
.login-fields :deep(.n-button) { margin-top: 6px; font-weight: 600; }
.login-arrow { padding-left: 10px; }
@media (max-width: 700px) {
  .login-page { grid-template-columns: 1fr; grid-template-rows: auto 1fr; }
  .login-photo { box-sizing: border-box; min-height: 0; height: clamp(140px,24svh,210px); border-radius: 14px; flex-direction: row-reverse; align-items: flex-end; padding: 20px 24px; }
  .login-photo img { object-position: center 45%; } .photo-title p { font-size: 44px; margin-bottom: 5px; }
  .photo-title span { font-size: 13px; } .terminal-mark { width: 34px; height: 34px; font-size: 21px; }
  .login-form { padding: 36px 18px; align-items: start; } .login-fields h1 { margin-bottom: 24px; }
}
</style>
