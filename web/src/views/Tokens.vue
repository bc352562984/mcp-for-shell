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
  NSpace,
  NTag,
  NAlert,
  NCode,
  NPopconfirm,
  NText,
  useMessage,
  type DataTableColumns,
} from 'naive-ui';
import { api, fmtTime, type Server, type ServerEnvironment, type Token, type ToolCatalogEntry } from '../api';
import ToolScopePicker from '../components/ToolScopePicker.vue';
import ServerScopePicker from '../components/ServerScopePicker.vue';

const message = useMessage();
const tokens = ref<Token[]>([]);
const servers = ref<Server[]>([]);
const environments = ref<ServerEnvironment[]>([]);
const preview = ref<Token | null>(null);
const catalog = ref<ToolCatalogEntry[]>([]);

async function load() {
  [tokens.value, servers.value, catalog.value, environments.value] = await Promise.all([
    api<Token[]>('GET', '/api/tokens'),
    api<Server[]>('GET', '/api/servers'),
    api<ToolCatalogEntry[]>('GET', '/api/tools'),
    api<ServerEnvironment[]>('GET', '/api/environments?includeUngrouped=true'),
  ]);
}
onMounted(load);

const toolLabel = (key: string) => catalog.value.find((e) => e.key === key)?.label ?? key;

const showCreate = ref(false);
const newName = ref('');
const newScope = ref<string[] | null>(null);
const creating = ref(false);
const newTools = ref<string[] | null>(null);
const created = ref<string | null>(null);

function openCreate() {
  newName.value = '';
  newScope.value = null;
  newTools.value = null;
  created.value = null;
  showCreate.value = true;
}

async function create() {
  if (creating.value || !newName.value.trim() || newScope.value?.length === 0) return;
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
const editTools = ref<string[] | null>(null);
const emptyEdit = computed(() => editScope.value?.length === 0 && editing.value?.serverScope?.length !== 0);
function openScope(t: Token) {
  editing.value = t;
  editScope.value = t.serverScope === null ? null : [...t.serverScope];
  editTools.value = t.toolScope ? [...t.toolScope] : null;
}
async function saveScope() {
  if (!editing.value || saving.value || emptyEdit.value) return;
  saving.value = true;
  try {
    await api('PUT', `/api/tokens/${editing.value.id}`, {
      // Existing empty scopes can be retained when editing tool permissions.
      serverScope: editScope.value?.length === 0 ? undefined : editScope.value,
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
    render: (t) => {
      if (!t.serverScope) return h(NText, { depth: 3 }, () => '全部');
      if (t.serverScope.length > 3) return h(NButton, { text: true, type: 'primary', onClick: () => { preview.value = t; } }, () => `查看已授权的 ${t.serverScope!.length} 台`);
      return h(NSpace, { size: 4 }, () => t.serverScope!.map(n => h(NTag, { size: 'small', bordered: false }, () => n)));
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
              : [h(NText, { depth: 3 }, () => '仅 list_servers')],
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
      <NText depth="3">每个 MCP 客户端使用独立令牌，可按服务器和工具限制访问范围。</NText>
      <NButton type="primary" @click="openCreate">创建令牌</NButton>
    </NSpace>
    <NDataTable :columns="columns" :data="tokens" :row-key="(r: Token) => r.id" :scroll-x="880" />
  </NSpace>

  <NModal v-model:show="showCreate">
    <NCard title="创建 API 令牌" style="width: min(740px, 94vw)" closable @close="showCreate = false">
      <template v-if="!created">
        <NForm label-placement="top">
          <NFormItem label="名称" required>
            <NInput v-model:value="newName" placeholder="例如 claude-code-laptop" />
          </NFormItem>
          <NFormItem label="可访问服务器">
            <ServerScopePicker v-model="newScope" :servers="servers" :environments="environments" />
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
          <NButton v-if="!created" type="primary" :loading="creating" :disabled="!newName.trim() || newScope?.length === 0" @click="create">创建</NButton>
          <NButton v-else @click="showCreate = false">完成</NButton>
        </NSpace>
      </template>
    </NCard>
  </NModal>

  <NModal :show="!!editing" @update:show="(v: boolean) => !v && (editing = null)">
    <NCard v-if="editing" :title="`令牌权限：${editing.name}`" style="width: min(740px, 94vw)">
      <NForm label-placement="top">
        <NFormItem label="可访问服务器">
          <ServerScopePicker :key="editing.id" v-model="editScope" :servers="servers" :environments="environments" :saved-scope="editing.serverScope" />
        </NFormItem>
        <NFormItem label="可使用的工具">
          <ToolScopePicker v-model="editTools" :catalog="catalog" />
        </NFormItem>
      </NForm>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="editing = null">取消</NButton>
          <NButton type="primary" :loading="saving" :disabled="emptyEdit" @click="saveScope">保存</NButton>
        </NSpace>
      </template>
    </NCard>
  </NModal>
  <NModal :show="!!preview" @update:show="v => !v && (preview = null)">
    <NCard v-if="preview" :title="`已授权服务器 · ${preview.name}`" closable style="width: min(740px, 94vw)" @close="preview = null">
      <ServerScopePicker preview :model-value="preview.serverScope" :saved-scope="preview.serverScope" :servers="servers" :environments="environments" />
    </NCard>
  </NModal>
</template>
