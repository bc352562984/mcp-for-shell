<script setup lang="ts">
import { computed, h, onMounted, ref } from 'vue';
import {
  NButton,
  NDataTable,
  NModal,
  NCard,
  NForm,
  NFormItem,
  NInput,
  NSelect,
  NSpace,
  NTag,
  NAlert,
  NCode,
  NPopconfirm,
  NText,
  useMessage,
  type DataTableColumns,
} from 'naive-ui';
import { api, fmtTime, type Server, type Token } from '../api';

const message = useMessage();
const tokens = ref<Token[]>([]);
const servers = ref<Server[]>([]);
const serverOptions = computed(() => servers.value.map((s) => ({ label: s.name, value: s.name })));

async function load() {
  [tokens.value, servers.value] = await Promise.all([api<Token[]>('GET', '/api/tokens'), api<Server[]>('GET', '/api/servers')]);
}
onMounted(load);

const showCreate = ref(false);
const newName = ref('');
const newScope = ref<string[]>([]);
const created = ref<string | null>(null);

async function create() {
  try {
    const r = await api<{ token: string }>('POST', '/api/tokens', { name: newName.value, serverScope: newScope.value.length ? newScope.value : null });
    created.value = r.token;
    newName.value = '';
    newScope.value = [];
    await load();
  } catch (err) {
    message.error((err as Error).message);
  }
}

const editing = ref<Token | null>(null);
const editScope = ref<string[]>([]);
function openScope(t: Token) {
  editing.value = t;
  editScope.value = t.serverScope ?? [];
}
async function saveScope() {
  if (!editing.value) return;
  await api('PUT', `/api/tokens/${editing.value.id}`, { serverScope: editScope.value.length ? editScope.value : null });
  editing.value = null;
  message.success('已更新，使用该令牌的会话需要重新连接');
  await load();
}

async function revoke(t: Token) {
  await api('POST', `/api/tokens/${t.id}/revoke`);
  message.success('已吊销');
  await load();
}
async function remove(t: Token) {
  await api('DELETE', `/api/tokens/${t.id}`);
  await load();
}

const mcpUrl = `${location.origin}/mcp`;
const snippet = computed(() =>
  created.value ? `claude mcp add --transport http mcp-shell ${mcpUrl} --header "Authorization: Bearer ${created.value}"` : '',
);

const columns: DataTableColumns<Token> = [
  { title: '名称', key: 'name' },
  { title: '前缀', key: 'prefix', render: (t) => h('span', { class: 'mono' }, t.prefix + '…') },
  {
    title: '可访问服务器',
    key: 'scope',
    render: (t) =>
      t.serverScope
        ? h(NSpace, { size: 4 }, () => t.serverScope!.map((n) => h(NTag, { size: 'small', bordered: false }, () => n)))
        : h(NText, { depth: 3 }, () => '全部'),
  },
  { title: '状态', key: 'revoked', render: (t) => (t.revoked ? h(NTag, { size: 'small', type: 'error' }, () => '已吊销') : h(NTag, { size: 'small', type: 'success' }, () => '有效')) },
  { title: '创建时间', key: 'createdAt', render: (t) => fmtTime(t.createdAt) },
  { title: '最近使用', key: 'lastUsedAt', render: (t) => fmtTime(t.lastUsedAt) },
  {
    title: '操作',
    key: 'actions',
    render: (t) =>
      h(NSpace, { size: 4 }, () => [
        !t.revoked ? h(NButton, { size: 'small', onClick: () => openScope(t) }, () => '权限') : null,
        !t.revoked
          ? h(
              NPopconfirm,
              { onPositiveClick: () => revoke(t) },
              { trigger: () => h(NButton, { size: 'small', type: 'warning', ghost: true }, () => '吊销'), default: () => '吊销后立即失效，确认？' },
            )
          : h(NButton, { size: 'small', type: 'error', ghost: true, onClick: () => remove(t) }, () => '删除'),
      ]),
  },
];
</script>

<template>
  <NSpace vertical :size="12">
    <NSpace justify="space-between">
      <NText depth="3">每个 MCP 客户端使用独立令牌，可按服务器限制访问范围。</NText>
      <NButton type="primary" @click="(showCreate = true), (created = null)">创建令牌</NButton>
    </NSpace>
    <NDataTable :columns="columns" :data="tokens" :row-key="(r: Token) => r.id" />
  </NSpace>

  <NModal v-model:show="showCreate">
    <NCard title="创建 API 令牌" style="width: 600px" closable @close="showCreate = false">
      <template v-if="!created">
        <NForm label-placement="top">
          <NFormItem label="名称" required>
            <NInput v-model:value="newName" placeholder="例如 claude-code-laptop" />
          </NFormItem>
          <NFormItem label="可访问服务器（留空为全部）">
            <NSelect v-model:value="newScope" multiple :options="serverOptions" clearable />
          </NFormItem>
        </NForm>
      </template>
      <NSpace v-else vertical>
        <NAlert type="warning" :show-icon="false">令牌只显示这一次，请立即复制保存。</NAlert>
        <NCode :code="created" word-wrap class="mono" />
        <NText depth="3">Claude Code 接入命令：</NText>
        <NCode :code="snippet" language="bash" word-wrap />
      </NSpace>
      <template #footer>
        <NSpace justify="end">
          <NButton v-if="!created" type="primary" :disabled="!newName" @click="create">创建</NButton>
          <NButton v-else @click="showCreate = false">完成</NButton>
        </NSpace>
      </template>
    </NCard>
  </NModal>

  <NModal :show="!!editing" @update:show="(v: boolean) => !v && (editing = null)">
    <NCard v-if="editing" :title="`令牌权限：${editing.name}`" style="width: 480px">
      <NSelect v-model:value="editScope" multiple :options="serverOptions" clearable placeholder="留空为全部服务器" />
      <template #footer>
        <NSpace justify="end">
          <NButton @click="editing = null">取消</NButton>
          <NButton type="primary" @click="saveScope">保存</NButton>
        </NSpace>
      </template>
    </NCard>
  </NModal>
</template>
