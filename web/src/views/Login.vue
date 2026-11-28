<script setup lang="ts">
import { ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { NCard, NForm, NFormItem, NInput, NButton, NAlert } from 'naive-ui';
import { api, currentUser } from '../api';

const route = useRoute();
const router = useRouter();
const username = ref('admin');
const password = ref('');
const error = ref('');
const loading = ref(false);

async function submit() {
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
  <div class="wrap">
    <NCard title="MCP Shell 管理面板" style="width: 360px">
      <NForm @submit.prevent="submit">
        <NFormItem label="用户名">
          <NInput v-model:value="username" autocomplete="username" />
        </NFormItem>
        <NFormItem label="密码">
          <NInput v-model:value="password" type="password" show-password-on="click" autocomplete="current-password" @keyup.enter="submit" />
        </NFormItem>
        <NAlert v-if="error" type="error" :show-icon="false" style="margin-bottom: 12px">{{ error }}</NAlert>
        <NButton type="primary" block :loading="loading" attr-type="submit">登录</NButton>
      </NForm>
    </NCard>
  </div>
</template>

<style scoped>
.wrap {
  min-height: 100vh;
  display: flex;
  align-items: center;
  justify-content: center;
  background: #f5f6f8;
}
</style>
