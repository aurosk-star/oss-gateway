import { SelectField } from "@/components/ui/select"
import { useQuery } from "@tanstack/react-query"
import { CalendarDays, Files, HardDrive, UploadCloud } from "lucide-react"
import { lazy, Suspense, useState } from "react"
import { Button } from "@/components/ui/button"
import { Card, CardAction, CardContent, CardHeader, CardTitle } from "@/components/ui/card"
import { FieldLabel } from "@/components/ui/field"
import { ErrorNotice, formatBytes, Loading } from "@/components/workspace-ui"
import { api, hasPermission, sessionQuery } from "@/lib/api"

import type { SizePoint, TrendPoint } from "./dashboard-charts"
interface DashboardSummary {
  image_count: number
  file_count: number
  total_size: number
  today_uploads: number
  month_uploads: number
  upload_trend: TrendPoint[]
  format_stats: { format: string; count: number; size: number }[]
  size_distribution: SizePoint[]
}

interface Version {
  current_version: string
  latest?: { tag_name: string }
  update_available?: boolean
  release_error?: string
}

const periods = [
  { value: "recent", label: "最近 7 天" },
  { value: "week", label: "按周" },
  { value: "month", label: "按月" },
  { value: "day", label: "按日" },
  { value: "year", label: "按年" },
]
const Trend = lazy(() => import("./dashboard-charts").then(({ Trend }) => ({ default: Trend })))
const FormatTrend = lazy(() => import("./dashboard-charts").then(({ FormatTrend }) => ({ default: FormatTrend })))
const SizeDistribution = lazy(() => import("./dashboard-charts").then(({ SizeDistribution }) => ({ default: SizeDistribution })))

