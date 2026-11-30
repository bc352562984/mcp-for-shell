<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { NCheckbox, NInput, NRadio, NRadioGroup } from 'naive-ui';
import type { Server, ServerEnvironment } from '../api';
import { useGroupPages } from '../groupPages';
import GroupPagination from './GroupPagination.vue';

const scope = defineModel<string[] | null>({ required: true });
const props = defineProps<{ servers: Server[]; environments: ServerEnvironment[]; savedScope?: string[] | null; preview?: boolean }>();
const search = ref('');
const query = computed(() => search.value.trim().toLowerCase());
const activeId = ref<number | null>(null);
const { pageFor, setPage, resetPages } = useGroupPages();
const selected = computed(() => new Set(scope.value ?? []));
let lastSelection: string[] = [];
function setMode(mode: string) {
  if (mode === 'all') {
    lastSelection = [...(scope.value ?? [])];
    scope.value = null;
  } else {
    scope.value = [...lastSelection];
  }
  search.value = '';
}
interface Member { name: string; address: string; enabled: boolean }
interface Group { id: number; name: string; members: Member[] }
const groups = computed(() => {
  const byId = new Map<number, Group>();
  for (const env of props.environments) byId.set(env.id, { ...env, members: [] });
  const registered = new Set<string>();
  for (const s of props.servers) {
    registered.add(s.name);
    if (props.preview && !selected.value.has(s.name)) continue;
    const id = s.environmentId ?? 0;
    const group: Group = byId.get(id) ?? { id, name: s.environment ?? '未分组', members: [] };
    group.members.push({ name: s.name, address: `${s.username}@${s.host}:${s.port}`, enabled: s.enabled });
    byId.set(id, group);
  }
  const missing: Group = { id: -1, name: '未登记的授权名称', members: [] };
  for (const name of new Set(props.savedScope ?? [])) {
    if (!registered.has(name)) missing.members.push({ name, address: '', enabled: true });
  }
  return [...byId.values(), missing].filter(g => g.members.length);
});
const matches = computed(() => groups.value.flatMap(g => {
  const members = g.name.toLowerCase().includes(query.value) ? g.members : g.members.filter(m =>
    m.name.toLowerCase().includes(query.value) || m.address.toLowerCase().includes(query.value));
  if (!members.length) return [];
  return [{ ...g, total: g.members.length, members, count: countSelected(members) }];
}));
const active = computed(() => matches.value.find(g => g.id === activeId.value) ?? matches.value[0]);
const page = computed(() => pageFor(active.value?.id ?? 0, active.value?.members.length ?? 0));
const items = computed(() => active.value?.members.slice(page.value.start, page.value.end) ?? []);
const pageCount = computed(() => countSelected(items.value));
watch(query, resetPages);
function countSelected(members: Member[]) {
  return members.reduce((count, m) => count + Number(selected.value.has(m.name)), 0);
}
function toggle(members: Member[], on: boolean) {
  if (props.preview || scope.value === null) return;
  const next = new Set(selected.value);
  for (const m of members) {
    if (on) next.add(m.name);
    else next.delete(m.name);
  }
  scope.value = [...next];
}
</script>

