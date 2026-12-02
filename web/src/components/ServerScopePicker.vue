<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import { NButton, NCheckbox, NInput, NPagination, NRadio, NRadioGroup, NSpace, NSpin, useMessage } from 'naive-ui';
import { api, type Paginated, type Server } from '../api';
import EnvironmentSelect from './EnvironmentSelect.vue';

const scope = defineModel<string[] | null>({ required: true });
const props = defineProps<{ savedScope?: string[] | null; preview?: boolean; tokenId?: number; disabled?: boolean }>();
const emit = defineEmits<{ busy: [boolean] }>();
const message = useMessage();
interface Member { name: string; address: string; enabled: boolean; registered?: boolean }
const environmentId = ref<number | null>(null);
const search = ref('');
const view = ref<'environment' | 'selected'>('environment');
const page = ref(1);
const pageSize = ref(20);
const loading = ref(false);
const selecting = ref(false);
const busy = computed(() => selecting.value || props.disabled);
const total = ref(0);
const rows = ref<Member[]>([]);
const selected = computed(() => new Set(scope.value ?? []));
const localSelection = computed(() => !props.preview && view.value === 'selected');
const selectedNames = computed(() => [...selected.value].filter(name => name.toLowerCase().includes(search.value.trim().toLowerCase())).sort());
const items = computed<Member[]>(() => localSelection.value
  ? selectedNames.value.slice((page.value - 1) * pageSize.value, page.value * pageSize.value).map(name => ({ name, address: '已选授权名称', enabled: true }))
  : rows.value);
const itemCount = computed(() => localSelection.value ? selectedNames.value.length : total.value);
const pageSelected = computed(() => items.value.filter(member => selected.value.has(member.name)).length);
let requestId = 0;
let disposed = false;
let lastSelection: string[] = [];

function setMode(mode: string | number) {
  if (busy.value) return;
  if (mode === 'all') {
    lastSelection = [...(scope.value ?? [])];
    scope.value = null;
  } else scope.value = [...lastSelection];
  page.value = 1;
  void load();
}

async function load() {
  const request = ++requestId;
  if (disposed) return;
  if (localSelection.value || (!props.preview && (scope.value === null || environmentId.value === null))) {
    rows.value = [];
    total.value = 0;
    loading.value = false;
    return;
  }
  loading.value = true;
  const params = new URLSearchParams({ page: String(page.value), pageSize: String(pageSize.value) });
  if (search.value.trim()) params.set('query', search.value.trim());
  if (environmentId.value !== null) params.set('environmentId', String(environmentId.value));
  try {
    let result: Paginated<Member>;
    if (props.preview && props.tokenId !== undefined) {
      result = await api<Paginated<Member>>('GET', `/api/tokens/${props.tokenId}/servers?${params}`);
    } else {
      const servers = await api<Paginated<Server>>('GET', `/api/servers?${params}`);
      result = { ...servers, rows: servers.rows.map(server => ({ name: server.name, address: `${server.username}@${server.host}:${server.port}`, enabled: server.enabled, registered: true })) };
    }
    if (disposed || request !== requestId) return;
    total.value = result.total;
    const lastPage = Math.max(1, Math.ceil(result.total / pageSize.value));
    if (page.value > lastPage) { page.value = lastPage; return; }
    rows.value = result.rows;
  } catch (err) {
    if (disposed || request !== requestId) return;
    rows.value = [];
    total.value = 0;
    message.error(`加载授权服务器失败：${(err as Error).message}`);
  } finally {
    if (request === requestId) loading.value = false;
  }
}

function toggle(members: Member[], on: boolean) {
  if (props.preview || scope.value === null || busy.value) return;
  const next = new Set(selected.value);
  for (const member of members) {
    if (on) next.add(member.name);
    else next.delete(member.name);
  }
  scope.value = [...next];
}

async function selectEnvironment(on: boolean) {
  if (props.preview || scope.value === null || environmentId.value === null || busy.value) return;
  selecting.value = true;
  const params = new URLSearchParams({ environmentId: String(environmentId.value) });
  if (search.value.trim()) params.set('query', search.value.trim());
  try {
    const result = await api<{ names: string[] }>('GET', `/api/servers/names?${params}`);
    if (disposed || scope.value === null) return;
    const next = new Set(selected.value);
    for (const name of result.names) {
      if (on) next.add(name);
      else next.delete(name);
    }
    scope.value = [...next];
  } catch (err) {
    if (!disposed) message.error((err as Error).message);
  } finally { selecting.value = false; }
}

watch([environmentId, search, view, pageSize], () => { page.value = 1; void load(); });
watch(page, () => { void load(); });
watch(itemCount, count => { if (localSelection.value) page.value = Math.min(page.value, Math.max(1, Math.ceil(count / pageSize.value))); });
watch(() => props.tokenId, () => { page.value = 1; void load(); }, { immediate: true });
watch(selecting, value => emit('busy', value), { flush: 'sync' });
onBeforeUnmount(() => { disposed = true; requestId++; emit('busy', false); });
</script>

