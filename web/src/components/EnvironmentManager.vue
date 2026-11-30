<script setup lang="ts">
import { ref, watch } from 'vue';
import { NButton, NInput, NModal, NPopconfirm, useMessage } from 'naive-ui';
import { api, type ServerEnvironment } from '../api';

const show = defineModel<boolean>('show', { required: true });
defineProps<{ environments: (ServerEnvironment & { total: number })[] }>();
const emit = defineEmits<{ changed: [] }>();
const message = useMessage();
const newName = ref('');
const editing = ref<number | null>(null);
const editName = ref('');
const busy = ref(false);

watch(show, () => {
  newName.value = '';
  editing.value = null;
});

function beginRename(env: ServerEnvironment) {
  editing.value = env.id;
  editName.value = env.name;
}

async function change(method: 'POST' | 'PUT' | 'DELETE', id?: number) {
  if (busy.value) return;
  const name = (method === 'PUT' ? editName.value : newName.value).trim();
  if (method !== 'DELETE' && !name) return;
  busy.value = true;
  try {
    const url = id === undefined ? '/api/environments' : `/api/environments/${id}`;
    await api(method, url, method === 'DELETE' ? undefined : { name });
    if (method === 'POST') newName.value = '';
    editing.value = null;
    emit('changed');
    message.success(method === 'DELETE' ? '环境已删除' : '环境已保存');
  } catch (err) {
    message.error((err as Error).message);
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <NModal v-model:show="show" preset="card" title="管理环境" class="environment-modal" style="width: min(480px, 94vw)">
    <form class="new-environment" @submit.prevent="change('POST')">
      <NInput v-model:value="newName" aria-label="新环境名称" placeholder="新环境名称" :maxlength="64" clearable />
      <NButton type="primary" attr-type="submit" :disabled="busy || !newName.trim()">新建环境</NButton>
    </form>
    <ul class="environment-list">
      <li v-for="env in environments" :key="env.id">
        <form v-if="editing === env.id" class="rename-form" @submit.prevent="change('PUT', env.id)">
          <NInput v-model:value="editName" size="small" aria-label="修改环境名称" :maxlength="64" />
          <NButton size="small" attr-type="submit" :disabled="busy || !editName.trim()">保存</NButton>
          <NButton size="small" text @click="editing = null">取消</NButton>
        </form>
        <template v-else>
          <span class="env-name">{{ env.name }} <small>{{ env.total }} 台</small></span>
          <NButton size="small" text :disabled="busy" @click="beginRename(env)">重命名</NButton>
          <NPopconfirm positive-text="删除环境" negative-text="取消" @positive-click="change('DELETE', env.id)">
            <template #trigger><NButton size="small" text type="error" :disabled="busy">删除</NButton></template>
            删除“{{ env.name }}”？该环境内的服务器将移至“未分组”。
          </NPopconfirm>
        </template>
      </li>
    </ul>
  </NModal>
</template>

<style scoped>
.new-environment, .rename-form, .environment-list li { display: flex; align-items: center; gap: 12px; }
.rename-form, .env-name { flex: 1; min-width: 0; }
.env-name { overflow-wrap: anywhere; }
.env-name small { color: #5b616a; margin-left: 6px; white-space: nowrap; }
.environment-list { list-style: none; margin: 14px 0 0; padding: 0; max-height: 50vh; overflow-y: auto; }
.environment-list li { padding: 10px 1px; border-bottom: 1px solid #eee; }
</style>
