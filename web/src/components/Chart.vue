<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from 'vue';
import * as echarts from 'echarts/core';
import { BarChart, LineChart } from 'echarts/charts';
import { GridComponent, LegendComponent, TooltipComponent } from 'echarts/components';
import { CanvasRenderer } from 'echarts/renderers';

echarts.use([BarChart, LineChart, GridComponent, LegendComponent, TooltipComponent, CanvasRenderer]);

const props = defineProps<{ option: echarts.EChartsCoreOption; height?: string }>();
const el = ref<HTMLDivElement>();
let chart: echarts.ECharts | undefined;
const resize = () => chart?.resize();

onMounted(() => {
  chart = echarts.init(el.value!);
  chart.setOption(props.option);
  window.addEventListener('resize', resize);
});
watch(
  () => props.option,
  (o) => chart?.setOption(o, true),
  { deep: true },
);
onUnmounted(() => {
  window.removeEventListener('resize', resize);
  chart?.dispose();
});
</script>

<template>
  <div ref="el" :style="{ width: '100%', height: height ?? '280px' }" />
</template>
