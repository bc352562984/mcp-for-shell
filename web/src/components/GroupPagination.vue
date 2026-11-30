<script setup lang="ts">
import { NPagination } from 'naive-ui';
import type { GroupPage } from '../groupPages';

defineProps<{ page: GroupPage; label: string }>();
const emit = defineEmits<{ change: [number: number, size: number] }>();
</script>

<template>
  <nav v-if="page.total > 10" class="group-pagination" :aria-label="label">
    <span class="page-range">{{ page.start + 1 }}–{{ page.end }} / {{ page.total }} 台</span>
    <NPagination :page="page.number" :page-size="page.size" :item-count="page.total" size="small"
      :page-slot="5" show-size-picker :page-sizes="[10, 20, 50, 100]"
      @update:page="n => emit('change', n, page.size)" @update:page-size="n => emit('change', 1, n)" />
  </nav>
</template>

<style scoped>
.group-pagination { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 8px; padding: 10px 14px; border-top: 1px solid #e4ebe9; }
.page-range { color: #536963; font-size: 12px; font-variant-numeric: tabular-nums; white-space: nowrap; }
@media (max-width: 620px) { .group-pagination { padding: 8px; } }
</style>
