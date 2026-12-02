<script setup lang="ts">
import { computed, h, onBeforeUnmount, onMounted, ref } from 'vue';
import {
  NButton,
  NDataTable,
  NModal,
  NCard,
  NForm,
  NFormItem,
  NInput,
  NSpace,
  NTag,
  NAlert,
  NCode,
  NPopconfirm,
  NText,
  useMessage,
  type DataTableColumns,
} from 'naive-ui';
import { api, fmtTime, type Token, type ToolCatalogEntry } from '../api';
import ToolScopePicker from '../components/ToolScopePicker.vue';
import ServerScopePicker from '../components/ServerScopePicker.vue';

const message = useMessage();
type TokenSummary = Omit<Token, 'serverScope'> & { allServers: boolean; serverScopeCount: number | null };
const tokens = ref<TokenSummary[]>([]);
const preview = ref<TokenSummary | null>(null);
const catalog = ref<ToolCatalogEntry[]>([]);
const loading = ref(false);
const loadingScope = ref<number | null>(null);
let disposed = false;
let scopeRequest = 0;
let listRequest = 0;

async function load() {
  if (disposed) return;
  const request = ++listRequest;
  loading.value = true;
  try {
    const [records, tools] = await Promise.all([
      api<TokenSummary[]>('GET', '/api/tokens?summary=true'),
      api<ToolCatalogEntry[]>('GET', '/api/tools'),
    ]);
    if (disposed || request !== listRequest) return;
    tokens.value = records;
    catalog.value = tools;
  } catch (err) {
    if (!disposed && request === listRequest) message.error(`加载令牌失败：${(err as Error).message}`);
  } finally { if (request === listRequest) loading.value = false; }
}
onMounted(load);
onBeforeUnmount(() => { disposed = true; scopeRequest++; });

const toolLabel = (key: string) => catalog.value.find((e) => e.key === key)?.label ?? key;

const showCreate = ref(false);
const newName = ref('');
const newScope = ref<string[] | null>(null);
const creating = ref(false);
const newScopeBusy = ref(false);
const newTools = ref<string[] | null>(null);
const created = ref<string | null>(null);

function openCreate() {
  scopeRequest++;
  loadingScope.value = null;
  newName.value = '';
  newScope.value = null;
  newTools.value = null;
  created.value = null;
  showCreate.value = true;
}

async function create() {
  if (creating.value || newScopeBusy.value || !newName.value.trim()) return;
  creating.value = true;
  try {
    const r = await api<{ token: string }>('POST', '/api/tokens', {
      name: newName.value,
      serverScope: newScope.value,
      toolScope: newTools.value,
    });
    created.value = r.token;
    await load();
  } catch (err) {
    message.error((err as Error).message);
  } finally {
    creating.value = false;
  }
}

const editing = ref<Token | null>(null);
const editScope = ref<string[] | null>(null);
const saving = ref(false);
const editScopeBusy = ref(false);
const editTools = ref<string[] | null>(null);
async function openScope(t: TokenSummary) {
  const request = ++scopeRequest;
  loadingScope.value = t.id;
  try {
    const token = await api<Token>('GET', `/api/tokens/${t.id}`);
    if (disposed || request !== scopeRequest) return;
    editing.value = token;
    editScope.value = token.serverScope === null ? null : [...token.serverScope];
    editTools.value = token.toolScope === null ? null : [...token.toolScope];
  } catch (err) {
    if (!disposed && request === scopeRequest) message.error((err as Error).message);
  } finally { if (request === scopeRequest) loadingScope.value = null; }
}
async function saveScope() {
  if (!editing.value || saving.value || editScopeBusy.value) return;
  saving.value = true;
  try {
    await api('PUT', `/api/tokens/${editing.value.id}`, {
      serverScope: editScope.value,
      toolScope: editTools.value,
    });
    editing.value = null;
    message.success('已更新，使用该令牌的会话需要重新连接');
    await load();
  } catch (err) {
    message.error((err as Error).message);
  } finally {
    saving.value = false;
  }
}

async function revoke(t: TokenSummary) {
  await api('POST', `/api/tokens/${t.id}/revoke`);
  message.success('已吊销');
  await load();
}
async function remove(t: TokenSummary) {
  await api('DELETE', `/api/tokens/${t.id}`);
  await load();
}

const mcpUrl = `${location.origin}/mcp`;
const snippet = computed(() =>
  created.value ? `claude mcp add --transport http mcp-shell ${mcpUrl} --header "Authorization: Bearer ${created.value}"` : '',
);

