<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { NAlert, NButton, NCard, NEmpty, NInput, NSpace, NText, NTag, useMessage } from 'naive-ui';
import { api, fmtTime, type SudoRequest } from '../api';

const route = useRoute();
const router = useRouter();
const message = useMessage();
const list = ref<SudoRequest[]>([]);
const passwords = ref<Record<string, string>>({});
const submitting = ref<string | null>(null);
const focusId = computed(() => route.params.id as string | undefined);
const missing = ref(false);
const now = ref(Date.now());

async function load() {
  list.value = await api<SudoRequest[]>('GET', '/api/sudo');
  missing.value = !!focusId.value && !list.value.some((r) => r.id === focusId.value);
}

let timer: number | undefined;
let clock: number | undefined;
onMounted(() => {
  void load();
  timer = window.setInterval(load, 2000);
  clock = window.setInterval(() => (now.value = Date.now()), 1000);
});
onUnmounted(() => {
  clearInterval(timer);
  clearInterval(clock);
});
watch(focusId, load);

const ordered = computed(() =>
  [...list.value].sort((a, b) => (a.id === focusId.value ? -1 : b.id === focusId.value ? 1 : a.createdAt - b.createdAt)),
);

async function submit(r: SudoRequest) {
  const pw = passwords.value[r.id];
  if (!pw) return;
  submitting.value = r.id;
  try {
    await api('POST', `/api/sudo/${r.id}`, { password: pw });
    message.success('已提交，命令继续执行');
    delete passwords.value[r.id];
    if (focusId.value === r.id) await router.replace('/sudo');
    await load();
  } catch (err) {
    message.error((err as Error).message);
  } finally {
    submitting.value = null;
  }
}

async function cancel(r: SudoRequest) {
  await api('POST', `/api/sudo/${r.id}/cancel`);
  message.info('已拒绝，命令将被终止');
  if (focusId.value === r.id) await router.replace('/sudo');
  await load();
}

const remaining = (r: SudoRequest) => Math.max(0, Math.round((r.expiresAt - now.value) / 1000));
</script>

<template>
  <NSpace vertical :size="12" style="max-width: 760px">
    <NAlert type="info" :show-icon="false">
      AI 执行的命令需要 sudo 时会在这里等待。密码只写入该命令的 sudo 输入，不会保存，也不会返回给 AI。
      如需免输入，可在服务器设置中保存 sudo 密码。
    </NAlert>
    <NAlert v-if="missing" type="warning" :show-icon="false">该请求已处理、已取消或已过期。</NAlert>
    <NEmpty v-if="!list.length" description="当前没有等待中的 sudo 请求" style="margin-top: 40px" />
    <NCard
      v-for="r in ordered"
      :key="r.id"
      size="small"
      :title="`${r.serverName}（${r.username}）`"
      :style="r.id === focusId ? 'border-color: #2080f0' : ''"
    >
      <template #header-extra>
        <NSpace size="small">
          <NTag v-if="r.taskId" size="small" :bordered="false">后台任务 {{ r.taskId }}</NTag>
          <NText depth="3">剩余 {{ remaining(r) }}s</NText>
        </NSpace>
      </template>
      <NSpace vertical>
        <NText>{{ r.reason }}</NText>
        <pre class="output">{{ r.command }}</pre>
        <NText depth="3" style="font-size: 12px">发起时间 {{ fmtTime(r.createdAt) }}</NText>
        <NSpace :wrap="false">
          <NInput
            v-model:value="passwords[r.id]"
            type="password"
            show-password-on="click"
            :placeholder="`${r.username} 的 sudo 密码`"
            autocomplete="off"
            :autofocus="r.id === focusId"
            style="width: 320px"
            @keyup.enter="submit(r)"
          />
          <NButton type="primary" :loading="submitting === r.id" :disabled="!passwords[r.id]" @click="submit(r)">提交</NButton>
          <NButton @click="cancel(r)">拒绝执行</NButton>
        </NSpace>
      </NSpace>
    </NCard>
  </NSpace>
</template>
