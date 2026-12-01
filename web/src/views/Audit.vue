<script setup lang="ts">
import { computed, h, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';
import { NButton, NDataTable, NDatePicker, NInput, NSelect, NSpace, NTag, NText, NTooltip, useDialog, useMessage, type DataTableColumns, type DataTableRowKey, type DialogReactive } from 'naive-ui';
import { api, ApiError, fmtDuration, fmtTime, statusLabel, statusType, type Server } from '../api';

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
const checkedIds = ref<number[]>([]);
const deleting = ref(false);
const confirming = ref(false);
const busy = computed(() => deleting.value || confirming.value);
const dialog = useDialog();
const message = useMessage();
let latestLoad = 0;
let disposed = false;
let activeDialog: DialogReactive | null = null;
const filters = reactive({
  serverId: null as number | null,
  status: null as string | null,
  kind: null as string | null,
  q: '',
  range: null as [number, number] | null,
});
const pagination = reactive({ page: 1, pageSize: 50 });
watch(filters, () => { checkedIds.value = []; }, { flush: 'sync' });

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
  if (disposed) return;
  const request = ++latestLoad;
  loading.value = true;
  checkedIds.value = [];
  try {
    const r = await api<{ total: number; rows: Row[] }>('GET', `/api/audit?${queryString({ page: pagination.page, pageSize: pagination.pageSize })}`);
    if (request !== latestLoad) return;
    total.value = r.total;
    const lastPage = Math.max(1, Math.ceil(r.total / pagination.pageSize));
    if (pagination.page > lastPage) {
      pagination.page = lastPage;
      await load();
      return;
    }
    rows.value = r.rows;
  } catch (err) {
    if (request === latestLoad) message.error(`加载执行记录失败：${(err as Error).message}`);
  } finally {
    if (request === latestLoad) loading.value = false;
  }
}

function search() {
  if (busy.value) return;
  pagination.page = 1;
  void load();
}

onMounted(async () => {
  void load();
  try {
    servers.value = await api<Server[]>('GET', '/api/servers');
  } catch (err) {
    message.error(`加载服务器列表失败：${(err as Error).message}`);
  }
});

onBeforeUnmount(() => {
  disposed = true;
  latestLoad++;
  activeDialog?.destroy();
  activeDialog = null;
});

function isRunning(row: Row) {
  return row.status === 'running' || row.status === 'waiting_sudo';
}

function updateSelection(keys: DataTableRowKey[]) {
  if (busy.value || loading.value) return;
  // Keep selection on the displayed page, even if the table retains old keys.
  const selected = new Set(keys);
  checkedIds.value = rows.value.filter(row => !isRunning(row) && selected.has(row.id)).map(row => row.id);
}

function confirmDelete(row?: Row) {
  if (busy.value || loading.value) return;
  const selected = row ? [row] : rows.value.filter(item => checkedIds.value.includes(item.id));
  const targets = selected.filter(item => !isRunning(item));
  if (!targets.length) return;
  const ids = targets.map(item => item.id);
  const targetDescription = row
    ? `删除 ${fmtTime(row.ts)} 的执行记录 #${row.id}${row.server_name ? `（${row.server_name}）` : ''}？`
    : `删除当前页选中的 ${ids.length} 条执行记录？`;
  confirming.value = true;
  const prompt = dialog.warning({
    title: '删除执行记录',
    content: `${targetDescription}记录和输出摘要将永久删除，相关统计会随之更新，无法恢复。`,
    positiveText: '确认删除',
    negativeText: '取消',
    positiveButtonProps: { type: 'error' },
    maskClosable: false,
    closeOnEsc: false,
    onClose: () => !deleting.value,
    onNegativeClick: () => !deleting.value,
    onAfterLeave: () => {
      confirming.value = false;
      activeDialog = null;
    },
    onPositiveClick: async () => {
      if (deleting.value || disposed) return false;
      deleting.value = true;
      prompt.loading = true;
      prompt.negativeButtonProps = { disabled: true };
      prompt.closable = false;
      try {
        const result = row
          ? await api<{ deleted: number }>('DELETE', `/api/audit/${ids[0]}`)
          : await api<{ deleted: number }>('POST', '/api/audit/delete', { ids });
        message.success(result.deleted ? `已删除 ${result.deleted} 条执行记录` : '所选记录已不存在，列表已刷新');
      } catch (err) {
        if (err instanceof ApiError && err.status === 404) message.info('该记录已不存在，列表已刷新');
        else message.error(`删除失败：${(err as Error).message}`);
      } finally {
        await load();
        deleting.value = false;
        prompt.loading = false;
      }
    },
  });
  activeDialog = prompt;
}

function changePage(page: number) {
  if (busy.value) return;
  pagination.page = page;
  void load();
}

function changePageSize(size: number) {
  if (busy.value) return;
  pagination.pageSize = size;
  search();
}

const serverOptions = computed(() => servers.value.map((s) => ({ label: s.name, value: s.id })));
const statusOptions = Object.entries(statusLabel)
  .filter(([k]) => k !== 'waiting_sudo')
  .map(([value, label]) => ({ label, value }));
const kindOptions = Object.entries(kindLabel).map(([value, label]) => ({ label, value }));

const columns: DataTableColumns<Row> = [
  { type: 'selection', disabled: (row) => isRunning(row) || loading.value || busy.value },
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
  {
    title: '操作',
    key: 'actions',
    width: 80,
    render: (row) => h(NButton, {
      size: 'small',
      type: 'error',
      ghost: true,
      disabled: isRunning(row) || loading.value || busy.value,
      onClick: () => confirmDelete(row),
    }, () => '删除'),
  },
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
      <NSelect v-model:value="filters.serverId" :disabled="busy" :options="serverOptions" placeholder="服务器" clearable style="width: 160px" />
      <NSelect v-model:value="filters.kind" :disabled="busy" :options="kindOptions" placeholder="类型" clearable style="width: 120px" />
      <NSelect v-model:value="filters.status" :disabled="busy" :options="statusOptions" placeholder="状态" clearable style="width: 120px" />
      <NDatePicker v-model:value="filters.range" :disabled="busy" type="daterange" clearable />
      <NInput v-model:value="filters.q" :disabled="busy" placeholder="搜索命令、路径、输出摘要" clearable style="width: 240px" @keyup.enter="search" />
      <NButton type="primary" :disabled="busy" :loading="loading" @click="search">查询</NButton>
      <NButton @click="exportCsv">导出 CSV</NButton>
    </NSpace>
    <NSpace align="center">
      <NButton type="error" ghost :disabled="!checkedIds.length || loading || busy" :loading="deleting" @click="confirmDelete()">删除选中（{{ checkedIds.length }}）</NButton>
      <NText depth="3">仅选择当前页记录；运行中的记录暂不可删除。</NText>
    </NSpace>
    <NDataTable
      remote
      :columns="[expand, ...columns]"
      :data="rows"
      :loading="loading"
      :checked-row-keys="checkedIds"
      :row-key="(r: Row) => r.id"
      :pagination="{
        page: pagination.page,
        pageSize: pagination.pageSize,
        itemCount: total,
        showSizePicker: true,
        pageSizes: [20, 50, 100, 200],
        disabled: busy || loading,
        prefix: () => `共 ${total} 条`,
      }"
      @update:checked-row-keys="updateSelection"
      @update:page="changePage"
      @update:page-size="changePageSize"
    />
  </NSpace>
</template>