<template>
  <div class="server-scope">
    <NRadioGroup v-if="!preview" :value="scope === null ? 'all' : 'selected'" aria-label="服务器授权范围" @update:value="setMode">
      <NRadio value="all">全部服务器</NRadio><NRadio value="selected">按环境选择</NRadio>
    </NRadioGroup>
    <template v-if="scope !== null">
      <NInput v-model:value="search" size="small" clearable aria-label="搜索授权服务器" placeholder="搜索环境、服务器名称或 SSH 地址" />
      <div v-if="active" class="scope-browser">
        <aside class="scope-groups" aria-label="授权环境">
          <div v-for="g in matches" :key="g.id" class="scope-group" :class="{ active: g.id === active.id }">
            <NCheckbox v-if="!preview" :aria-label="query ? `选择${g.name}的搜索结果` : `选择整个${g.name}`"
              :checked="g.count === g.members.length" :indeterminate="g.count > 0 && g.count < g.members.length" @update:checked="v => toggle(g.members, v)" />
            <button type="button" :aria-label="`查看${g.name}`" :aria-pressed="active.id === g.id" @click="activeId = g.id">
              <strong>{{ g.name }}</strong><small>{{ g.members.length === g.total ? g.total : `${g.members.length}/${g.total}` }} 台</small>
            </button>
          </div>
        </aside>
        <section class="scope-members" :aria-label="active.name">
          <header class="members-head">
            <strong>{{ active.name }}</strong>
            <NCheckbox v-if="!preview" aria-label="选择本页" :checked="pageCount === items.length" :indeterminate="pageCount > 0 && pageCount < items.length" @update:checked="v => toggle(items, v)">本页</NCheckbox>
          </header>
          <ul :key="`${active.id}-${page.number}-${page.size}-${query}`" class="member-list">
            <li v-for="m in items" :key="m.name">
              <NCheckbox v-if="!preview" :aria-label="`授权 ${m.name}`" :checked="selected.has(m.name)" @update:checked="v => toggle([m], v)">{{ m.name }}</NCheckbox>
              <strong v-else>{{ m.name }}</strong>
              <small :title="m.address">{{ m.enabled ? m.address : '已停用' }}</small>
            </li>
          </ul>
          <GroupPagination :page="page" :label="`${active.name}授权分页`" @change="(n, size) => active && setPage(active.id, n, size)" />
        </section>
      </div>
      <p v-else class="scope-empty">{{ query ? '没有匹配的服务器' : '暂无可选服务器' }}</p>
      <p class="scope-count" aria-live="polite">已{{ preview ? '授权' : '选' }} {{ scope.length }} 台<span v-if="!preview"> · {{ query ? '环境复选框选择全部匹配项' : '环境复选框选择组内所有页' }}</span></p>
    </template>
  </div>
</template>

<style scoped>
.server-scope { display: grid; width: 100%; min-width: 0; gap: 9px; color: #193e32; }
.scope-browser { display: grid; grid-template-columns: minmax(128px, 27%) minmax(0, 1fr); border: 1px solid #d6e2dc; border-radius: 8px; overflow: hidden; }
.scope-groups { display: flex; flex-direction: column; gap: 3px; padding: 7px; background: #f3f7f4; border-right: 1px solid #dbe6df; min-width: 0; max-height: 350px; overflow: auto; }
.scope-group { display: flex; align-items: center; gap: 7px; padding-left: 7px; border-radius: 5px; }
.scope-group.active { background: #deeee2; }
.scope-group button { display: grid; gap: 2px; flex: 1; min-width: 0; text-align: left; border: 0; padding: 7px 5px 7px 0; background: transparent; color: inherit; font: inherit; cursor: pointer; }
.scope-group strong { overflow-wrap: anywhere; font-size: 13px; }
.scope-group small, .member-list small, .scope-count, .scope-empty { color: #526a60; font-size: 12px; }
.scope-members { min-width: 0; }
.members-head, .member-list li { display: flex; align-items: center; justify-content: space-between; gap: 10px; }
.members-head { padding: 9px 12px; border-bottom: 1px solid #e2ebe5; }
.member-list { list-style: none; padding: 0 12px; margin: 0; max-height: 224px; overflow: auto; scrollbar-gutter: stable; }
.member-list li { min-height: 31px; border-bottom: 1px solid #f0f3f1; font-size: 13px; }
.member-list li > :first-child { min-width: 0; overflow-wrap: anywhere; }
.member-list small { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; text-align: right; }
.scope-count, .scope-empty { margin: 0; }
.scope-empty { text-align: center; padding: 14px 8px; }
@media (max-width: 570px) { .scope-browser { grid-template-columns: minmax(0,1fr); } .scope-groups { flex-direction: row; overflow-x: auto; border-right: 0; border-bottom: 1px solid #dbe6df; } .scope-group { flex: none; } .scope-group button { padding-right: 8px; } }
</style>
