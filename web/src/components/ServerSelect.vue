<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import { NButton, NSelect, NText } from 'naive-ui';
import { api, type Paginated, type Server } from '../api';

const value = defineModel<number | null>('value', { required: true });
const props = defineProps<{ environmentId: number | null; disabled?: boolean }>();
const rows = ref<Server[]>([]);
const selected = ref<Pick<Server, 'id' | 'name'> | null>(null);
const loading = ref(false);
const error = ref('');
const query = ref('');
const page = ref(0);
const total = ref(0);
let request = 0;
let selectedRequest = 0;
let searchTimer: ReturnType<typeof setTimeout> | undefined;
let disposed = false;
const options = computed(() => {
  const result = rows.value.map(server => ({ label: server.name, value: server.id }));
  if (selected.value && !result.some(item => item.value === selected.value?.id)) result.unshift({ label: selected.value.name, value: selected.value.id });
  return result;
});

watch(value, async id => {
  const serial = ++selectedRequest;
  selected.value = null;
  if (id === null) return;
  const known = rows.value.find(server => server.id === id);
  if (known) { selected.value = known; return; }
  try {
    const server = await api<Server>('GET', `/api/servers/${id}`);
    if (!disposed && serial === selectedRequest) selected.value = server;
  } catch {
    if (!disposed && serial === selectedRequest) selected.value = { id, name: `服务器 #${id}（不可用）` };
  }
}, { immediate: true });

watch(() => props.environmentId, () => {
  ++request;
  clearTimeout(searchTimer);
  value.value = null;
  rows.value = [];
  page.value = 0;
  total.value = 0;
  query.value = '';
  error.value = '';
  loading.value = false;
});

async function load(reset = false) {
  if (disposed || props.environmentId === null || (!reset && loading.value)) return;
  const serial = ++request;
  const next = reset ? 1 : page.value + 1;
  loading.value = true;
  error.value = '';
  if (reset) { rows.value = []; page.value = 0; total.value = 0; }
  const params = new URLSearchParams({ environmentId: String(props.environmentId), query: query.value.trim(), page: String(next), pageSize: '20' });
  try {
    const result = await api<Paginated<Server>>('GET', `/api/servers?${params}`);
    if (disposed || serial !== request) return;
    const combined = reset ? result.rows : [...rows.value, ...result.rows];
    rows.value = [...new Map(combined.map(server => [server.id, server])).values()];
    page.value = result.page;
    total.value = result.total;
  } catch (err) {
    if (!disposed && serial === request) error.value = (err as Error).message;
  } finally { if (!disposed && serial === request) loading.value = false; }
}

function search(text: string) {
  query.value = text;
  ++request;
  clearTimeout(searchTimer);
  rows.value = [];
  page.value = 0;
  total.value = 0;
  error.value = '';
  loading.value = true;
  searchTimer = setTimeout(() => { void load(true); }, 250);
}
function open(show: boolean) {
  if (show && !page.value && !loading.value) void load(true);
}
onBeforeUnmount(() => { disposed = true; ++request; ++selectedRequest; clearTimeout(searchTimer); });
</script>

<template>
  <NSelect v-model:value="value" remote filterable clearable :disabled="disabled || environmentId === null" :options="options" :loading="loading" :placeholder="environmentId === null ? '先选择环境查找服务器' : '搜索服务器'" @search="search" @update:show="open">
    <template #empty><NText depth="3">{{ error || (loading ? '正在加载服务器…' : '没有匹配的服务器') }}</NText></template>
    <template #action>
      <NButton v-if="error" size="small" text type="error" @click="load(page === 0)">加载失败，点击重试</NButton>
      <NButton v-else-if="page * 20 < total" size="small" text type="primary" :loading="loading" @click="load()">加载更多（{{ rows.length }} / {{ total }}）</NButton>
      <NText v-else depth="3" style="font-size: 12px">输入名称或 SSH 地址搜索服务器</NText>
    </template>
  </NSelect>
</template>
