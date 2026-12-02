<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { RouterLink } from 'vue-router';
import { NAlert, NButton, NEmpty, NInput, NPagination, NPopconfirm, NSpin, NTag, useMessage } from 'naive-ui';
import { api, type Paginated, type ServerEnvironment } from '../api';
import EnvironmentManager from '../components/EnvironmentManager.vue';

const message = useMessage();
const rows = ref<ServerEnvironment[]>([]);
const total = ref(0);
const page = ref(1);
const pageSize = ref(20);
const query = ref('');
const loading = ref(false);
const sorting = ref(false);
const error = ref('');
const showEditor = ref(false);
const editing = ref<ServerEnvironment | null>(null);
let serial = 0;
let disposed = false;
let searchTimer: ReturnType<typeof setTimeout> | undefined;

function fetchPage(number: number) {
  const params = new URLSearchParams({ page: String(number), pageSize: String(pageSize.value), query: query.value.trim(), includeUngrouped: 'true' });
  return api<Paginated<ServerEnvironment>>('GET', `/api/environments?${params}`);
}

async function load() {
  if (disposed) return;
  const request = ++serial;
  loading.value = true;
  error.value = '';
  try {
    let result = await fetchPage(page.value);
    if (disposed || request !== serial) return;
    const lastPage = Math.max(1, Math.ceil(result.total / pageSize.value));
    if (page.value > lastPage) {
      page.value = lastPage;
      result = await fetchPage(lastPage);
      if (disposed || request !== serial) return;
    }
    rows.value = result.rows;
    total.value = result.total;
  } catch (err) {
    if (!disposed && request === serial) error.value = (err as Error).message;
  } finally {
    if (!disposed && request === serial) loading.value = false;
  }
}

function search() {
  clearTimeout(searchTimer);
  page.value = 1;
  void load();
}
watch(query, () => {
  clearTimeout(searchTimer);
  ++serial;
  loading.value = true;
  searchTimer = setTimeout(search, 250);
});
function changePage(next: number) { clearTimeout(searchTimer); page.value = next; void load(); }
function changeSize(size: number) { pageSize.value = size; search(); }
function edit(environment: ServerEnvironment | null = null) { editing.value = environment; showEditor.value = true; }

async function remove(environment: ServerEnvironment) {
  try {
    await api('DELETE', `/api/environments/${environment.id}`);
    message.success('环境已删除，服务器已移至未分组');
    await load();
  } catch (err) {
    message.error((err as Error).message);
  }
}

async function move(environment: ServerEnvironment, index: number, direction: -1 | 1) {
  if (sorting.value || loading.value || query.value.trim()) return;
  sorting.value = true;
  try {
    let target: ServerEnvironment | undefined = rows.value[index + direction];
    let nextPage = page.value;
    if (!target) {
      nextPage += direction;
      if (nextPage < 1 || nextPage > Math.ceil(total.value / pageSize.value)) return;
      const adjacent = await fetchPage(nextPage);
      target = direction < 0 ? adjacent.rows.at(-1) : adjacent.rows[0];
    }
    if (!target || disposed) return;
    await api('PUT', '/api/environments/order', { id: environment.id, ...(direction < 0 ? { beforeId: target.id } : { afterId: target.id }) });
    page.value = nextPage;
    await load();
  } catch (err) {
    message.error((err as Error).message);
    await load();
  } finally {
    sorting.value = false;
  }
}

onMounted(load);
onBeforeUnmount(() => { disposed = true; ++serial; clearTimeout(searchTimer); });
</script>

