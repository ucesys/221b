// The parts of Apache ECharts the charts use, and nothing else (MX-09):
// line and bar series on a time axis, the tooltip, the marks of moments
// and limits, the band of a usual range, the brush that narrows the window, drawn on canvas. The
// module is loaded only when a chart is first drawn, so the rest of the
// app does not carry it.
import { use as register, init, connect, type ECharts, type EChartsCoreOption } from 'echarts/core'
import { BarChart, LineChart } from 'echarts/charts'
import { BrushComponent, GridComponent, MarkAreaComponent, MarkLineComponent, TooltipComponent } from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'

register([LineChart, BarChart, GridComponent, TooltipComponent, MarkAreaComponent, MarkLineComponent, BrushComponent, CanvasRenderer])

export { init, connect }
export type { ECharts, EChartsCoreOption }
