<script setup lang="ts">
import { onMounted, ref } from 'vue';
import { useRouter } from 'vue-router';
import { NButton, NCard, NDynamicInput, NDynamicTags, NForm, NFormItem, NInput, NSpace, NText, useMessage, useDialog } from 'naive-ui';
import { api, currentUser } from '../api';

interface Rule {
  pattern: string;
  description: string;
}

const message = useMessage();
const dialog = useDialog();
const router = useRouter();
const rules = ref<Rule[]>([]);
const blockedPaths = ref<string[]>([]);
const defaults = ref<{ commandBlacklist: Rule[]; blockedPaths: string[] } | null>(null);

async function load() {
  const r = await api('GET', '/api/policy');
  rules.value = r.policy.commandBlacklist;
  blockedPaths.value = r.policy.blockedPaths;
  defaults.value = r.defaults;
}
onMounted(load);

async function savePolicy() {
  try {
    await api('PUT', '/api/policy', { commandBlacklist: rules.value.filter((r) => r.pattern), blockedPaths: blockedPaths.value });
    message.success('策略已保存，立即生效');
  } catch (err) {
    message.error((err as Error).message);
  }
}

function restoreDefaults() {
  dialog.warning({
    title: '恢复默认策略',
    content: '将用默认规则覆盖当前的命令黑名单和禁止路径（需点击保存后生效）。',
    positiveText: '恢复',
    negativeText: '取消',
    onPositiveClick: () => {
      if (!defaults.value) return;
      rules.value = defaults.value.commandBlacklist.map((r) => ({ ...r }));
      blockedPaths.value = [...defaults.value.blockedPaths];
    },
  });
}

// ---------- test a command against the rules ----------
const testCmd = ref('');
const testResult = ref<string | null>(null);
function testRules() {
  for (const r of rules.value) {
    try {
      if (r.pattern && new RegExp(r.pattern, 'i').test(testCmd.value)) {
        testResult.value = `会被拦截：${r.description || r.pattern}`;
        return;
      }
    } catch {
      testResult.value = `规则无效：${r.pattern}`;
      return;
    }
  }
  testResult.value = '不会被拦截';
}

// ---------- password ----------
const pw = ref({ current: '', next: '', confirm: '' });
async function changePassword() {
  if (pw.value.next !== pw.value.confirm) return message.error('两次输入的新密码不一致');
  try {
    await api('POST', '/api/auth/password', { current: pw.value.current, next: pw.value.next });
    message.success('密码已修改，请重新登录');
    currentUser.value = null;
    await router.push('/login');
  } catch (err) {
    message.error((err as Error).message);
  }
}
</script>

<template>
  <NSpace vertical :size="16" style="max-width: 900px">
    <NCard title="命令黑名单" size="small">
      <NText depth="3">正则表达式，不区分大小写。命中任意一条即拒绝执行，并记录为“已拦截”。黑名单只能挡住明显的误操作，无法替代最小权限账号。</NText>
      <NDynamicInput v-model:value="rules" :on-create="() => ({ pattern: '', description: '' })" style="margin-top: 12px">
        <template #default="{ value }">
          <NSpace :wrap="false" style="width: 100%">
            <NInput v-model:value="value.pattern" placeholder="正则" class="mono" style="width: 480px" />
            <NInput v-model:value="value.description" placeholder="说明" style="width: 220px" />
          </NSpace>
        </template>
      </NDynamicInput>
      <NSpace style="margin-top: 12px" :wrap="false">
        <NInput v-model:value="testCmd" placeholder="输入命令测试是否会被拦截" class="mono" style="width: 480px" @keyup.enter="testRules" />
        <NButton @click="testRules">测试</NButton>
        <NText v-if="testResult">{{ testResult }}</NText>
      </NSpace>
    </NCard>

    <NCard title="全局禁止访问的路径" size="small">
      <NText depth="3">文件工具不能读写这些路径及其子路径。每台服务器还可以单独追加。</NText>
      <NDynamicTags v-model:value="blockedPaths" style="margin-top: 12px" />
    </NCard>

    <NSpace>
      <NButton type="primary" @click="savePolicy">保存策略</NButton>
      <NButton @click="restoreDefaults">恢复默认</NButton>
    </NSpace>

    <NCard title="修改管理员密码" size="small">
      <NForm label-placement="left" label-width="90" style="max-width: 420px">
        <NFormItem label="当前密码"><NInput v-model:value="pw.current" type="password" /></NFormItem>
        <NFormItem label="新密码"><NInput v-model:value="pw.next" type="password" placeholder="至少 8 位" /></NFormItem>
        <NFormItem label="确认新密码"><NInput v-model:value="pw.confirm" type="password" /></NFormItem>
        <NButton type="primary" @click="changePassword">修改</NButton>
      </NForm>
    </NCard>
  </NSpace>
</template>