<template>
  <div class="server-scope">
    <NRadioGroup v-if="!preview" :value="scope === null ? 'all' : 'selected'" :disabled="busy" aria-label="服务器授权范围" @update:value="setMode">
      <NRadio value="all">全部服务器</NRadio><NRadio value="selected">选择指定服务器</NRadio>
    </NRadioGroup>
    <template v-if="scope !== null || preview">
      <NSpace v-if="!preview" :size="6">
        <NButton size="small" :type="view === 'environment' ? 'primary' : 'default'" :disabled="busy" @click="view = 'environment'">按环境选择</NButton>
        <NButton size="small" :type="view === 'selected' ? 'primary' : 'default'" :disabled="busy" @click="view = 'selected'">已选名称（{{ selected.size }}）</NButton>
      </NSpace>
      <EnvironmentSelect v-if="!localSelection" v-model:value="environmentId" :disabled="busy" :placeholder="preview ? '全部已授权环境' : '先选择环境'" />
      <NInput v-model:value="search" :disabled="busy" size="small" clearable aria-label="搜索授权服务器" :placeholder="localSelection ? '搜索已选名称' : '搜索服务器名称或 SSH 地址'" />
      <NSpace v-if="!preview && !localSelection && environmentId !== null" :size="8">
        <NButton size="small" :loading="selecting" :disabled="loading || busy" @click="selectEnvironment(true)">{{ search.trim() ? '选择环境内全部搜索结果' : '选择环境内全部服务器' }}</NButton>
        <NButton size="small" :disabled="busy || loading" @click="selectEnvironment(false)">取消环境内{{ search.trim() ? '搜索结果' : '全部选择' }}</NButton>
      </NSpace>
      <NSpin :show="loading">
        <section class="scope-members" aria-label="授权服务器">
          <header class="members-head">
            <strong>{{ localSelection ? '已选授权名称' : preview ? '已授权服务器' : '环境中的服务器' }}（{{ itemCount }}）</strong>
            <NCheckbox v-if="!preview && items.length" aria-label="选择本页" :disabled="busy || loading" :checked="pageSelected === items.length" :indeterminate="pageSelected > 0 && pageSelected < items.length" @update:checked="v => toggle(items, v)">本页</NCheckbox>
          </header>
          <ul v-if="items.length" class="member-list">
            <li v-for="member in items" :key="member.name">
              <NCheckbox v-if="!preview" :aria-label="`授权 ${member.name}`" :disabled="busy || loading" :checked="selected.has(member.name)" @update:checked="v => toggle([member], v)">{{ member.name }}</NCheckbox>
              <strong v-else>{{ member.name }}</strong>
              <small :title="member.address">{{ member.registered === false ? '未登记的历史授权' : member.enabled ? member.address : '已停用' }}</small>
            </li>
          </ul>
          <p v-else class="scope-empty">{{ !preview && !localSelection && environmentId === null ? '选择环境后按页加载服务器' : '没有匹配的服务器' }}</p>
        </section>
      </NSpin>
      <NPagination v-if="itemCount" v-model:page="page" v-model:page-size="pageSize" :item-count="itemCount" :page-sizes="[20, 50, 100]" :page-slot="5" show-size-picker :disabled="loading || busy" />
      <p v-if="!preview" class="scope-count" aria-live="polite">已选 {{ selected.size }} 台。{{ selected.size ? '环境全选仅授权当前匹配的服务器；未来新增服务器不会自动加入。' : '未选择服务器表示不允许访问任何服务器。' }}</p>
      <p v-if="!preview && localSelection" class="scope-count">已选名称保留历史授权；切换环境、搜索和翻页不会清空选择。</p>
    </template>
  </div>
</template>

<style scoped>
.server-scope { display: grid; width: 100%; min-width: 0; gap: 9px; color: #193e32; }
.scope-members { min-width: 0; border: 1px solid #d6e2dc; border-radius: 8px; overflow: hidden; }
.members-head, .member-list li { display: flex; align-items: center; justify-content: space-between; gap: 10px; }
.members-head { padding: 9px 12px; border-bottom: 1px solid #e2ebe5; background: #f3f7f4; }
.member-list { list-style: none; padding: 0 12px; margin: 0; max-height: 280px; overflow: auto; scrollbar-gutter: stable; }
.member-list li { min-height: 34px; border-bottom: 1px solid #f0f3f1; font-size: 13px; }
.member-list li > :first-child { min-width: 0; overflow-wrap: anywhere; }
.member-list small { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; text-align: right; }
.member-list small, .scope-count, .scope-empty { color: #526a60; font-size: 12px; }
.scope-count, .scope-empty { margin: 0; }
.scope-empty { text-align: center; padding: 20px 8px; }
</style>
