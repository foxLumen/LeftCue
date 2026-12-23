import * as echarts from 'echarts/core'
import { LineChart } from 'echarts/charts'
import { GridComponent } from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'
echarts.use([LineChart, GridComponent, CanvasRenderer])

// Draw one peak per horizontal pixel so narrow spikes remain visible in long windows.
export function overview(host: HTMLElement) {
  let instance: echarts.ECharts | undefined
  function draw(values: (number | null)[], max: number) {
    const width = host.clientWidth
    if (!width || !host.clientHeight) return
    const points = Array<number | null>(Math.min(width, values.length)).fill(null)
    values.forEach((value, i) => {
      if (value == null) return
      const j = Math.floor((i * points.length) / values.length)
      points[j] = Math.max(points[j] ?? 0, value)
    })
    if (!instance) instance = echarts.init(host, null, { renderer: 'canvas' })
    if (width !== instance.getWidth()) instance.resize()
    const color = getComputedStyle(host).color
    instance.setOption({
      animation: false,
      grid: { top: 1, left: 0, right: 0, bottom: 1 },
      xAxis: { type: 'category', show: false, boundaryGap: false },
      yAxis: { type: 'value', min: 0, max, show: false },
      series: [
        {
          type: 'line',
          silent: true,
          connectNulls: false,
          showSymbol: points.includes(null),
          symbol: 'circle',
          symbolSize: 2.5,
          itemStyle: { color },
          data: points.map((v) => v ?? '-'),
          lineStyle: { color, width: 1.2 },
          areaStyle: { color, opacity: 0.23 },
        },
      ],
    })
  }
  return { draw, dispose: () => instance?.dispose() }
}
