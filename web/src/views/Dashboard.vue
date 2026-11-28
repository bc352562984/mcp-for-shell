<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue';
import { NCard, NGrid, NGi, NStatistic, NRadioGroup, NRadioButton, NSpace, NCode, NText, NEmpty } from 'naive-ui';
import Chart from '../components/Chart.vue';
import { api, fmtDuration } from '../api';

const COLORS = { ok: '#18a058', failed: '#d03050', blocked: '#f0a020', bar: '#2080f0' };

const days = ref(14);
const stats = ref<any>(null);
const overview = ref<any>(null);

async function load() {
  [stats.value, overview.value] = await Promise.all([api('GET', `/api/stats?days=${days.value}`), api('GET', '/api/overview')]);
}
onMounted(load);
watch(days, load);

const t = computed(() => stats.value?.totals ?? {});
const successRate = computed(() => {
  const done = (t.value.ok ?? 0) + (t.value.failed ?? 0);
  return done ? ((t.value.ok / done) * 100).toFixed(1) : '-';
});

/** Fill missing days so the trend axis is continuous. */
const dailyFilled = computed(() => {
  const map = new Map<string, any>((stats.value?.daily ?? []).map((d: any) => [d.day, d]));
  const out: any[] = [];
  for (let i = days.value - 1; i >= 0; i--) {
    const d = new Date(Date.now() - i * 86400_000);
    const key = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
    out.push(map.get(key) ?? { day: key, ok: 0, failed: 0, blocked: 0 });
  }
  return out;
});

const trendOption = computed(() => ({
  tooltip: { trigger: 'axis' },
  legend: { data: ['成功', '失败', '拦截'], top: 0 },
  grid: { left: 40, right: 16, top: 32, bottom: 28 },
  xAxis: { type: 'category', data: dailyFilled.value.map((d) => d.day.slice(5)) },
  yAxis: { type: 'value', minInterval: 1 },
  series: [
    { name: '成功', type: 'bar', stack: 's', data: dailyFilled.value.map((d) => d.ok), itemStyle: { color: COLORS.ok } },
    { name: '失败', type: 'bar', stack: 's', data: dailyFilled.value.map((d) => d.failed), itemStyle: { color: COLORS.failed } },
    { name: '拦截', type: 'bar', stack: 's', data: dailyFilled.value.map((d) => d.blocked), itemStyle: { color: COLORS.blocked } },
  ],
}));

const hbar = (rows: { name: string; total: number }[], color = COLORS.bar) => ({
  tooltip: { trigger: 'axis', axisPointer: { type: 'shadow' } },
  grid: { left: 120, right: 24, top: 8, bottom: 20 },
  xAxis: { type: 'value', minInterval: 1 },
  yAxis: { type: 'category', data: [...rows].reverse().map((r) => r.name), axisLabel: { width: 110, overflow: 'truncate' } },
  series: [{ type: 'bar', data: [...rows].reverse().map((r) => r.total), itemStyle: { color }, barMaxWidth: 18 }],
});

const serverOption = computed(() => hbar(stats.value?.byServer ?? []));
const commandOption = computed(() => hbar(stats.value?.topCommands ?? []));
const tokenOption = computed(() => hbar(stats.value?.byToken ?? []));

const mcpConfig = computed(() => {
  const url = `${overview.value?.publicUrl ?? location.origin}/mcp`;
  return `claude mcp add --transport http mcp-shell ${url} --header "Authorization: Bearer <你的令牌>"`;
});
</script>

<template>
  <NSpace vertical :size="16">
    <NSpace justify="space-between" align="center">
      <NText depth="3">统计范围</NText>
      <NRadioGroup v-model:value="days" size="small">
        <NRadioButton :value="1">今天</NRadioButton>
        <NRadioButton :value="7">7 天</NRadioButton>
        <NRadioButton :value="14">14 天</NRadioButton>
        <NRadioButton :value="30">30 天</NRadioButton>
      </NRadioGroup>
    </NSpace>

    <NGrid :cols="6" :x-gap="12" :y-gap="12" responsive="screen" item-responsive>
      <NGi span="6 m:1"><NCard size="small"><NStatistic label="执行总数" :value="t.total ?? 0" /></NCard></NGi>
      <NGi span="6 m:1"><NCard size="small"><NStatistic label="成功率" :value="successRate"><template #suffix>%</template></NStatistic></NCard></NGi>
      <NGi span="6 m:1"><NCard size="small"><NStatistic label="失败" :value="t.failed ?? 0" /></NCard></NGi>
      <NGi span="6 m:1"><NCard size="small"><NStatistic label="策略拦截" :value="t.blocked ?? 0" /></NCard></NGi>
      <NGi span="6 m:1"><NCard size="small"><NStatistic label="平均耗时" :value="fmtDuration(t.avg_duration_ms ? Math.round(t.avg_duration_ms) : null)" /></NCard></NGi>
      <NGi span="6 m:1"><NCard size="small"><NStatistic label="使用 sudo" :value="t.sudo ?? 0" /></NCard></NGi>
    </NGrid>

    <NCard title="每日执行趋势" size="small">
      <Chart v-if="t.total" :option="trendOption" />
      <NEmpty v-else description="暂无数据" />
    </NCard>

    <NGrid :cols="3" :x-gap="12" :y-gap="12" responsive="screen" item-responsive>
      <NGi span="3 l:1">
        <NCard title="服务器排行" size="small">
          <Chart v-if="stats?.byServer?.length" :option="serverOption" height="260px" />
          <NEmpty v-else description="暂无数据" />
        </NCard>
      </NGi>
      <NGi span="3 l:1">
        <NCard title="高频命令" size="small">
          <Chart v-if="stats?.topCommands?.length" :option="commandOption" height="260px" />
          <NEmpty v-else description="暂无数据" />
        </NCard>
      </NGi>
      <NGi span="3 l:1">
        <NCard title="按客户端令牌" size="small">
          <Chart v-if="stats?.byToken?.length" :option="tokenOption" height="260px" />
          <NEmpty v-else description="暂无数据" />
        </NCard>
      </NGi>
    </NGrid>

    <NCard title="运行状态" size="small">
      <NGrid :cols="4" :x-gap="12">
        <NGi><NStatistic label="服务器" :value="overview?.servers ?? 0" /></NGi>
        <NGi><NStatistic label="MCP 会话" :value="overview?.mcpSessions ?? 0" /></NGi>
        <NGi><NStatistic label="运行中任务" :value="overview?.runningTasks ?? 0" /></NGi>
        <NGi><NStatistic label="SSH 连接" :value="overview?.sshConnections?.length ?? 0" /></NGi>
      </NGrid>
      <div style="margin-top: 16px">
        <NText depth="3">在 Claude Code 中接入：</NText>
        <NCode :code="mcpConfig" language="bash" word-wrap style="margin-top: 6px" />
      </div>
    </NCard>
  </NSpace>
</template>
