<script setup lang="ts">
import { computed } from 'vue';
import { NAlert, NButton, NCheckbox, NCheckboxGroup, NRadio, NRadioGroup, NSpace, NText } from 'naive-ui';
import type { ToolCatalogEntry } from '../api';

/**
 * v-model is the token's toolScope:
 *   null     -> default: every tool except explicit ones (server management)
 *   string[] -> only the checked keys
 */
const props = defineProps<{ catalog: ToolCatalogEntry[]; modelValue: string[] | null }>();
const emit = defineEmits<{ 'update:modelValue': [string[] | null] }>();

const GROUP_ORDER = ['命令', '文件', '管理'];
const groups = computed(() =>
  GROUP_ORDER.map((g) => ({ name: g, items: props.catalog.filter((e) => e.group === g) })).filter((g) => g.items.length),
);
const defaultKeys = computed(() => props.catalog.filter((e) => !e.explicit).map((e) => e.key));

const mode = computed({
  get: () => (props.modelValue === null ? 'default' : 'custom'),
  set: (m: string) => emit('update:modelValue', m === 'default' ? null : [...defaultKeys.value]),
});

const checked = computed({
  get: () => props.modelValue ?? [],
  set: (v: string[]) => emit('update:modelValue', v),
});

const grantsManage = computed(() => props.modelValue?.includes('manage_servers') ?? false);
const empty = computed(() => props.modelValue !== null && props.modelValue.length === 0);

function preset(kind: 'readonly' | 'all') {
  const keys = kind === 'readonly' ? props.catalog.filter((e) => e.readOnly).map((e) => e.key) : [...defaultKeys.value];
  emit('update:modelValue', keys);
}
</script>

<template>
  <NSpace vertical style="width: 100%">
    <NRadioGroup v-model:value="mode">
      <NRadio value="default">默认（除服务器管理外的全部工具）</NRadio>
      <NRadio value="custom">自定义</NRadio>
    </NRadioGroup>

    <template v-if="mode === 'custom'">
      <NSpace size="small">
        <NButton size="tiny" @click="preset('readonly')">只读预设</NButton>
        <NButton size="tiny" @click="preset('all')">全选常规工具</NButton>
        <NButton size="tiny" @click="emit('update:modelValue', [])">清空</NButton>
      </NSpace>
      <NCheckboxGroup v-model:value="checked">
        <div v-for="g in groups" :key="g.name" style="margin-bottom: 8px">
          <NText depth="3" style="font-size: 12px">{{ g.name }}</NText>
          <NSpace size="small" style="margin-top: 4px">
            <NCheckbox v-for="e in g.items" :key="e.key" :value="e.key" :label="e.label" />
          </NSpace>
        </div>
      </NCheckboxGroup>
      <NText depth="3" style="font-size: 12px">list_environments、list_servers 和 get_server 始终可用，结果仍受服务器授权范围限制。之后新增的工具不会自动授权给自定义令牌。</NText>
      <NAlert v-if="grantsManage" type="warning" :show-icon="false">
        “增删改服务器”允许 AI 添加、修改和删除面板中的服务器（含写入凭据）。只授予可信的客户端。
      </NAlert>
      <NAlert v-if="empty" type="info" :show-icon="false">未勾选任何工具时，该令牌只能查询环境、环境内服务器和单台服务器详情。</NAlert>
    </template>
  </NSpace>
</template>
