<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
// 按需引入 echarts 能力，避免全量打包（约减少 60% 体积）
import * as echarts from 'echarts/core'
import { LineChart } from 'echarts/charts'
import {
  AxisPointerComponent,
  GridComponent,
  LegendComponent,
  TooltipComponent
} from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'

echarts.use([
  LineChart,
  GridComponent,
  LegendComponent,
  TooltipComponent,
  AxisPointerComponent,
  CanvasRenderer
])

const props = defineProps<{
  title: string
  timestamps: number[]
  series: { name: string; color: string; data: (number | null)[] }[]
  unit?: string
  maxY?: number
  connectGroup?: string
  loading?: boolean
  autoBytes?: boolean
}>()

const chartEl = ref<HTMLDivElement | null>(null)
let chart: echarts.ECharts | null = null
let observer: MutationObserver | null = null
let resizeObs: ResizeObserver | null = null

const isEmpty = computed(() => !props.timestamps.length || props.series.every(s => s.data.every(v => v === null || v === undefined)))

/** 自适应字节速率单位：根据所有序列中的最大值决定 B/s / KB/s / MB/s / GB/s */
const byteUnitInfo = computed(() => {
  if (!props.autoBytes) return { label: props.unit || '', factor: 1 }
  let maxVal = 0
  for (const s of props.series) {
    for (const v of s.data) {
      if (typeof v === 'number' && v > maxVal) maxVal = v
    }
  }
  if (maxVal >= 1024 ** 3) return { label: 'GB/s', factor: 1024 ** 3 }
  if (maxVal >= 1024 ** 2) return { label: 'MB/s', factor: 1024 ** 2 }
  if (maxVal >= 1024) return { label: 'KB/s', factor: 1024 }
  return { label: 'B/s', factor: 1 }
})

const displayUnit = computed(() => byteUnitInfo.value.label)

/** 每条曲线的区间 Max / Avg 摘要 */
const statsSummary = computed(() => {
  if (isEmpty.value) return []
  const factor = byteUnitInfo.value.factor
  return props.series.map(s => {
    const nums = s.data.filter((v): v is number => typeof v === 'number' && Number.isFinite(v))
    if (!nums.length) return { name: s.name, color: s.color, max: '—', avg: '—' }
    const max = Math.max(...nums) / factor
    const avg = nums.reduce((a, b) => a + b, 0) / nums.length / factor
    const fmt = (n: number) => (n >= 100 ? n.toFixed(0) : n.toFixed(1))
    return {
      name: s.name,
      color: s.color,
      max: fmt(max),
      avg: fmt(avg)
    }
  })
})

function isDark(): boolean {
  return document.documentElement.classList.contains('dark')
}

function fmtTime(ts: number) {
  const d = new Date(ts * 1000)
  const mm = String(d.getMonth() + 1).padStart(2, '0')
  const dd = String(d.getDate()).padStart(2, '0')
  const hh = String(d.getHours()).padStart(2, '0')
  const mi = String(d.getMinutes()).padStart(2, '0')
  return `${mm}-${dd} ${hh}:${mi}`
}

function render() {
  if (!chart) return
  if (isEmpty.value) {
    chart.clear()
    return
  }
  const dark = isDark()
  const gridColor = dark ? '#1e293b' : '#e2e8f0'
  const tickColor = dark ? '#64748b' : '#94a3b8'
  const tooltipBg = dark ? 'rgba(15, 23, 42, 0.92)' : 'rgba(255, 255, 255, 0.94)'
  const tooltipBorder = dark ? '#334155' : '#cbd5e1'
  const tooltipText = dark ? '#f1f5f9' : '#0f172a'

  const factor = byteUnitInfo.value.factor
  const unitLabel = displayUnit.value

  chart.setOption({
    backgroundColor: 'transparent',
    tooltip: {
      trigger: 'axis',
      backgroundColor: tooltipBg,
      borderColor: tooltipBorder,
      borderWidth: 1,
      padding: [8, 12],
      textStyle: { color: tooltipText, fontSize: 12 },
      extraCssText: 'box-shadow: 0 10px 25px -5px rgba(0,0,0,0.2); backdrop-filter: blur(8px); border-radius: 8px;',
      valueFormatter: (val: any) => {
        if (val === null || val === undefined || Number.isNaN(Number(val))) return '—'
        return `${Number(val).toFixed(factor === 1 ? 1 : 2)}${unitLabel ? ' ' + unitLabel : ''}`
      }
    },
    legend: {
      type: 'scroll',
      right: 8,
      top: 0,
      textStyle: { color: tickColor, fontSize: 11 },
      pageTextStyle: { color: tickColor }
    },
    grid: { left: 48, right: 16, top: 32, bottom: 26 },
    xAxis: {
      type: 'category',
      data: props.timestamps.map(fmtTime),
      axisLabel: { color: tickColor, fontSize: 11 },
      axisLine: { lineStyle: { color: gridColor } }
    },
    yAxis: {
      type: 'value',
      max: props.maxY,
      axisLabel: {
        color: tickColor,
        fontSize: 11,
        formatter: (v: number) => `${v}${unitLabel}`
      },
      splitLine: { lineStyle: { color: gridColor } }
    },
    series: props.series.map(s => ({
      name: s.name,
      type: 'line',
      showSymbol: false,
      connectNulls: false,
      smooth: 0.25,
      lineStyle: { width: 2, color: s.color },
      itemStyle: { color: s.color },
      data: s.data.map(v => (typeof v === 'number' ? +(v / factor).toFixed(2) : null))
    }))
  }, true)
}

