<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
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
}>()

const chartEl = ref<HTMLDivElement | null>(null)
let chart: echarts.ECharts | null = null
let observer: MutationObserver | null = null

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
  const dark = isDark()
  const gridColor = dark ? '#1e293b' : '#e2e8f0'
  const tickColor = dark ? '#64748b' : '#94a3b8'
  const tooltipBg = dark ? 'rgba(15, 23, 42, 0.92)' : 'rgba(255, 255, 255, 0.94)'
  const tooltipBorder = dark ? '#334155' : '#cbd5e1'
  const tooltipText = dark ? '#f1f5f9' : '#0f172a'

  chart.setOption({
    backgroundColor: 'transparent',
    tooltip: {
      trigger: 'axis',
      backgroundColor: tooltipBg,
      borderColor: tooltipBorder,
      borderWidth: 1,
      padding: [8, 12],
      textStyle: { color: tooltipText, fontSize: 12 },
      extraCssText: 'box-shadow: 0 10px 25px -5px rgba(0,0,0,0.2); backdrop-filter: blur(8px); border-radius: 8px;'
    },
    legend: {
      type: 'scroll',
      right: 8,
      top: 0,
      textStyle: { color: tickColor, fontSize: 11 },
      pageTextStyle: { color: tickColor }
    },
    grid: { left: 44, right: 16, top: 32, bottom: 26 },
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
        formatter: `{value}${props.unit || ''}`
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
      data: s.data
    }))
  }, true)
}

function onResize() {
  chart?.resize()
}

onMounted(() => {
  if (chartEl.value) {
    chart = echarts.init(chartEl.value)
    render()
    window.addEventListener('resize', onResize)

    // 监听暗黑/明亮主题切换以自适应图表网格与刻度
    observer = new MutationObserver(() => render())
    observer.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['class']
    })
  }
})

watch(() => [props.timestamps, props.series], render, { deep: true })

onBeforeUnmount(() => {
  window.removeEventListener('resize', onResize)
  observer?.disconnect()
  chart?.dispose()
})
</script>

<template>
  <div class="glass-card rounded-2xl p-5">
    <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
      <div class="text-xs font-semibold tracking-wide" style="color: var(--text-main);">{{ title }}</div>
      <slot name="header-extra"></slot>
    </div>
    <div ref="chartEl" class="h-60 w-full"></div>
  </div>
</template>