export function Dashboard() {
  const user = useQuery(sessionQuery).data
  const [period, setPeriod] = useState("recent")
  const summary = useQuery({
    queryKey: ["dashboard", user?.id], enabled: Boolean(user),
    queryFn: ({ signal }) => api<DashboardSummary>("/stats/overview", { signal }),
  })
  const history = useQuery({
    queryKey: ["dashboard", user?.id, period], enabled: period !== "recent" && Boolean(user),
    queryFn: ({ signal }) => api<TrendPoint[]>("/stats/uploads?period=" + period, { signal }),
  })
  const data = summary.data
  const trend = period === "recent" ? data?.upload_trend : history.data

  return (
    <>
      <h1 className="text-3xl font-semibold tracking-tight sm:text-4xl">OSS 网关总览</h1>
      {summary.isPending ? <Loading>正在读取对象统计</Loading> : null}
      {summary.isError ? <ErrorNotice error={summary.error} retry={() => void summary.refetch()} /> : null}
      {data ? (
        <>
          <div className="grid grid-cols-2 gap-3 xl:grid-cols-4">
            {([
              ["对象总数", data.image_count + data.file_count, Files, `${data.image_count} 张图片 · ${data.file_count} 个私有文件`],
              ["对象用量", formatBytes(data.total_size), HardDrive],
              ["今日上传", data.today_uploads, UploadCloud],
              ["本月上传", data.month_uploads, CalendarDays],
            ] as const).map(([label, value, Icon, detail]) => (
              <Card key={label} className="gap-2 sm:[--card-spacing:--spacing(5)]">
                <CardHeader className="grid-cols-[1fr_auto] items-center">
                  <CardTitle className="text-sm text-muted-foreground">{label}</CardTitle>
                  <Icon className="size-4 text-muted-foreground" aria-hidden="true" />
                </CardHeader>
                <CardContent>
                  <p className="text-2xl font-semibold tabular-nums sm:text-3xl">{value}</p>
                  {detail ? <p className="mt-1 text-xs text-muted-foreground">{detail}</p> : null}
                </CardContent>
              </Card>
            ))}
          </div>
          <Card className="min-w-0" role="region" aria-labelledby="upload-trend-heading">
            <CardHeader className="items-center">
              <CardTitle><h2 id="upload-trend-heading">上传趋势</h2></CardTitle>
              <CardAction>
                <FieldLabel className="sr-only" htmlFor="trend-period">统计时段</FieldLabel>
                <SelectField
                  id="trend-period"
                  value={period}
                  items={periods}
                  onValueChange={(value) => { if (value !== null) setPeriod(value) }}
                  size="sm"
                />
              </CardAction>
            </CardHeader>
            <CardContent>
              {period !== "recent" && history.isError ? <ErrorNotice error={history.error} retry={() => void history.refetch()} /> : null}
              {period !== "recent" && history.isPending ? <Loading>正在读取趋势</Loading> : null}
              {trend ? (
                <Suspense fallback={<ChartLoading className="h-52" />}>
                  <Trend points={trend} />
                </Suspense>
              ) : null}
            </CardContent>
          </Card>
          <Card className="min-w-0" role="region" aria-labelledby="format-trend-heading">
            <CardHeader><CardTitle><h2 id="format-trend-heading">对象格式趋势</h2></CardTitle></CardHeader>
            <CardContent>
              {period !== "recent" && history.isError ? <ErrorNotice error={history.error} retry={() => void history.refetch()} /> : null}
              {period !== "recent" && history.isPending ? <Loading>正在读取格式趋势</Loading> : null}
              {trend ? (
                <Suspense fallback={<ChartLoading className="h-56" />}>
                  <FormatTrend points={trend} />
                </Suspense>
              ) : null}
            </CardContent>
          </Card>
          <div className="grid gap-4 lg:grid-cols-2">
            <Card>
              <CardHeader><CardTitle><h2>对象格式</h2></CardTitle></CardHeader>
              <CardContent>
                {data.format_stats.length ? (
                  <dl className="divide-y text-sm">
                    {data.format_stats.map((row) => (
                      <div key={row.format} className="flex justify-between gap-4 py-2">
                        <dt className="min-w-0 [overflow-wrap:anywhere]">{row.format}</dt>
                        <dd className="shrink-0 tabular-nums">{row.count} 个 · {formatBytes(row.size)}</dd>
                      </div>
                    ))}
                  </dl>
                ) : <p className="text-sm text-muted-foreground">暂无对象。</p>}
              </CardContent>
            </Card>
            <Card className="min-w-0" role="region" aria-labelledby="size-distribution-heading">
              <CardHeader><CardTitle><h2 id="size-distribution-heading">大小分布</h2></CardTitle></CardHeader>
              <CardContent>
                <Suspense fallback={<ChartLoading className="h-56" />}>
                  <SizeDistribution points={data.size_distribution} />
                </Suspense>
              </CardContent>
            </Card>
          </div>
        </>
      ) : null}
      {user && (user.role === 1 || hasPermission(user, "setting:list")) ? <SystemVersion userID={user.id} /> : null}
    </>
  )
}

function ChartLoading({ className }: { className: string }) {
  return <div className={className}><Loading>正在加载图表</Loading></div>
}

function SystemVersion({ userID }: { userID: number }) {
  const [check, setCheck] = useState(false)
  const version = useQuery({
    queryKey: ["system-version", userID, check],
    queryFn: ({ signal }) => api<Version>("/system/version" + (check ? "?check=1" : ""), { signal }),
    staleTime: 60_000,
  })
  return (
    <Card>
      <CardHeader className="items-center">
        <CardTitle><h2>系统版本</h2></CardTitle>
        <CardAction><Button variant="outline" disabled={version.isFetching} onClick={() => check ? void version.refetch() : setCheck(true)}>检查更新</Button></CardAction>
      </CardHeader>
      <CardContent>
        {version.isPending ? <Loading>正在读取版本</Loading> : null}
        {version.isError ? <ErrorNotice error={version.error} retry={() => void version.refetch()} /> : null}
        {version.data ? (
          <p className="text-sm text-muted-foreground">
            当前版本 {version.data.current_version}
            {version.data.latest ? ` · 最新版本 ${version.data.latest.tag_name}` : ""}
            {version.data.release_error ? ` · ${version.data.release_error}` : ""}
          </p>
        ) : null}
      </CardContent>
    </Card>
  )
}
