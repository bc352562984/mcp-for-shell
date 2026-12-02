<script setup lang="ts">
import { computed, h, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';
import { RouterLink, useRoute, useRouter } from 'vue-router';
import {
  NButton, NDataTable, NCheckbox, NDrawer, NDrawerContent, NForm, NFormItem,
  NInput, NInputNumber, NRadioGroup, NRadio, NSelect, NEmpty, NSpace,
  NSwitch, NTag, NDynamicTags, NAlert, NPopconfirm, NModal, NCard, NText,
  NPagination, useMessage, type DataTableColumns,
} from 'naive-ui';
import { api, type Paginated, type Server, type ServerEnvironment } from '../api';
import EnvironmentSelect from '../components/EnvironmentSelect.vue';

const message = useMessage();
const route = useRoute();
const router = useRouter();
const environmentId = computed(() => {
  const value = String(route.params.id ?? '');
  const id = Number(value);
  return /^[0-9]+$/.test(value) && Number.isSafeInteger(id) && id >= 0 ? id : null;
});
const environment = ref<ServerEnvironment | null>(null);
const servers = ref<Server[]>([]);
const total = ref(0);
const page = ref(1);
const pageSize = ref(20);
const loading = ref(false);
const loadError = ref('');
const filters = reactive({ search: '', tag: '', status: null as string | null, access: null as string | null });
const hasFilters = computed(() => !!(filters.search.trim() || filters.tag.trim() || filters.status || filters.access));
const statusChoices = [
  { label: '已启用', value: 'enabled' }, { label: '已停用', value: 'disabled' },
  { label: '待确认指纹', value: 'pending' }, { label: '指纹已信任', value: 'trusted' },
];
const accessChoices = [
  { label: '只读', value: 'readonly' }, { label: '默认 sudo', value: 'sudo' }, { label: 'root 登录', value: 'root' },
];
let latestLoad = 0;
let editingRequest = 0;
let testRequest = 0;
let searchTimer: ReturnType<typeof setTimeout> | undefined;
let disposed = false;
let resettingFilters = false;

function clearFilterValues() {
  resettingFilters = true;
  Object.assign(filters, { search: '', tag: '', status: null, access: null });
  resettingFilters = false;
}
function resetFilters() {
  clearFilterValues();
  search();
}
function search() {
  clearTimeout(searchTimer);
  page.value = 1;
  void load();
}
watch(filters, () => {
  if (resettingFilters) return;
  clearTimeout(searchTimer);
  ++latestLoad;
  loading.value = true;
  searchTimer = setTimeout(search, 250);
}, { flush: 'sync' });
function changePage(next: number) { clearTimeout(searchTimer); page.value = next; void load(); }
function changeSize(size: number) { pageSize.value = size; search(); }
function selectEnvironment(id: number | null) {
  if (id !== null) void router.push('/environments/' + id + '/servers');
}

async function load() {
  if (disposed) return;
  const id = environmentId.value;
  if (id === null) { void router.replace('/environments'); return; }
  const request = ++latestLoad;
  loading.value = true;
  loadError.value = '';
  const params = new URLSearchParams({
    environmentId: String(id), page: String(page.value), pageSize: String(pageSize.value),
    query: filters.search.trim(), tag: filters.tag.trim(), status: filters.status ?? '', access: filters.access ?? '',
  });
  try {
    const [summary, initial] = await Promise.all([
      api<ServerEnvironment>('GET', '/api/environments/' + id),
      api<Paginated<Server>>('GET', '/api/servers?' + params),
    ]);
    if (disposed || request !== latestLoad) return;
    let result = initial;
    const lastPage = Math.max(1, Math.ceil(result.total / pageSize.value));
    if (page.value > lastPage) {
      page.value = lastPage;
      params.set('page', String(lastPage));
      result = await api<Paginated<Server>>('GET', '/api/servers?' + params);
      if (disposed || request !== latestLoad) return;
    }
    environment.value = summary;
    servers.value = result.rows;
    total.value = result.total;
    if (route.query.create === '1') {
      openCreate();
      const query = { ...route.query };
      delete query.create;
      void router.replace({ path: route.path, query });
    }
  } catch (err) {
    if (!disposed && request === latestLoad) loadError.value = (err as Error).message;
  } finally {
    if (!disposed && request === latestLoad) loading.value = false;
  }
}

watch(() => route.params.id, () => {
  ++editingRequest;
  ++testRequest;
  clearTimeout(searchTimer);
  page.value = 1;
  environment.value = null;
  servers.value = [];
  total.value = 0;
  showEdit.value = false;
  editingLoading.value = null;
  testing.value = null;
  testResult.value = null;
  clearFilterValues();
  void load();
});
onMounted(load);
onBeforeUnmount(() => {
  disposed = true;
  ++latestLoad;
  ++editingRequest;
  ++testRequest;
  clearTimeout(searchTimer);
});

// ---------- edit drawer ----------
const showEdit = ref(false);
const editingId = ref<number | null>(null);
const editingLoading = ref<number | null>(null);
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

function openCreate() {
  ++editingRequest;
  editingLoading.value = null;
  Object.assign(form, emptyForm(), { environmentId: environmentId.value || null });
  editingId.value = null;
  showEdit.value = true;
}

async function openEdit(row: Server) {
  const request = ++editingRequest;
  editingLoading.value = row.id;
  try {
    const server = await api<Server>('GET', `/api/servers/${row.id}`);
    if (disposed || request !== editingRequest) return;
    Object.assign(form, emptyForm(), { ...server, secret: '', passphrase: '', sudoPassword: '', defaultCwd: server.defaultCwd ?? '' });
    editingId.value = server.id;
    initialEnvironment = server.environmentId;
    initialSettings = JSON.stringify(serverSettings());
    showEdit.value = true;
  } catch (err) {
    if (!disposed && request === editingRequest) message.error((err as Error).message);
  } finally {
    if (!disposed && request === editingRequest) editingLoading.value = null;
  }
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
  if (saving.value) return;
  const context = editingRequest;
  const current = () => !disposed && context === editingRequest;
  saving.value = true;
  try {
    const settings = serverSettings();
    if (editingId.value && initialSettings === JSON.stringify(settings)) {
      if (initialEnvironment !== form.environmentId) {
        await api('PATCH', `/api/servers/${editingId.value}/environment`, { environmentId: form.environmentId });
        if (!current()) return;
        message.success('已移动服务器');
        await load();
      }
      if (current()) showEdit.value = false;
      return;
    }
    const body = { ...settings, environmentId: form.environmentId };
    const saved = editingId.value
      ? await api<Server>('PUT', `/api/servers/${editingId.value}`, body)
      : await api<Server>('POST', '/api/servers', body);
    if (!current()) return;
    message.success('已保存');
    showEdit.value = false;
    await load();
    if (current() && !saved.hostFingerprint) await testConnection(saved);
  } catch (err) {
    if (current()) message.error((err as Error).message);
  } finally {
    saving.value = false;
  }
}

async function remove(s: Server) {
  try {
    await api('DELETE', `/api/servers/${s.id}`);
    message.success(`已删除 ${s.name}`);
    await load();
  } catch (err) {
    message.error((err as Error).message);
  }
}

// ---------- test & trust fingerprint ----------
const testResult = ref<{ server: Server; ok: boolean; error?: string; fingerprint: string | null; trusted: string | null; matches: boolean } | null>(null);
const testing = ref<number | null>(null);
const trusting = ref(false);

async function testConnection(s: Server) {
  if (disposed) return;
  const request = ++testRequest;
  testing.value = s.id;
  try {
    const r = await api('POST', `/api/servers/${s.id}/test`);
    if (!disposed && request === testRequest) testResult.value = { server: s, ...r };
  } catch (err) {
    if (!disposed && request === testRequest) message.error((err as Error).message);
  } finally {
    if (!disposed && request === testRequest) testing.value = null;
  }
}

async function trust() {
  if (!testResult.value?.fingerprint || trusting.value) return;
  const request = testRequest;
  trusting.value = true;
  try {
    await api('POST', `/api/servers/${testResult.value.server.id}/trust`, { fingerprint: testResult.value.fingerprint });
    if (disposed || request !== testRequest) return;
    message.success('已信任主机指纹');
    testResult.value = null;
    await load();
  } catch (err) {
    if (!disposed && request === testRequest) message.error((err as Error).message);
  } finally {
    trusting.value = false;
  }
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
        h(NButton, { size: 'small', loading: editingLoading.value === s.id, onClick: () => openEdit(s) }, () => '编辑'),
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
    <nav class="breadcrumb" aria-label="面包屑"><RouterLink to="/environments">环境管理</RouterLink><span aria-hidden="true">/</span><span>{{ environment?.name || '服务器' }}</span></nav>
    <header class="inventory-header">
      <div class="inventory-title"><h1>{{ environment?.name || '正在加载环境…' }}</h1><p v-if="environment?.description">{{ environment.description }}</p></div>
      <div class="toolbar-actions">
        <EnvironmentSelect v-if="environment" :value="environmentId" :selected-environment="environment" :clearable="false" :disabled="saving" class="environment-switch" aria-label="切换环境" @update:value="selectEnvironment" />
        <NButton type="primary" :disabled="!environment || saving" @click="openCreate()"><span class="plus" aria-hidden="true">+</span>添加服务器</NButton>
      </div>
    </header>
    <div class="inventory-stats">
      <button type="button" @click="resetFilters"><span>环境内服务器</span><strong>{{ environment?.serverCount ?? '—' }}</strong></button>
      <button type="button" @click="filters.status = 'enabled'"><span><i class="signal enabled"></i>已启用</span><strong>{{ environment?.enabledCount ?? '—' }}</strong></button>
      <button type="button" @click="filters.status = 'pending'"><span><i class="signal pending"></i>待确认指纹</span><strong>{{ environment?.pendingFingerprintCount ?? '—' }}</strong></button>
    </div>
    <form class="inventory-filters" @submit.prevent="search">
      <NInput v-model:value="filters.search" class="server-search" clearable aria-label="搜索服务器" placeholder="搜索名称、地址、用户、标签或说明"><template #prefix><i class="search-glyph" aria-hidden="true"></i></template></NInput>
      <NInput v-model:value="filters.tag" aria-label="筛选标签" placeholder="输入完整标签" clearable />
      <NSelect v-model:value="filters.status" aria-label="筛选状态" placeholder="全部状态" :options="statusChoices" clearable />
      <NSelect v-model:value="filters.access" aria-label="筛选访问方式" placeholder="全部访问方式" :options="accessChoices" clearable />
      <NButton attr-type="submit">搜索</NButton>
    </form>
    <div class="result-count" aria-live="polite">{{ hasFilters ? '匹配' : '共' }} {{ total }} 台服务器 <NButton v-if="hasFilters" text @click="resetFilters">清除筛选</NButton></div>
    <NAlert v-if="loadError" type="error">{{ loadError }} <NButton text @click="load">重新加载</NButton></NAlert>
    <section class="server-table" aria-label="当前环境的服务器">
      <NDataTable remote :loading="loading" :columns="columns" :data="servers" :row-key="(r: Server) => r.id" :bordered="false" :scroll-x="860" table-layout="fixed" size="small">
        <template #empty>
          <NEmpty :description="loadError ? '服务器加载失败' : hasFilters ? '没有匹配的服务器' : '此环境中还没有服务器'">
            <template #extra>
              <NButton v-if="loadError" size="small" @click="load">重试</NButton>
              <NButton v-else-if="hasFilters" size="small" @click="resetFilters">重置筛选</NButton>
              <NButton v-else size="small" :disabled="!environment" @click="openCreate()">添加服务器</NButton>
            </template>
          </NEmpty>
        </template>
      </NDataTable>
    </section>
    <nav class="pagination" aria-label="服务器分页"><NPagination :page="page" :page-size="pageSize" :item-count="total" :page-slot="5" :page-sizes="[10, 20, 50, 100]" show-size-picker :disabled="loading" @update:page="changePage" @update:page-size="changeSize" /></nav>
  </div>

  <NDrawer v-model:show="showEdit" width="min(520px, 100vw)" :mask-closable="!saving" :close-on-esc="!saving">
    <NDrawerContent :title="editingId ? '编辑服务器' : '添加服务器'" :closable="!saving">
      <NForm label-placement="top" :disabled="saving">
        <NFormItem label="名称（AI 通过名称选择服务器）" required>
          <NInput v-model:value="form.name" placeholder="例如 web-01" />
        </NFormItem>
        <NFormItem label="所属环境">
          <EnvironmentSelect v-model:value="form.environmentId" aria-label="所属环境" placeholder="未分组" :include-ungrouped="false" :selected-environment="environment" :disabled="saving" />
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
          <NButton :disabled="saving" @click="showEdit = false">取消</NButton>
          <NButton type="primary" :loading="saving" @click="save">保存</NButton>
        </NSpace>
      </template>
    </NDrawerContent>
  </NDrawer>

  <NModal :show="!!testResult" :mask-closable="!trusting" :close-on-esc="!trusting" @update:show="(v: boolean) => !v && (testResult = null)">
    <NCard v-if="testResult" :title="`连接测试：${testResult.server.name}`" style="width: min(560px, 94vw)" :closable="!trusting" @close="testResult = null">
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
          <NButton :disabled="trusting" @click="testResult = null">关闭</NButton>
          <NButton v-if="testResult.fingerprint && !testResult.matches" type="primary" :loading="trusting" @click="trust">信任此指纹</NButton>
        </NSpace>
      </template>
    </NCard>
  </NModal>
</template>

<style scoped>
.inventory { width: 100%; max-width: 1540px; margin: 0 auto; min-width: 0; display: grid; grid-template-columns: minmax(0, 1fr); gap: 16px; color: #16362e; }
.breadcrumb, .inventory-header, .toolbar-actions, .result-count { display: flex; align-items: center; gap: 12px; }
.breadcrumb { font-size: 13px; color: #6b8177; }
.breadcrumb a { color: #17664f; text-decoration: none; }
.breadcrumb a:hover { text-decoration: underline; }
.inventory-header { justify-content: space-between; flex-wrap: wrap; }
.inventory-title { flex: 1; min-width: 180px; }
.inventory-title h1 { font-size: clamp(24px, 3vw, 33px); margin: 0; font-weight: 680; line-height: 1.35; letter-spacing: -.04em; overflow-wrap: anywhere; }
.inventory-title p { color: #61766c; font-size: 13px; margin: 6px 0 0; overflow-wrap: anywhere; }
.environment-switch { width: 210px; }
.result-count { color: #526b62; font-size: 13px; }
.plus { font-size: 20px; font-weight: 400; line-height: 1; margin-right: 6px; }
.inventory-stats { display: grid; grid-template-columns: repeat(3, minmax(0,1fr)); background: #173f37; color: white; border-radius: 14px; overflow: hidden; }
.inventory-stats button { position: relative; text-align: left; display: flex; align-items: center; justify-content: space-between; gap: 6px; background: transparent; border: 0; color: inherit; padding: 14px clamp(12px, 2vw, 28px); font: inherit; cursor: pointer; }
.inventory-stats button + button::before { content: ''; position: absolute; top: 22%; bottom: 22%; left: 0; width: 1px; background: #41645a; }
.inventory-stats button:hover, .inventory-stats button:focus-visible { background: #245246; }
.inventory-stats span { color: #dae9e1; font-size: 13px; display: flex; align-items: center; gap: 7px; }
.inventory-stats strong { font: 500 clamp(24px, 3vw, 36px)/1.1 'Inter','Segoe UI',sans-serif; letter-spacing: -.06em; font-variant-numeric: tabular-nums; }
.signal { width: 7px; height: 7px; border-radius: 50%; flex: none; }
.enabled { background: #abe7ad; } .pending { background: #f4c380; }
.inventory-filters { display: grid; grid-template-columns: minmax(218px,2.1fr) repeat(3,minmax(110px,1fr)) auto; align-items: center; gap: 8px; background: white; padding: 12px; border: 1px solid #d8e4de; border-radius: 12px; }
.search-glyph { display: block; width: 11px; height: 11px; border: 1.5px solid #6b857b; border-radius: 50%; position: relative; margin: 0 4px 2px 1px; }
.search-glyph::after { content: ''; position: absolute; width: 6px; height: 1.5px; bottom: -2px; right: -4px; transform: rotate(45deg); background: #6b857b; }
.server-table { border: 1px solid #d6e1db; border-radius: 12px; overflow: hidden; background: #fff; }
.server-table :deep(.n-data-table-th) { color: #52675d; background: #fafcfb; }
.pagination { display: flex; justify-content: flex-end; overflow-x: auto; padding-bottom: 3px; }
@media (max-width: 1080px) { .inventory-filters { grid-template-columns: repeat(3,minmax(0,1fr)) auto; } .server-search { grid-column: 1/-1; } }
@media (max-width: 650px) {
  .inventory { gap: 12px; }
  .inventory-filters { grid-template-columns: repeat(2,minmax(0,1fr)); }
  .toolbar-actions { flex-basis: 100%; justify-content: space-between; }
  .environment-switch { flex: 1; min-width: 0; }
  .inventory-stats button { flex-direction: column; align-items: flex-start; gap: 6px; padding: 12px; }
  .inventory-stats span { font-size: 12px; }
}
</style>
