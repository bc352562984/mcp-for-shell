<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import { NButton, NSelect, NText } from 'naive-ui';
import { api, type Paginated, type ServerEnvironment } from '../api';

const value = defineModel<number | null>('value', { required: true });
const props = withDefaults(defineProps<{
  includeUngrouped?: boolean;
  clearable?: boolean;
  disabled?: boolean;
  placeholder?: string;
  selectedEnvironment?: Pick<ServerEnvironment, 'id' | 'name'> | null;
}>(), { includeUngrouped: true, clearable: true, disabled: false, placeholder: '选择环境' });

const rows = ref<ServerEnvironment[]>([]);
const selected = ref<Pick<ServerEnvironment, 'id' | 'name'> | null>(null);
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
  const items = rows.value.map(env => ({ label: env.name, value: env.id }));
  if (selected.value && !items.some(item => item.value === selected.value?.id)) {
    items.unshift({ label: selected.value.name, value: selected.value.id });
  }
  return items;
});
const more = computed(() => page.value * 20 < total.value);

watch([value, () => props.selectedEnvironment], async () => {
  const serial = ++selectedRequest;
  const id = value.value;
  selected.value = null;
  if (id === null) return;
  if (id === 0) { selected.value = { id: 0, name: '未分组' }; return; }
  const known = props.selectedEnvironment?.id === id ? props.selectedEnvironment : rows.value.find(env => env.id === id);
  if (known) { selected.value = known; return; }
  try {
    const env = await api<ServerEnvironment>('GET', `/api/environments/${id}`);
    if (!disposed && serial === selectedRequest) selected.value = env;
  } catch {
    if (!disposed && serial === selectedRequest) selected.value = { id, name: `环境 #${id}（不可用）` };
  }
}, { immediate: true });

async function load(reset = false) {
  if (disposed || (!reset && loading.value)) return;
  const serial = ++request;
  const next = reset ? 1 : page.value + 1;
  loading.value = true;
  error.value = '';
  if (reset) { rows.value = []; page.value = 0; total.value = 0; }
  const params = new URLSearchParams({ page: String(next), pageSize: '20', query: query.value.trim(), includeUngrouped: String(props.includeUngrouped) });
  try {
    const result = await api<Paginated<ServerEnvironment>>('GET', `/api/environments?${params}`);
    if (disposed || serial !== request) return;
    const merged = reset ? result.rows : [...rows.value, ...result.rows];
    rows.value = [...new Map(merged.map(env => [env.id, env])).values()];
    total.value = result.total;
    page.value = result.page;
    const current = rows.value.find(env => env.id === value.value);
    if (current) selected.value = current;
  } catch (err) {
    if (!disposed && serial === request) error.value = (err as Error).message;
  } finally {
    if (!disposed && serial === request) loading.value = false;
  }
}

function search(text: string) {
  query.value = text;
  clearTimeout(searchTimer);
  ++request;
  rows.value = [];
  page.value = 0;
  total.value = 0;
  loading.value = true;
  searchTimer = setTimeout(() => void load(true), 250);
}
function open(show: boolean) {
  if (show && !page.value && !loading.value) void load(true);
}
onBeforeUnmount(() => { disposed = true; ++request; ++selectedRequest; clearTimeout(searchTimer); });
</script>

<template>
  <NSelect v-model:value="value" remote filterable :clearable="clearable" :disabled="disabled"
    :placeholder="placeholder" :options="options" :loading="loading" @search="search" @update:show="open">
    <template #empty><NText depth="3">{{ error || (loading ? '正在加载环境…' : '没有匹配的环境') }}</NText></template>
    <template #action>
      <NButton v-if="error" size="small" text type="error" @click="load(page === 0)">加载失败，点击重试</NButton>
      <NButton v-else-if="more" size="small" text type="primary" :loading="loading" @click="load()">加载更多环境（{{ rows.length }} / {{ total }}）</NButton>
      <NText v-else depth="3" style="font-size: 12px">输入名称或用途搜索环境</NText>
    </template>
  </NSelect>
</template>