<template>
  <div class="environments">
    <header class="page-header">
      <div><div class="eyebrow">服务器管理</div><h1>环境管理</h1><p>先选择环境，再查看其中的服务器。</p></div>
      <NButton type="primary" @click="edit()">+ 创建环境</NButton>
    </header>
    <form class="search-bar" @submit.prevent="search">
      <NInput v-model:value="query" clearable aria-label="搜索环境" placeholder="搜索环境名称或用途说明" :disabled="sorting" />
      <NButton attr-type="submit" :disabled="sorting">搜索</NButton>
      <span class="total" aria-live="polite">{{ total }} 个环境</span>
    </form>
    <NAlert v-if="error" type="error">{{ error }} <NButton text @click="load">重新加载</NButton></NAlert>
    <NSpin :show="loading || sorting">
      <div class="environment-list">
        <article v-for="(environment, index) in rows" :key="environment.id" class="environment-card">
          <div class="environment-info">
            <div class="environment-name"><RouterLink :to="`/environments/${environment.id}/servers`">{{ environment.name }}</RouterLink><NTag v-if="environment.id === 0" size="small" :bordered="false">默认分组</NTag></div>
            <p>{{ environment.description || (environment.id === 0 ? '尚未归属其他环境的服务器' : '暂无用途说明') }}</p>
          </div>
          <dl class="counts"><div><dt>服务器</dt><dd>{{ environment.serverCount }}</dd></div><div><dt>已启用</dt><dd>{{ environment.enabledCount }}</dd></div><div><dt>待确认指纹</dt><dd :class="{ pending: environment.pendingFingerprintCount > 0 }">{{ environment.pendingFingerprintCount }}</dd></div></dl>
          <div class="environment-actions">
            <RouterLink :to="`/environments/${environment.id}/servers`"><NButton size="small" type="primary" secondary>查看服务器</NButton></RouterLink>
            <RouterLink :to="{ path: `/environments/${environment.id}/servers`, query: { create: '1' } }"><NButton size="small">添加服务器</NButton></RouterLink>
            <NButton v-if="environment.id !== 0" size="small" text @click="edit(environment)">编辑</NButton>
            <NPopconfirm v-if="environment.id !== 0" positive-text="删除环境" negative-text="取消" @positive-click="remove(environment)">
              <template #trigger><NButton size="small" text type="error">删除</NButton></template>
              删除“{{ environment.name }}”？该环境的 {{ environment.serverCount }} 台服务器将移至“未分组”。
            </NPopconfirm>
            <div v-if="!query.trim()" class="sort-actions">
              <NButton size="tiny" quaternary :disabled="loading || sorting || (page === 1 && index === 0)" :aria-label="`上移${environment.name}`" title="上移环境" @click="move(environment, index, -1)">↑</NButton>
              <NButton size="tiny" quaternary :disabled="loading || sorting || (page - 1) * pageSize + index + 1 >= total" :aria-label="`下移${environment.name}`" title="下移环境" @click="move(environment, index, 1)">↓</NButton>
            </div>
          </div>
        </article>
        <NEmpty v-if="!rows.length && !loading && !error" :description="query.trim() ? '没有匹配的环境' : '还没有环境'">
          <template #extra><NButton v-if="query.trim()" size="small" @click="query = ''">清除搜索</NButton><NButton v-else size="small" @click="edit()">创建环境</NButton></template>
        </NEmpty>
      </div>
    </NSpin>
    <nav class="pagination" aria-label="环境分页"><NPagination :page="page" :page-size="pageSize" :item-count="total" :page-slot="5" :page-sizes="[10, 20, 50, 100]" show-size-picker :disabled="loading || sorting" @update:page="changePage" @update:page-size="changeSize" /></nav>
  </div>
  <EnvironmentManager v-model:show="showEditor" :environment="editing" @changed="load" />
</template>

<style scoped>
.environments { max-width: 1440px; display: flex; flex-direction: column; gap: 18px; }
.page-header { display: flex; justify-content: space-between; align-items: center; flex-wrap: wrap; gap: 16px; }
.eyebrow { color: #658173; font-size: 12px; margin-bottom: 3px; }
h1 { font-size: 26px; letter-spacing: -.5px; color: #193e32; margin: 0; }
.page-header p { color: #61766c; margin: 6px 0 0; }
.search-bar { display: flex; align-items: center; gap: 10px; background: white; border: 1px solid #d8e4de; border-radius: 12px; padding: 12px; }
.search-bar .n-input { max-width: 520px; }
.total { color: #61766c; font-size: 12px; white-space: nowrap; margin-left: auto; }
.environment-list { display: flex; flex-direction: column; gap: 12px; min-height: 80px; }
.environment-card { display: flex; align-items: center; gap: 26px; background: white; border: 1px solid #d6e1db; border-radius: 12px; padding: 20px; }
.environment-info { flex: 1; min-width: 160px; }
.environment-name { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.environment-name a { color: #193e32; font-size: 17px; font-weight: 650; text-decoration: none; overflow-wrap: anywhere; }
.environment-name a:hover { color: #17664f; text-decoration: underline; }
.environment-info p { font-size: 12px; color: #61766c; margin: 6px 0 0; overflow-wrap: anywhere; }
.counts { display: flex; gap: 26px; margin: 0; flex: none; }
.counts dt { color: #708177; font-size: 12px; }
.counts dd { color: #193e32; font-size: 23px; font-weight: 600; margin: 2px 0 0; font-variant-numeric: tabular-nums; }
.counts dd.pending { color: #b57817; }
.environment-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 10px; }
.environment-actions a { text-decoration: none; }
.sort-actions { display: flex; gap: 2px; }
.pagination { display: flex; justify-content: flex-end; overflow-x: auto; padding-bottom: 3px; }
@media (max-width: 1100px) { .environment-card { flex-wrap: wrap; gap: 16px; } .environment-actions { flex-basis: 100%; padding-top: 12px; border-top: 1px solid #edf2ee; } .sort-actions { margin-left: auto; } }
@media (max-width: 650px) { .environment-card { padding: 16px; } .counts { gap: 18px; } .counts dd { font-size: 21px; } .environment-info { flex-basis: 100%; } .search-bar { flex-wrap: wrap; } .search-bar .n-input { flex: 1; min-width: 150px; } .total { flex-basis: 100%; } .environment-actions { gap: 12px; } h1 { font-size: 23px; } }
</style>