onMounted(() => {
  if (chartEl.value) {
    chart = echarts.init(chartEl.value)
    if (props.connectGroup) {
      chart.group = props.connectGroup
      echarts.connect(props.connectGroup)
    }
    render()

    resizeObs = new ResizeObserver(() => chart?.resize())
    resizeObs.observe(chartEl.value)

    // 监听暗黑/明亮主题切换以自适应图表网格与刻度
    observer = new MutationObserver(() => render())
    observer.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['class']
    })
  }
})

watch(() => [props.timestamps, props.series, props.autoBytes], render, { deep: true })

onBeforeUnmount(() => {
  resizeObs?.disconnect()
  observer?.disconnect()
  chart?.dispose()
})
</script>

<template>
  <div class="glass-card rounded-2xl p-5">
    <div class="mb-2 flex flex-wrap items-center justify-between gap-2">
      <div class="text-xs font-semibold tracking-wide" style="color: var(--text-main);">
        {{ title }}
        <span v-if="autoBytes && !isEmpty" class="ml-1 font-mono text-[10px] font-normal text-cyan-500">({{ displayUnit }})</span>
      </div>
      <slot name="header-extra"></slot>
    </div>

    <!-- 区间统计摘要 (Max / Avg) -->
    <div v-if="statsSummary.length" class="mb-2 flex flex-wrap items-center gap-x-3 gap-y-1 font-mono text-[10px]" style="color: var(--text-muted);">
      <span v-for="st in statsSummary" :key="st.name" class="inline-flex items-center gap-1">
        <span class="h-1.5 w-1.5 rounded-full" :style="{ backgroundColor: st.color }"></span>
        <span>{{ st.name }}:</span>
        <span>均 <b style="color: var(--text-secondary);">{{ st.avg }}</b></span>
        <span>峰 <b style="color: var(--text-secondary);">{{ st.max }}</b>{{ displayUnit }}</span>
      </span>
    </div>

    <div class="relative h-60 w-full">
      <div ref="chartEl" class="h-full w-full"></div>

      <!-- 加载中骨架遮罩 -->
      <div
        v-if="loading"
        class="absolute inset-0 flex items-center justify-center rounded-xl backdrop-blur-[2px]"
        style="background-color: var(--sub-glass-bg);"
      >
        <div class="flex items-center gap-2 font-mono text-xs" style="color: var(--text-muted);">
          <span class="h-2 w-2 animate-ping rounded-full bg-cyan-500"></span>
          加载历史曲线中...
        </div>
      </div>

      <!-- 空数据占位 -->
      <div
        v-else-if="isEmpty"
        class="absolute inset-0 flex flex-col items-center justify-center rounded-xl text-center font-mono text-xs"
        style="color: var(--text-faint);"
      >
        <svg class="mb-1.5 h-6 w-6 opacity-50" fill="none" viewBox="0 0 24 24" stroke="currentColor">
          <path stroke-linecap="round" stroke-linejoin="round" stroke-width="1.5" d="M7 12l3-3 3 3 4-4M8 21l4-4 4 4M3 4h18M4 4h16v12a1 1 0 01-1 1H5a1 1 0 01-1-1V4z"/>
        </svg>
        <span>当前时间段暂无采样数据</span>
      </div>
    </div>
  </div>
</template>
