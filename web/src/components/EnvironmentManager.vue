<script setup lang="ts">
import { reactive, ref, watch } from 'vue';
import { NButton, NForm, NFormItem, NInput, NModal, NSpace, useMessage } from 'naive-ui';
import { api, type ServerEnvironment } from '../api';

const show = defineModel<boolean>('show', { required: true });
const props = defineProps<{ environment?: ServerEnvironment | null }>();
const emit = defineEmits<{ changed: [] }>();
const message = useMessage();
const form = reactive({ name: '', description: '' });
const busy = ref(false);

watch([show, () => props.environment], () => {
  if (show.value) Object.assign(form, { name: props.environment?.name ?? '', description: props.environment?.description ?? '' });
});

async function save() {
  if (busy.value || !form.name.trim()) return;
  busy.value = true;
  try {
    const id = props.environment?.id;
    await api(id ? 'PUT' : 'POST', id ? `/api/environments/${id}` : '/api/environments', { name: form.name.trim(), description: form.description.trim() });
    show.value = false;
    emit('changed');
    message.success('环境已保存');
  } catch (err) {
    message.error((err as Error).message);
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <NModal v-model:show="show" preset="card" :title="environment ? '编辑环境' : '创建环境'"
    style="width: min(520px, 94vw)" :closable="!busy" :mask-closable="!busy" :close-on-esc="!busy">
    <form @submit.prevent="save">
      <NForm label-placement="top">
        <NFormItem label="环境名称"><NInput v-model:value="form.name" aria-label="环境名称" placeholder="例如：生产环境、测试环境" :maxlength="64" :disabled="busy" /></NFormItem>
        <NFormItem label="用途说明"><NInput v-model:value="form.description" type="textarea" :rows="3" :maxlength="500" show-count :disabled="busy" placeholder="说明此环境的用途，帮助 Agent 选择合适的服务器" /></NFormItem>
      </NForm>
      <NSpace justify="end"><NButton :disabled="busy" @click="show = false">取消</NButton><NButton type="primary" attr-type="submit" :loading="busy" :disabled="!form.name.trim()">保存</NButton></NSpace>
    </form>
  </NModal>
</template>
