<script setup lang="ts">
import { computed, h, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';
import {
  NButton,
  NDataTable,
  NCheckbox,
  NDrawer,
  NDrawerContent,
  NForm,
  NFormItem,
  NInput,
  NInputNumber,
  NRadioGroup,
  NRadio,
  NSelect,
  NSpin,
  NEmpty,
  NSpace,
  NSwitch,
  NTag,
  NDynamicTags,
  NAlert,
  NPopconfirm,
  NModal,
  NCard,
  NText,
  useMessage,
  type DataTableColumns,
} from 'naive-ui';
import { api, type Server, type ServerEnvironment } from '../api';
import EnvironmentManager from '../components/EnvironmentManager.vue';
import GroupPagination from '../components/GroupPagination.vue';
import { useGroupPages } from '../groupPages';

const message = useMessage();
const servers = ref<Server[]>([]);
const environments = ref<ServerEnvironment[]>([]);
const manageEnvironments = ref(false);
const loading = ref(false);
const loadError = ref('');
let latestLoad = 0;
const filters = reactive({ search: '', environment: null as number | null, tag: null as string | null, status: null as string | null, access: null as string | null });
const expanded = reactive(new Set<number>());
const { pageFor, setPage, resetPages } = useGroupPages();
const savingOrder = ref(false);
const dragging = ref<{ id: number; over?: number; startY: number; x: number; y: number; active: boolean; scrollPane: HTMLElement } | null>(null);
let dragFrame = 0;
const ungrouped = { id: 0, name: '未分组' };
const environmentFilters = computed(() => environments.value.map(e => ({ label: e.name, value: e.id })));
const environmentChoices = computed(() => environmentFilters.value.filter(e => e.value !== ungrouped.id));
const tagChoices = computed(() => [...new Set(servers.value.flatMap(s => s.tags))].sort((a, b) => a.localeCompare(b, 'zh-CN')).map(t => ({ label: t, value: t })));
const statusChoices = [
  { label: '已启用', value: 'enabled' }, { label: '已停用', value: 'disabled' },
  { label: '待确认指纹', value: 'pending' }, { label: '指纹已信任', value: 'trusted' },
];
const accessChoices = [
  { label: '只读', value: 'readonly' }, { label: '默认 sudo', value: 'sudo' }, { label: 'root 登录', value: 'root' },
];
const search = computed(() => filters.search.trim().toLowerCase());
const hasRowFilters = computed(() => !!(search.value || filters.tag || filters.status || filters.access));
const hasFilters = computed(() => filters.environment !== null || hasRowFilters.value);

function resetFilters() {
  Object.assign(filters, { search: '', environment: null, tag: null, status: null, access: null });
}

function matches(s: Server) {
  if (filters.tag && !s.tags.includes(filters.tag)) return false;
  if ((filters.status === 'enabled' && !s.enabled) || (filters.status === 'disabled' && s.enabled)) return false;
  if ((filters.status === 'trusted' && !s.hostFingerprint) || (filters.status === 'pending' && s.hostFingerprint)) return false;
  if (filters.access === 'readonly' && !s.readonly) return false;
  if (filters.access === 'sudo' && !s.defaultSudo) return false;
  if (filters.access === 'root' && s.username !== 'root') return false;
  return !search.value || [s.name, `${s.username}@${s.host}:${s.port}`, s.description, ...s.tags].some(value => value.toLowerCase().includes(search.value));
}

interface ServerGroup extends ServerEnvironment {
  rows: Server[];
  total: number;
}
const groups = computed(() => {
  const byId = new Map<number, ServerGroup>();
  for (const env of environments.value) {
    byId.set(env.id, { ...env, total: 0, rows: [] });
  }
  for (const server of servers.value) {
    const id = server.environmentId ?? ungrouped.id;
    const group: ServerGroup = byId.get(id) ?? { id, name: server.environment ?? ungrouped.name, total: 0, rows: [] };
    group.total++;
    if (matches(server)) group.rows.push(server);
    byId.set(id, group);
  }
  return [...byId.values()];
});
const visibleGroups = computed(() => groups.value.filter(g => {
  if (filters.environment !== null && g.id !== filters.environment) return false;
  if (hasRowFilters.value) return g.rows.length > 0;
  return true;
}));
const displayedGroups = computed(() => visibleGroups.value.map(g => {
  const page = pageFor(g.id, g.rows.length);
  return { ...g, page, items: g.rows.slice(page.start, page.end) };
}));
const visibleCount = computed(() => visibleGroups.value.reduce((n, group) => n + group.rows.length, 0));
const enabledCount = computed(() => servers.value.filter(s => s.enabled).length);
const pendingCount = computed(() => servers.value.filter(s => !s.hostFingerprint).length);

function openFirst() {
  expanded.clear();
  const first = visibleGroups.value[0];
  if (first) expanded.add(first.id);
}
watch(filters, () => { resetPages(); openFirst(); });

function toggleGroup(id: number) {
  if (expanded.has(id)) expanded.delete(id);
  else expanded.add(id);
}

async function moveEnvironment(id: number, target: number) {
  if (savingOrder.value || id === target) return;
  const previous = environments.value.map(e => e.id);
  const from = previous.indexOf(id);
  const to = previous.indexOf(target);
  if (from < 0 || to < 0) return;
  const next = [...environments.value];
  next.splice(to, 0, ...next.splice(from, 1));
  savingOrder.value = true;
  try {
    await api('PUT', '/api/environments/order', { previous, ids: next.map(e => e.id) });
    environments.value = next;
    openFirst();
    message.success('环境顺序已保存');
  } catch (err) {
    message.error((err as Error).message);
    await load();
  } finally {
    savingOrder.value = false;
  }
}

function startDrag(event: PointerEvent, id: number) {
  if (event.button !== 0 || !event.isPrimary || savingOrder.value) return;
  const grip = event.currentTarget as HTMLElement;
  grip.setPointerCapture(event.pointerId);
  const scrollPane = grip.closest<HTMLElement>('.n-scrollbar-container') ?? document.documentElement;
  dragging.value = { id, startY: event.clientY, x: event.clientX, y: event.clientY, active: false, scrollPane };
}

function dropTarget(x: number, y: number) {
  const target = document.elementFromPoint(x, y)?.closest<HTMLElement>('[data-environment-id]');
  return target ? Number(target.dataset.environmentId) : undefined;
}

function updateDragTarget() {
  dragFrame = 0;
  const d = dragging.value;
  if (!d?.active) return;
  d.over = dropTarget(d.x, d.y);
  const { top, bottom } = d.scrollPane.getBoundingClientRect();
  const step = d.y < top + 42 ? -12 : d.y > bottom - 42 ? 12 : 0;
  const offset = d.scrollPane.scrollTop;
  if (step) d.scrollPane.scrollTop += step;
  if (offset !== d.scrollPane.scrollTop) dragFrame = requestAnimationFrame(updateDragTarget);
}

function trackDrag(event: PointerEvent) {
  const d = dragging.value;
  if (!d || (!d.active && Math.abs(event.clientY - d.startY) < 5)) return;
  d.active = true;
  d.x = event.clientX;
  d.y = event.clientY;
  if (!dragFrame) dragFrame = requestAnimationFrame(updateDragTarget);
}

function cancelDrag() {
  cancelAnimationFrame(dragFrame);
  dragFrame = 0;
  dragging.value = null;
}

function finishDrag(event: PointerEvent) {
  const drag = dragging.value;
  const target = dropTarget(event.clientX, event.clientY);
  cancelDrag();
  if (drag?.active && target !== undefined) void moveEnvironment(drag.id, target);
}
onBeforeUnmount(cancelDrag);

function stepEnvironment(id: number, step: number) {
  const index = visibleGroups.value.findIndex(g => g.id === id);
  const target = visibleGroups.value[index + step];
  if (target) void moveEnvironment(id, target.id);
}

async function load() {
  const request = ++latestLoad;
  loading.value = true;
  try {
    const [hosts, envs] = await Promise.all([api<Server[]>('GET', '/api/servers'), api<ServerEnvironment[]>('GET', '/api/environments?includeUngrouped=true')]);
    if (request !== latestLoad) return;
    const orderChanged = environments.value.map(e => e.id).join(',') !== envs.map(e => e.id).join(',');
    servers.value = hosts;
    environments.value = envs;
    if (filters.environment && !envs.some(e => e.id === filters.environment)) filters.environment = null;
    if (orderChanged) openFirst();
    loadError.value = '';
  } catch (err) {
    if (request === latestLoad) loadError.value = (err as Error).message;
  } finally {
    if (request === latestLoad) loading.value = false;
  }
}
onMounted(load);

// ---------- edit drawer ----------
const showEdit = ref(false);
const editingId = ref<number | null>(null);
let initialSettings = '';
let initialEnvironment: number | null = null;
const saving = ref(false);
const emptyForm = () => ({
  name: '',
  environmentId: null as number | null,
  host: '',
  port: 22,
  username: 'root',
  authType: 'password' as 'password' | 'key',
  secret: '',
  passphrase: '',
  sudoPassword: '',
  clearSudoPassword: false,
  tags: [] as string[],
  description: '',
  defaultCwd: '',
  readonly: false,
  defaultSudo: false,
  blockedPaths: [] as string[],
  enabled: true,
  hasSecret: false,
  hasSudoPassword: false,
});
const form = reactive(emptyForm());

function openCreate(environmentId: number | null = filters.environment) {
  Object.assign(form, emptyForm(), { environmentId: environmentId || null });
  editingId.value = null;
  showEdit.value = true;
}

function openEdit(s: Server) {
  Object.assign(form, emptyForm(), {
    ...s,
    secret: '',
    passphrase: '',
    sudoPassword: '',
    defaultCwd: s.defaultCwd ?? '',
  });
  editingId.value = s.id;
  initialEnvironment = s.environmentId;
  initialSettings = JSON.stringify(serverSettings());
  showEdit.value = true;
}

function serverSettings() {
  // Empty secret fields mean "keep the stored value" when editing.
  const keep = (v: string) => (editingId.value && !v ? undefined : v || null);
  return {
    name: form.name,
    host: form.host,
    port: form.port,
    username: form.username,
    authType: form.authType,
    secret: keep(form.secret),
    passphrase: keep(form.passphrase),
    sudoPassword: form.clearSudoPassword ? null : keep(form.sudoPassword),
    tags: form.tags,
    description: form.description,
    defaultCwd: form.defaultCwd || null,
    readonly: form.readonly,
    defaultSudo: !form.readonly && form.defaultSudo,
    blockedPaths: form.blockedPaths,
    enabled: form.enabled,
  };
}

async function save() {
  saving.value = true;
  try {
    const settings = serverSettings();
    if (editingId.value && initialSettings === JSON.stringify(settings)) {
      if (initialEnvironment !== form.environmentId) {
        await api('PATCH', `/api/servers/${editingId.value}/environment`, { environmentId: form.environmentId });
        message.success('已移动服务器');
        await load();
      }
      showEdit.value = false;
      return;
    }
    const body = { ...settings, environmentId: form.environmentId };
    const saved = editingId.value
      ? await api<Server>('PUT', `/api/servers/${editingId.value}`, body)
      : await api<Server>('POST', '/api/servers', body);
    message.success('已保存');
    showEdit.value = false;
    await load();
    if (!saved.hostFingerprint) await testConnection(saved);
  } catch (err) {
    message.error((err as Error).message);
  } finally {
    saving.value = false;
  }
}

async function remove(s: Server) {
  await api('DELETE', `/api/servers/${s.id}`);
  message.success(`已删除 ${s.name}`);
  await load();
}

// ---------- test & trust fingerprint ----------
const testResult = ref<{ server: Server; ok: boolean; error?: string; fingerprint: string | null; trusted: string | null; matches: boolean } | null>(null);
const testing = ref<number | null>(null);

async function testConnection(s: Server) {
  testing.value = s.id;
  try {
    const r = await api('POST', `/api/servers/${s.id}/test`);
    testResult.value = { server: s, ...r };
  } catch (err) {
    message.error((err as Error).message);
  } finally {
    testing.value = null;
  }
}

async function trust() {
  if (!testResult.value?.fingerprint) return;
  await api('POST', `/api/servers/${testResult.value.server.id}/trust`, { fingerprint: testResult.value.fingerprint });
  message.success('已信任主机指纹');
  testResult.value = null;
  await load();
}

const columns: DataTableColumns<Server> = [
  {
    title: '名称',
    key: 'name',
    width: '17%',
    render: (s) =>
      h('div', [h('div', { style: 'font-weight:600' }, s.name), s.description ? h(NText, { depth: 3, style: 'font-size:12px' }, () => s.description) : null]),
  },
  { title: '地址', key: 'host', width: '22%', ellipsis: { tooltip: true }, render: (s) => h('span', { class: 'mono' }, `${s.username}@${s.host}:${s.port}`) },
  { title: '认证', key: 'authType', width: 70, render: (s) => (s.authType === 'key' ? '私钥' : '密码') },
  {
    title: '标签',
    key: 'tags',
    width: '15%',
    render: (s) => h(NSpace, { size: 4 }, () => s.tags.map((t) => h(NTag, { size: 'small', bordered: false }, () => t))),
  },
  {
    title: '状态',
    key: 'status',
    render: (s) =>
      h(NSpace, { size: 4 }, () => [
        !s.enabled ? h(NTag, { size: 'small', type: 'default' }, () => '已停用') : null,
        s.readonly ? h(NTag, { size: 'small', type: 'info' }, () => '只读') : null,
        s.defaultSudo ? h(NTag, { size: 'small', type: 'info' }, () => '默认 sudo') : null,
        s.hostFingerprint ? h(NTag, { size: 'small', type: 'success' }, () => '指纹已信任') : h(NTag, { size: 'small', type: 'warning' }, () => '待确认指纹'),
        s.hasSudoPassword ? h(NTag, { size: 'small' }, () => '已存 sudo 密码') : null,
      ]),
  },
  {
    title: '操作',
    key: 'actions',
    width: 220,
    render: (s) =>
      h(NSpace, { size: 4 }, () => [
        h(NButton, { size: 'small', loading: testing.value === s.id, onClick: () => testConnection(s) }, () => '测试连接'),
        h(NButton, { size: 'small', onClick: () => openEdit(s) }, () => '编辑'),
        h(
          NPopconfirm,
          { onPositiveClick: () => remove(s) },
          { trigger: () => h(NButton, { size: 'small', type: 'error', ghost: true }, () => '删除'), default: () => `删除 ${s.name}？` },
        ),
      ]),
  },
];
</script>

<template>
  <div class="inventory">
    <header class="inventory-header">
      <div class="inventory-title"><h1>服务器清单</h1><span>{{ environmentChoices.length }} 个环境</span></div>
      <div class="toolbar-actions">
        <NButton @click="manageEnvironments = true">管理环境</NButton>
        <NButton type="primary" @click="openCreate()"><span class="plus" aria-hidden="true">+</span>添加服务器</NButton>
      </div>
    </header>
    <div class="inventory-stats">
      <button type="button" @click="resetFilters"><span>全部服务器</span><strong>{{ servers.length }}</strong></button>
      <button type="button" @click="filters.status = 'enabled'"><span><i class="signal enabled"></i>已启用</span><strong>{{ enabledCount }}</strong></button>
      <button type="button" @click="filters.status = 'pending'"><span><i class="signal pending"></i>待确认指纹</span><strong>{{ pendingCount }}</strong></button>
    </div>
    <div class="inventory-filters">
      <NInput v-model:value="filters.search" class="server-search" clearable aria-label="搜索服务器" placeholder="搜索名称、地址、用户、标签或说明"><template #prefix><i class="search-glyph" aria-hidden="true"></i></template></NInput>
      <NSelect v-model:value="filters.environment" aria-label="筛选环境" placeholder="全部环境" :options="environmentFilters" filterable clearable />
      <NSelect v-model:value="filters.tag" aria-label="筛选标签" placeholder="全部标签" :options="tagChoices" filterable clearable />
      <NSelect v-model:value="filters.status" aria-label="筛选状态" placeholder="全部状态" :options="statusChoices" clearable />
      <NSelect v-model:value="filters.access" aria-label="筛选访问方式" placeholder="全部访问方式" :options="accessChoices" clearable />
    </div>
    <div v-if="hasFilters" class="result-count" aria-live="polite">显示 {{ visibleCount }} / {{ servers.length }} 台服务器 <NButton text @click="resetFilters">清除筛选</NButton></div>
    <NAlert v-if="loadError" type="error">{{ loadError }} <NButton text @click="load">重新加载</NButton></NAlert>
    <NSpin :show="loading">
      <section v-for="group in displayedGroups" :key="group.id" class="environment-group"
        :class="{ opened: expanded.has(group.id), 'drag-target': dragging?.active && dragging.id !== group.id && dragging.over === group.id, 'drag-source': dragging?.active && dragging.id === group.id }"
        :data-environment-id="group.id" :aria-label="group.name">
        <div class="group-heading">
          <button type="button" class="sort-grip" :disabled="displayedGroups.length < 2 || savingOrder"
            :aria-label="`调整${group.name}顺序`" title="拖动排序，或使用上下方向键"
            @pointerdown="startDrag($event, group.id)" @pointermove="trackDrag" @pointerup="finishDrag" @pointercancel="cancelDrag"
            @lostpointercapture="cancelDrag" @keydown.esc="cancelDrag" @keydown.up.prevent="stepEnvironment(group.id, -1)" @keydown.down.prevent="stepEnvironment(group.id, 1)">
            <span aria-hidden="true"></span>
          </button>
          <button type="button" class="group-toggle" :aria-expanded="expanded.has(group.id)" @click="toggleGroup(group.id)">
            <span class="folder-icon" aria-hidden="true"></span><strong>{{ group.name }}</strong>
            <span class="group-count">{{ hasRowFilters ? `${group.rows.length} / ${group.total}` : group.total }} 台</span>
            <i class="chevron" aria-hidden="true"></i>
          </button>
          <NButton size="small" secondary @click="openCreate(group.id)" :aria-label="`添加服务器到${group.name}`">添加服务器</NButton>
        </div>
        <template v-if="expanded.has(group.id) && !dragging?.active">
          <NDataTable v-if="group.total && group.items.length" :columns="columns" :data="group.items" :row-key="(r: Server) => r.id" :bordered="false" :scroll-x="860" table-layout="fixed" size="small" />
          <div v-else class="empty-group">此环境中还没有服务器</div>
          <GroupPagination :page="group.page" :label="`${group.name}服务器分页`" @change="(n, size) => setPage(group.id, n, size)" />
        </template>
      </section>
      <NEmpty v-if="!displayedGroups.length && !loading && !loadError" :description="hasFilters ? '没有匹配的服务器' : '还没有服务器'">
        <template #extra>
          <NButton v-if="hasFilters" size="small" @click="resetFilters">重置筛选</NButton>
          <NButton v-else size="small" @click="openCreate()">添加服务器</NButton>
        </template>
      </NEmpty>
    </NSpin>
  </div>
  <EnvironmentManager v-model:show="manageEnvironments" :environments="groups.filter(g => g.id !== ungrouped.id)" @changed="load" />

  <NDrawer v-model:show="showEdit" width="min(520px, 100vw)">
    <NDrawerContent :title="editingId ? '编辑服务器' : '添加服务器'" closable>
      <NForm label-placement="top">
        <NFormItem label="名称（AI 通过名称选择服务器）" required>
          <NInput v-model:value="form.name" placeholder="例如 web-01" />
        </NFormItem>
        <NFormItem label="所属环境">
          <NSelect v-model:value="form.environmentId" aria-label="所属环境" placeholder="未分组" :options="environmentChoices" filterable clearable />
        </NFormItem>
        <NSpace :wrap="false">
          <NFormItem label="主机" required style="flex: 1">
            <NInput v-model:value="form.host" placeholder="IP 或域名" />
          </NFormItem>
          <NFormItem label="端口" style="width: 110px">
            <NInputNumber v-model:value="form.port" :min="1" :max="65535" :show-button="false" />
          </NFormItem>
        </NSpace>
        <NFormItem label="用户名" required>
          <NInput v-model:value="form.username" />
        </NFormItem>
        <NFormItem label="认证方式">
          <NRadioGroup v-model:value="form.authType">
            <NRadio value="password">密码</NRadio>
            <NRadio value="key">私钥</NRadio>
          </NRadioGroup>
        </NFormItem>
        <NFormItem v-if="form.authType === 'password'" :label="editingId && form.hasSecret ? '登录密码（留空则不修改）' : '登录密码'">
          <NInput v-model:value="form.secret" type="password" show-password-on="click" />
        </NFormItem>
        <template v-else>
          <NFormItem :label="editingId && form.hasSecret ? '私钥 PEM（留空则不修改）' : '私钥 PEM'">
            <NInput v-model:value="form.secret" type="textarea" :rows="5" placeholder="-----BEGIN OPENSSH PRIVATE KEY-----" class="mono" />
          </NFormItem>
          <NFormItem label="私钥口令（可选）">
            <NInput v-model:value="form.passphrase" type="password" show-password-on="click" />
          </NFormItem>
        </template>
        <NFormItem label="sudo 密码（可选）">
          <NSpace vertical style="width: 100%">
            <NInput
              v-model:value="form.sudoPassword"
              type="password"
              show-password-on="click"
              :disabled="form.clearSudoPassword"
              :placeholder="form.hasSudoPassword ? '已保存，留空则不修改' : '不保存则每次在面板中输入'"
            />
            <NSwitch v-if="form.hasSudoPassword" v-model:value="form.clearSudoPassword">
              <template #checked>清除已保存的 sudo 密码</template>
              <template #unchecked>保留已保存的 sudo 密码</template>
            </NSwitch>
          </NSpace>
        </NFormItem>
        <NFormItem>
          <NCheckbox v-model:checked="form.defaultSudo" :disabled="form.readonly">默认使用 sudo 执行命令</NCheckbox>
        </NFormItem>
        <NFormItem label="标签（用于批量执行）">
          <NDynamicTags v-model:value="form.tags" />
        </NFormItem>
        <NFormItem label="说明（会展示给 AI）">
          <NInput v-model:value="form.description" type="textarea" :rows="2" placeholder="例如：生产环境 Nginx 前端，重启前需确认" />
        </NFormItem>
        <NFormItem label="默认工作目录">
          <NInput v-model:value="form.defaultCwd" placeholder="留空为登录用户家目录" />
        </NFormItem>
        <NFormItem label="额外禁止访问的路径">
          <NDynamicTags v-model:value="form.blockedPaths" />
        </NFormItem>
        <NSpace>
          <NFormItem label="只读模式（禁止写文件和 sudo）">
            <NSwitch v-model:value="form.readonly" @update:value="value => { if (value) form.defaultSudo = false }" />
          </NFormItem>
          <NFormItem label="启用">
            <NSwitch v-model:value="form.enabled" />
          </NFormItem>
        </NSpace>
        <NAlert v-if="editingId" type="info" :show-icon="false">修改主机或端口后需要重新确认主机指纹。</NAlert>
      </NForm>
      <template #footer>
        <NSpace>
          <NButton @click="showEdit = false">取消</NButton>
          <NButton type="primary" :loading="saving" @click="save">保存</NButton>
        </NSpace>
      </template>
    </NDrawerContent>
  </NDrawer>

  <NModal :show="!!testResult" @update:show="(v: boolean) => !v && (testResult = null)">
    <NCard v-if="testResult" :title="`连接测试：${testResult.server.name}`" style="width: 560px" closable @close="testResult = null">
      <NSpace vertical>
        <NAlert v-if="testResult.ok" type="success" :show-icon="false">登录成功</NAlert>
          <NAlert v-else-if="testResult.fingerprint && !testResult.trusted" type="info" :show-icon="false">已取得主机指纹。核对并信任后，再次测试即可验证登录凭据。</NAlert>
          <NAlert v-else type="error" :show-icon="false">连接失败：{{ testResult.error }}</NAlert>
        <div v-if="testResult.fingerprint">
          <NText depth="3">服务器返回的主机指纹</NText>
          <div class="mono" style="margin-top: 4px">{{ testResult.fingerprint }}</div>
        </div>
        <template v-if="testResult.fingerprint && !testResult.matches">
          <NAlert v-if="testResult.trusted" type="error">
            指纹与已信任的不一致（已信任：<span class="mono">{{ testResult.trusted }}</span>）。可能是服务器重装或遭遇中间人攻击，确认原因后再信任。
          </NAlert>
          <NAlert v-else type="warning" :show-icon="false">
            首次连接。请与服务器上 <span class="mono">ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub</span> 的输出核对后再信任。
          </NAlert>
        </template>
        <NAlert v-if="testResult.matches" type="success" :show-icon="false">与已信任的指纹一致</NAlert>
      </NSpace>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="testResult = null">关闭</NButton>
          <NButton v-if="testResult.fingerprint && !testResult.matches" type="primary" @click="trust">信任此指纹</NButton>
        </NSpace>
      </template>
    </NCard>
  </NModal>
</template>

<style scoped>
.inventory { width: 100%; max-width: 1540px; margin: 0 auto; min-width: 0; display: grid; grid-template-columns: minmax(0, 1fr); gap: 16px; color: #16362e; }
.inventory-header, .inventory-title, .toolbar-actions, .group-heading, .group-toggle, .result-count { display: flex; align-items: center; gap: 12px; }
.inventory-header { justify-content: space-between; flex-wrap: wrap; }
.inventory-title { align-items: baseline; gap: 14px; }
.inventory-title h1 { font-size: clamp(24px, 3vw, 33px); margin: 0; font-weight: 680; line-height: 1.35; letter-spacing: -.04em; }
.inventory-title > span, .result-count { color: #526b62; font-size: 13px; }
.plus { font-size: 20px; font-weight: 400; line-height: 1; margin-right: 6px; }
.inventory-stats { display: grid; grid-template-columns: repeat(3, minmax(0,1fr)); background: #173f37; color: white; border-radius: 14px; overflow: hidden; }
.inventory-stats button { position: relative; text-align: left; display: flex; align-items: center; justify-content: space-between; gap: 6px; background: transparent; border: 0; color: inherit; padding: 14px clamp(12px, 2vw, 28px); font: inherit; cursor: pointer; }
.inventory-stats button + button::before { content: ''; position: absolute; top: 22%; bottom: 22%; left: 0; width: 1px; background: #41645a; }
.inventory-stats button:hover, .inventory-stats button:focus-visible { background: #245246; }
.inventory-stats span { color: #dae9e1; font-size: 13px; display: flex; align-items: center; gap: 7px; }
.inventory-stats strong { font: 500 clamp(24px, 3vw, 36px)/1.1 'Inter','Segoe UI',sans-serif; letter-spacing: -.06em; font-variant-numeric: tabular-nums; }
.signal { width: 7px; height: 7px; border-radius: 50%; flex: none; }
.enabled { background: #abe7ad; } .pending { background: #f4c380; }
.inventory-filters { display: grid; grid-template-columns: minmax(218px,2.1fr) repeat(4,minmax(100px,1fr)); align-items: center; gap: 8px; background: white; padding: 12px; border: 1px solid #d8e4de; border-radius: 12px; }
.search-glyph { display: block; width: 11px; height: 11px; border: 1.5px solid #6b857b; border-radius: 50%; position: relative; margin: 0 4px 2px 1px; }
.search-glyph::after { content: ''; position: absolute; width: 6px; height: 1.5px; bottom: -2px; right: -4px; transform: rotate(45deg); background: #6b857b; }
.environment-group { border: 1px solid #d6e1db; border-radius: 12px; overflow: hidden; background: #fff; margin-bottom: 10px; }
.environment-group.opened { border-color: #9cbcad; box-shadow: 0 3px 12px #173c3010; }
.group-heading { padding: 0 15px 0 8px; gap: 4px; }
.opened .group-heading { background: #f1f7f3; }
.sort-grip { cursor: grab; touch-action: none; flex: none; width: 25px; align-self: stretch; border: 0; background: transparent; display: grid; place-items: center; }
.sort-grip span { display: block; width: 10px; height: 16px; background: radial-gradient(circle, #7a9289 1.3px, transparent 1.5px) 0 0 / 5px 5px; }
.sort-grip:active { cursor: grabbing; }
.sort-grip:disabled { opacity: .35; cursor: default; }
.drag-source { opacity: .64; } .environment-group.drag-target { outline: 2px solid #18775c; outline-offset: -2px; }
.group-toggle { flex: 1; min-width: 0; padding: 14px 7px; text-align: left; color: #193e32; border: 0; background: transparent; cursor: pointer; font: inherit; }
.group-toggle strong { overflow-wrap: anywhere; }
.folder-icon { position: relative; flex: none; width: 18px; height: 12px; border: 1.5px solid #397258; border-radius: 3px; background: #e1efe5; margin: 3px 1px 0; }
.folder-icon::before { content: ''; width: 8px; height: 3px; top: -5px; left: -1px; position: absolute; background: #e1efe5; border: 1.5px solid #397258; border-bottom: none; border-radius: 2px 3px 0 0; }
.group-count { white-space: nowrap; border-radius: 20px; background: #eaf0ec; padding: 1px 8px; font-size: 12px; color: #536b61; }
.chevron { width: 6px; height: 6px; border: solid #71857b; border-width: 0 1.5px 1.5px 0; transform: rotate(-45deg); flex: none; margin-left: auto; margin-right: 8px; }
.group-toggle[aria-expanded="true"] .chevron { transform: rotate(45deg); }
.empty-group { padding: 22px 24px; border-top: 1px solid #e4ece6; color: #64786f; font-size: 13px; }
.environment-group :deep(.n-data-table-th) { color: #52675d; background: #fafcfb; }
@media (max-width: 1080px) { .inventory-filters { grid-template-columns: repeat(4,minmax(0,1fr)); } .server-search { grid-column: 1/-1; } }
@media (max-width: 650px) {
  .inventory { gap: 12px; } .inventory-filters { grid-template-columns: repeat(2,minmax(0,1fr)); }
  .inventory-stats button { flex-direction: column; align-items: flex-start; gap: 6px; padding: 12px; }
  .group-heading { padding-right: 8px; } .group-toggle { gap: 6px; }
}
</style>
