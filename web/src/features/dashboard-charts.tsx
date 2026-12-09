import { Bar, BarChart, CartesianGrid, LabelList, Rectangle, XAxis, YAxis } from "recharts"
import { ChartContainer, ChartLegend, ChartLegendContent, ChartTooltip, ChartTooltipContent, type ChartConfig } from "@/components/ui/chart"

export interface TrendPoint { date: string; images: number; files: number; formats?: Record<string, number> }
export interface SizePoint { range: string; count: number }

const trendConfig = {
  images: { label: "图片", theme: { light: "var(--chart-5)", dark: "var(--chart-1)" } },
  files: { label: "私有文件", color: "var(--storage-healthy)" },
} satisfies ChartConfig
const sizeConfig = {
  count: { label: "对象数量", theme: { light: "var(--chart-5)", dark: "var(--chart-1)" } },
} satisfies ChartConfig
const formatHues = [264, 155, 308, 48, 12] as const

export function Trend({ points }: { points: TrendPoint[] }) {
  if (!points.length) return <p className="text-sm text-muted-foreground">该时段暂无统计。</p>

  return (
    <div className="overflow-x-auto">
      <ChartContainer config={trendConfig} className="h-52 w-full aspect-auto" style={{ minWidth: points.length * 42 }}>
        <BarChart accessibilityLayer title="各时段上传数量" data={points}>
          <CartesianGrid vertical={false} />
          <XAxis
            dataKey="date"
            tickLine={false}
            axisLine={false}
            tickMargin={8}
            tickFormatter={(date: string) => date.length === 10 ? date.slice(5) : date}
          />
          <YAxis allowDecimals={false} width="auto" tickLine={false} axisLine={false} />
          <ChartTooltip content={<ChartTooltipContent />} />
          <ChartLegend content={<ChartLegendContent />} />
          <Bar dataKey="images" maxBarSize={28} radius={[4, 4, 0, 0]} fill="var(--color-images)" isAnimationActive={false} />
          <Bar dataKey="files" maxBarSize={28} radius={[4, 4, 0, 0]} fill="var(--color-files)" isAnimationActive={false} />
        </BarChart>
      </ChartContainer>
    </div>
  )
}

export function FormatTrend({ points }: { points: TrendPoint[] }) {
  const totals = new Map<string, number>()
  for (const point of points) {
    for (const [format, count] of Object.entries(point.formats ?? {})) {
      totals.set(format, (totals.get(format) ?? 0) + count)
    }
  }
  if (!totals.size) return <p className="text-sm text-muted-foreground">所选时段暂无对象上传。</p>

  const formats = [...totals.entries()].sort(([a, countA], [b, countB]) => countB - countA || a.localeCompare(b))
  const primary = formats.slice(0, formatHues.length)
  const remaining = formats.slice(formatHues.length)
  const config: ChartConfig = {}
  primary.forEach(([format], index) => {
    const hue = formatHues[index]
    config[`format-${index}`] = {
      label: format || "未知格式",
      theme: { light: `oklch(0.52 0.15 ${hue})`, dark: `oklch(0.72 0.15 ${hue})` },
    }
  })
  if (remaining.length) config.other = { label: "其他格式", color: "var(--chart-2)" }

  const chartData = points.map(({ date, formats = {} }) => {
    const row: Record<string, string | number | undefined> = { date }
    primary.forEach(([format], index) => { row[`format-${index}`] = formats[format] })
    if (remaining.length) {
      row.other = remaining.reduce((count, [format]) => count + (formats[format] ?? 0), 0) || undefined
    }
    return row
  })

  return (
    <div className="overflow-x-auto">
      <ChartContainer config={config} className="h-56 w-full aspect-auto" style={{ minWidth: points.length * 42 }}>
        <BarChart accessibilityLayer title="各时段按格式统计的对象上传数量" data={chartData}>
          <CartesianGrid vertical={false} />
          <XAxis dataKey="date" tickLine={false} axisLine={false} tickMargin={8}
            tickFormatter={(date: string) => date.length === 10 ? date.slice(5) : date}
          />
          <YAxis allowDecimals={false} width="auto" tickLine={false} axisLine={false} />
          <ChartTooltip content={<ChartTooltipContent />} />
          <ChartLegend verticalAlign="top" content={<ChartLegendContent className="flex-wrap justify-start gap-x-4 gap-y-2" />} />
          {Object.keys(config).map((key) => (
            <Bar key={key} dataKey={key} stackId="formats" maxBarSize={28} fill={`var(--color-${key})`} isAnimationActive={false} />
          ))}
        </BarChart>
      </ChartContainer>
    </div>
  )
}

export function SizeDistribution({ points }: { points: SizePoint[] }) {
  if (!points.length) return <p className="text-sm text-muted-foreground">暂无大小分布统计。</p>

  const data = points.map((point) => ({ ...point, countLabel: `${point.count.toLocaleString("zh-CN")}\u00a0个` }))
  const labelWidth = Math.max(...data.map((point) => point.countLabel.length)) * 8 + 8

  return (
    <ChartContainer config={sizeConfig} className="h-56 w-full aspect-auto">
      <BarChart accessibilityLayer title="各大小区间的对象数量" data={data} layout="vertical" margin={{ left: 0, right: labelWidth }}>
        <XAxis type="number" domain={[0, (maximum: number) => Math.max(1, maximum)]} hide />
        <YAxis
          dataKey="range"
          type="category"
          width={104}
          interval={0}
          tickLine={false}
          axisLine={false}
          tickMargin={8}
          tickFormatter={(range: string) => range.replaceAll(" ", "\u00a0")}
        />
        <ChartTooltip cursor={false} content={<ChartTooltipContent />} />
        <Bar
          dataKey="count"
          fill="var(--color-count)"
          maxBarSize={14}
          background={{ fill: "var(--muted)", radius: 4 }}
          shape={<Rectangle radius={4} />}
          isAnimationActive={false}
        >
          <LabelList dataKey="countLabel" position="right" offset={8} fill="var(--foreground)" className="tabular-nums" />
        </Bar>
      </BarChart>
    </ChartContainer>
  )
}
