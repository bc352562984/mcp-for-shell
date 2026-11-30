<script setup lang="ts">
import { computed, h, onMounted, reactive, ref } from 'vue';
import { NButton, NDataTable, NDatePicker, NInput, NSelect, NSpace, NTag, NText, NTooltip, type DataTableColumns } from 'naive-ui';
import { api, fmtDuration, fmtTime, statusLabel, statusType, type Server } from '../api';

interface Row {
  id: number;
  ts: number;
  source: string;
  token_name: string | null;
  server_name: string | null;
  kind: string;
  action: string;
  command: string | null;
  path: string | null;
  status: string;
  exit_code: number | null;
  duration_ms: number | null;
  summary: string | null;
  error: string | null;
  batch_id: string | null;
  task_id: string | null;
  used_sudo: number;
}

const servers = ref<Server[]>([]);
const rows = ref<Row[]>([]);
const total = ref(0);
const loading = ref(false);
const filters = reactive({
  serverId: null as number | null,
  status: null as string | null,
  kind: null as string | null,
  q: '',
  range: null as [number, number] | null,
});
const pagination = reactive({ page: 1, pageSize: 50 });

const kindLabel: Record<string, string> = { exec: '命令', batch: '批量', task: '后台任务', file: '文件', manage: '服务器管理' };

function queryString(extra: Record<string, string | number> = {}) {
  const p = new URLSearchParams();
  if (filters.serverId) p.set('serverId', String(filters.serverId));
  if (filters.status) p.set('status', filters.status);
  if (filters.kind) p.set('kind', filters.kind);
  if (filters.q) p.set('q', filters.q);
  if (filters.range) {
    p.set('from', String(filters.range[0]));
    p.set('to', String(filters.range[1] + 86400_000 - 1));
  }
  for (const [k, v] of Object.entries(extra)) p.set(k, String(v));
  return p.toString();
}

async function load() {
  loading.value = true;
  try {
    const r = await api<{ total: number; rows: Row[] }>('GET', `/api/audit?${queryString({ page: pagination.page, pageSize: pagination.pageSize })}`);
    rows.value = r.rows;
    total.value = r.total;
  } finally {
    loading.value = false;
  }
}

function search() {
  pagination.page = 1;
  void load();
}

onMounted(async () => {
  servers.value = await api<Server[]>('GET', '/api/servers');
  await load();
});

const serverOptions = computed(() => servers.value.map((s) => ({ label: s.name, value: s.id })));
const statusOptions = Object.entries(statusLabel)
  .filter(([k]) => k !== 'waiting_sudo')
  .map(([value, label]) => ({ label, value }));
const kindOptions = Object.entries(kindLabel).map(([value, label]) => ({ label, value }));

const columns: DataTableColumns<Row> = [
  { title: '时间', key: 'ts', width: 160, render: (r) => fmtTime(r.ts) },
  { title: '服务器', key: 'server_name', width: 120 },
  { title: '来源', key: 'token_name', width: 120, render: (r) => r.token_name ?? (r.source === 'panel' ? '面板' : '-') },
  { title: '类型', key: 'kind', width: 80, render: (r) => kindLabel[r.kind] ?? r.kind },
  {
    title: '命令 / 路径',
    key: 'command',
    render: (r) =>
      h('div', [
        h('span', { class: 'mono' }, r.command ?? `${r.action} ${r.path ?? ''}`),
        r.used_sudo ? h(NTag, { size: 'tiny', type: 'warning', bordered: false, style: 'margin-left:6px' }, () => 'sudo') : null,
      ]),
  },
  {
    title: '状态',
    key: 'status',
    width: 90,
    render: (r) => {
      const tag = h(NTag, { size: 'small', type: statusType(r.status), bordered: false }, () => statusLabel[r.status] ?? r.status);
      return r.error ? h(NTooltip, null, { trigger: () => tag, default: () => r.error }) : tag;
    },
  },
  { title: '退出码', key: 'exit_code', width: 70, render: (r) => r.exit_code ?? '-' },
  { title: '耗时', key: 'duration_ms', width: 80, render: (r) => fmtDuration(r.duration_ms) },
];

const expand = {
  type: 'expand' as const,
  renderExpand: (r: Row) =>
    h('div', { style: 'display:flex;flex-direction:column;gap:6px' }, [
      r.error ? h(NText, { type: 'error' }, () => `错误：${r.error}`) : null,
      r.batch_id ? h(NText, { depth: 3 }, () => `批次：${r.batch_id}`) : null,
      r.task_id ? h(NText, { depth: 3 }, () => `任务：${r.task_id}`) : null,
      h('pre', { class: 'output' }, r.summary || '(无输出摘要)'),
    ]),
};

function exportCsv() {
  window.open(`/api/audit/export.csv?${queryString()}`, '_blank');
}
</script>

<template>
  <NSpace vertical :size="12">
    <NSpace>
      <NSelect v-model:value="filters.serverId" :options="serverOptions" placeholder="服务器" clearable style="width: 160px" />
      <NSelect v-model:value="filters.kind" :options="kindOptions" placeholder="类型" clearable style="width: 120px" />
      <NSelect v-model:value="filters.status" :options="statusOptions" placeholder="状态" clearable style="width: 120px" />
      <NDatePicker v-model:value="filters.range" type="daterange" clearable />
      <NInput v-model:value="filters.q" placeholder="搜索命令、路径、输出摘要" clearable style="width: 240px" @keyup.enter="search" />
      <NButton type="primary" @click="search">查询</NButton>
      <NButton @click="exportCsv">导出 CSV</NButton>
    </NSpace>
    <NDataTable
      remote
      :columns="[expand, ...columns]"
      :data="rows"
      :loading="loading"
      :row-key="(r: Row) => r.id"
      :pagination="{
        page: pagination.page,
        pageSize: pagination.pageSize,
        itemCount: total,
        showSizePicker: true,
        pageSizes: [20, 50, 100, 200],
        prefix: () => `共 ${total} 条`,
      }"
      @update:page="(p: number) => ((pagination.page = p), load())"
      @update:page-size="(s: number) => ((pagination.pageSize = s), (pagination.page = 1), load())"
    />
  </NSpace>
</template>
