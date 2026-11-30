<script setup lang="ts">
import { h, onMounted, reactive, ref } from 'vue';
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
import { api, type Server } from '../api';

const message = useMessage();
const servers = ref<Server[]>([]);
const loading = ref(false);

async function load() {
  loading.value = true;
  try {
    servers.value = await api<Server[]>('GET', '/api/servers');
  } finally {
    loading.value = false;
  }
}
onMounted(load);

// ---------- edit drawer ----------
const showEdit = ref(false);
const editingId = ref<number | null>(null);
const saving = ref(false);
const emptyForm = () => ({
  name: '',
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
  Object.assign(form, emptyForm());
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
  showEdit.value = true;
}

async function save() {
  saving.value = true;
  try {
    // Empty secret fields mean "keep the stored value" when editing.
    const keep = (v: string) => (editingId.value && !v ? undefined : v || null);
    const body = {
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
    render: (s) =>
      h('div', [h('div', { style: 'font-weight:600' }, s.name), s.description ? h(NText, { depth: 3, style: 'font-size:12px' }, () => s.description) : null]),
  },
  { title: '地址', key: 'host', render: (s) => h('span', { class: 'mono' }, `${s.username}@${s.host}:${s.port}`) },
  { title: '认证', key: 'authType', width: 70, render: (s) => (s.authType === 'key' ? '私钥' : '密码') },
  {
    title: '标签',
    key: 'tags',
    render: (s) => h(NSpace, { size: 4 }, () => s.tags.map((t) => h(NTag, { size: 'small', bordered: false }, () => t))),
  },
  {
    title: '状态',
    key: 'status',
    render: (s) =>
      h(NSpace, { size: 4 }, () => [
        !s.enabled ? h(NTag, { size: 'small', type: 'default' }, () => '已停用') : null,
        s.readonly ? h(NTag, { size: 'small', type: 'info' }, () => '只读') : null,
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
  <NSpace vertical :size="12">
    <NSpace justify="space-between">
      <NText depth="3">AI 只能看到服务器名称、地址和说明，凭据加密存储且不会返回给客户端。</NText>
      <NButton type="primary" @click="openCreate">添加服务器</NButton>
    </NSpace>
    <NDataTable :columns="columns" :data="servers" :loading="loading" :row-key="(r: Server) => r.id" />
  </NSpace>

  <NDrawer v-model:show="showEdit" :width="520">
    <NDrawerContent :title="editingId ? '编辑服务器' : '添加服务器'" closable>
      <NForm label-placement="top">
        <NFormItem label="名称（AI 通过名称选择服务器）" required>
          <NInput v-model:value="form.name" placeholder="例如 web-01" />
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