const columns: DataTableColumns<TokenSummary> = [
  { title: '名称', key: 'name' },
  { title: '前缀', key: 'prefix', render: (t) => h('span', { class: 'mono' }, t.prefix + '…') },
  {
    title: '可访问服务器',
    key: 'scope',
    render: (t) => {
      if (t.allServers === true) return h(NText, { depth: 3 }, () => '全部');
      const count = t.serverScopeCount ?? 0;
      if (count === 0) return h(NText, { depth: 3 }, () => '无服务器权限');
      return h(NButton, { text: true, type: 'primary', onClick: () => { preview.value = t; } }, () => `查看已授权的 ${count} 台`);
    },
  },
  {
    title: '可用工具',
    key: 'tools',
    render: (t) =>
      t.toolScope
        ? h(NSpace, { size: 4 }, () =>
            t.toolScope!.length
              ? t.toolScope!.map((k) =>
                  h(NTag, { size: 'small', bordered: false, type: k === 'manage_servers' ? 'warning' : 'default' }, () => toolLabel(k)),
                )
              : [h(NText, { depth: 3 }, () => '仅环境与服务器查询')],
          )
        : h(NText, { depth: 3 }, () => '默认'),
  },
  { title: '状态', key: 'revoked', render: (t) => (t.revoked ? h(NTag, { size: 'small', type: 'error' }, () => '已吊销') : h(NTag, { size: 'small', type: 'success' }, () => '有效')) },
  { title: '创建时间', key: 'createdAt', render: (t) => fmtTime(t.createdAt) },
  { title: '最近使用', key: 'lastUsedAt', render: (t) => fmtTime(t.lastUsedAt) },
  {
    title: '操作',
    key: 'actions',
    render: (t) =>
      h(NSpace, { size: 4 }, () => [
        !t.revoked ? h(NButton, { size: 'small', loading: loadingScope.value === t.id, onClick: () => openScope(t) }, () => '权限') : null,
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
      <NText depth="3">每个 MCP 客户端使用独立令牌，可按服务器和工具限制访问范围。</NText>
      <NButton type="primary" @click="openCreate">创建令牌</NButton>
    </NSpace>
    <NDataTable :columns="columns" :data="tokens" :loading="loading" :row-key="(r: TokenSummary) => r.id" :scroll-x="880" />
  </NSpace>

  <NModal v-model:show="showCreate" :mask-closable="!creating" :close-on-esc="!creating">
    <NCard title="创建 API 令牌" style="width: min(740px, 94vw)" :closable="!creating" @close="showCreate = false">
      <template v-if="!created">
        <NForm label-placement="top">
          <NFormItem label="名称" required>
            <NInput v-model:value="newName" placeholder="例如 claude-code-laptop" />
          </NFormItem>
          <NFormItem label="可访问服务器">
            <ServerScopePicker v-model="newScope" :disabled="creating" @busy="newScopeBusy = $event" />
          </NFormItem>
          <NFormItem label="可使用的工具">
            <ToolScopePicker v-model="newTools" :catalog="catalog" />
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
          <NButton v-if="!created" type="primary" :loading="creating" :disabled="!newName.trim() || newScopeBusy" @click="create">创建</NButton>
          <NButton v-else @click="showCreate = false">完成</NButton>
        </NSpace>
      </template>
    </NCard>
  </NModal>

  <NModal :show="!!editing" :mask-closable="!saving" :close-on-esc="!saving" @update:show="(v: boolean) => !v && (editing = null)">
    <NCard v-if="editing" :title="`令牌权限：${editing.name}`" style="width: min(740px, 94vw)">
      <NForm label-placement="top">
        <NFormItem label="可访问服务器">
          <ServerScopePicker :key="editing.id" v-model="editScope" :saved-scope="editing.serverScope" :disabled="saving" @busy="editScopeBusy = $event" />
        </NFormItem>
        <NFormItem label="可使用的工具">
          <ToolScopePicker v-model="editTools" :catalog="catalog" />
        </NFormItem>
      </NForm>
      <template #footer>
        <NSpace justify="end">
          <NButton :disabled="saving" @click="editing = null">取消</NButton>
          <NButton type="primary" :loading="saving" :disabled="editScopeBusy" @click="saveScope">保存</NButton>
        </NSpace>
      </template>
    </NCard>
  </NModal>
  <NModal :show="!!preview" @update:show="v => !v && (preview = null)">
    <NCard v-if="preview" :title="`已授权服务器 · ${preview.name}`" closable style="width: min(740px, 94vw)" @close="preview = null">
      <ServerScopePicker :key="preview.id" preview :model-value="null" :token-id="preview.id" />
    </NCard>
  </NModal>
</template>
