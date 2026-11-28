<script setup lang="ts">
import { h, nextTick, onMounted, onUnmounted, ref } from 'vue';
import { NButton, NDataTable, NDrawer, NDrawerContent, NSpace, NTag, NText, NPopconfirm, useMessage, type DataTableColumns } from 'naive-ui';
import { RouterLink } from 'vue-router';
import { api, fmtDuration, fmtTime, statusLabel, statusType, type TaskView } from '../api';

const message = useMessage();
const tasks = ref<TaskView[]>([]);

async function load() {
  tasks.value = await api<TaskView[]>('GET', '/api/tasks');
}

let listTimer: number | undefined;
onMounted(() => {
  void load();
  listTimer = window.setInterval(load, 3000);
});
onUnmounted(() => {
  clearInterval(listTimer);
  clearInterval(outTimer);
});

async function kill(t: TaskView) {
  await api('POST', `/api/tasks/${t.id}/kill`);
  message.success('已发送终止信号');
  await load();
}

// ---------- live output ----------
const viewing = ref<TaskView | null>(null);
const output = ref('');
const outEl = ref<HTMLPreElement>();
let offset = 0;
let outTimer: number | undefined;

async function pollOutput() {
  if (!viewing.value) return;
  const r = await api<{ task: TaskView; text: string; next: number }>('GET', `/api/tasks/${viewing.value.id}?since=${offset}`);
  viewing.value = r.task;
  if (r.text) {
    const atBottom = outEl.value ? outEl.value.scrollHeight - outEl.value.scrollTop - outEl.value.clientHeight < 40 : true;
    output.value += r.text;
    offset = r.next;
    if (atBottom) await nextTick(() => outEl.value && (outEl.value.scrollTop = outEl.value.scrollHeight));
  }
  if (r.task.finishedAt) clearInterval(outTimer);
}

function openOutput(t: TaskView) {
  viewing.value = t;
  output.value = '';
  offset = 0;
  clearInterval(outTimer);
  void pollOutput();
  outTimer = window.setInterval(pollOutput, 1000);
}

function closeOutput() {
  clearInterval(outTimer);
  viewing.value = null;
}

const stateTag = (t: TaskView) => h(NTag, { size: 'small', type: statusType(t.state), bordered: false }, () => statusLabel[t.state] ?? t.state);

const columns: DataTableColumns<TaskView> = [
  { title: '任务', key: 'id', width: 130, render: (t) => h('span', { class: 'mono' }, t.id) },
  { title: '服务器', key: 'serverName', width: 120 },
  { title: '命令', key: 'command', ellipsis: { tooltip: true }, render: (t) => h('span', { class: 'mono' }, t.command) },
  {
    title: '状态',
    key: 'state',
    width: 150,
    render: (t) =>
      t.sudoRequest
        ? h(NSpace, { size: 4 }, () => [stateTag(t), h(RouterLink, { to: `/sudo/${t.sudoRequest!.id}` }, () => '输入密码')])
        : stateTag(t),
  },
  { title: '退出码', key: 'exitCode', width: 70, render: (t) => t.exitCode ?? '-' },
  { title: '开始', key: 'startedAt', width: 160, render: (t) => fmtTime(t.startedAt) },
  { title: '耗时', key: 'elapsed', width: 80, render: (t) => fmtDuration((t.finishedAt ?? Date.now()) - t.startedAt) },
  { title: '来源', key: 'tokenName', width: 110, render: (t) => t.tokenName ?? '-' },
  {
    title: '操作',
    key: 'actions',
    width: 150,
    render: (t) =>
      h(NSpace, { size: 4 }, () => [
        h(NButton, { size: 'small', onClick: () => openOutput(t) }, () => '输出'),
        !t.finishedAt
          ? h(
              NPopconfirm,
              { onPositiveClick: () => kill(t) },
              { trigger: () => h(NButton, { size: 'small', type: 'error', ghost: true }, () => '终止'), default: () => '终止该任务？' },
            )
          : null,
      ]),
  },
];
</script>

<template>
  <NSpace vertical :size="12">
    <NText depth="3">后台任务保存在内存中，结束 2 小时后清除；服务重启会中断运行中的任务。完整记录见“执行记录”。</NText>
    <NDataTable :columns="columns" :data="tasks" :row-key="(r: TaskView) => r.id" />
  </NSpace>

  <NDrawer :show="!!viewing" :width="760" @update:show="(v: boolean) => !v && closeOutput()">
    <NDrawerContent v-if="viewing" :title="`${viewing.serverName} · ${viewing.id}`" closable>
      <NSpace vertical>
        <div class="mono">$ {{ viewing.command }}</div>
        <NSpace>
          <NTag size="small" :type="statusType(viewing.state)" :bordered="false">{{ statusLabel[viewing.state] ?? viewing.state }}</NTag>
          <NText v-if="viewing.exitCode !== null" depth="3">exit {{ viewing.exitCode }}</NText>
          <NText v-if="viewing.error" type="error">{{ viewing.error }}</NText>
        </NSpace>
        <pre ref="outEl" class="output" style="max-height: 75vh; min-height: 300px">{{ output || '(暂无输出)' }}</pre>
      </NSpace>
    </NDrawerContent>
  </NDrawer>
</template>
