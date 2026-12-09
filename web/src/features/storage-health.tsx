import { useQuery } from "@tanstack/react-query"
import { useState } from "react"
import { Badge } from "@/components/ui/badge"
import { Card, CardContent } from "@/components/ui/card"
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { ErrorNotice, Loading } from "@/components/workspace-ui"
import { storageTableStyles } from "@/features/storage-table"
import { api } from "@/lib/api"
import { cn } from "@/lib/utils"

const statusLabels = {
  healthy: "正常",
  failed: "异常",
  paused: "已暂停",
  pending: "待检测",
  stale: "检测中断",
}

type StorageCheck = {
  slot: string
  checked_at: string
  success: boolean
  duration_ms: number
  message?: string
}

interface StorageHealthView {
  interval_seconds: number
  slots: number
  window_start: string
  window_end: string
  buckets: {
    id: number
    name: string
    type: string
    status: keyof typeof statusLabels
    success_rate: number | null
    p50_ms: number | null
    checks: StorageCheck[]
  }[]
}

const clock = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", hourCycle: "h23" })
const timestamp = new Intl.DateTimeFormat("zh-CN", { dateStyle: "short", timeStyle: "medium" })
const number = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 1 })

function duration(ms: number) {
  return ms < 1000 ? number.format(ms) + " ms" : number.format(ms / 1000) + " s"
}

export function StorageHealth({ userID, providerNames }: { userID: number; providerNames: Record<string, string> }) {
  const [detail, setDetail] = useState<{ bucket: string; check: StorageCheck }>()
  const health = useQuery({
    queryKey: ["storage-health", userID],
    queryFn: ({ signal }) => api<StorageHealthView>("/buckets/health", { signal }),
    refetchInterval: 30_000,
  })
  const report = health.data
  const times = report ? Array.from({ length: report.slots }, (_, i) =>
    Date.parse(report.window_start) + i * report.interval_seconds * 1000) : []

  return (
    <section className="flex min-w-0 flex-col gap-3" aria-labelledby="storage-health-heading">
      <header className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
        <h2 id="storage-health-heading" className="text-xl font-semibold tracking-tight">存储健康监控</h2>
        {report ? <p className="text-sm text-muted-foreground">每 {report.interval_seconds / 60} 分钟检测 · 最近 {report.slots * report.interval_seconds / 3600} 小时</p> : null}
      </header>
      <Card className={storageTableStyles.card}>
        {health.isPending || health.isError || report?.buckets.length === 0 ? (
          <CardContent className="flex flex-col gap-3 py-4">
            {health.isPending ? <Loading>正在读取检测记录</Loading> : null}
            {health.isError ? <ErrorNotice error={health.error} retry={() => void health.refetch()} /> : null}
            {report?.buckets.length === 0 ? <p className="text-sm text-muted-foreground">暂无存储源。</p> : null}
          </CardContent>
        ) : null}
        {report && report.buckets.length > 0 ? (
          <Table className={cn(storageTableStyles.table, "min-w-[48rem]")}>
            <TableHeader className={storageTableStyles.header}>
              <TableRow>
                <TableHead scope="col" className={storageTableStyles.cell}>存储源</TableHead>
                <TableHead scope="col" className={storageTableStyles.cell}>类型</TableHead>
                <TableHead scope="col" className={storageTableStyles.cell}>状态</TableHead>
                <TableHead scope="col" className={storageTableStyles.cell}>成功率</TableHead>
                <TableHead scope="col" className={storageTableStyles.cell} title="成功检测的耗时中位数">耗时 P50</TableHead>
                <TableHead scope="col" className={cn(storageTableStyles.cell, "min-w-76")}>
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-xs text-muted-foreground">{clock.format(new Date(report.window_start))}</span>
                    <span>检测记录</span>
                    <span className="text-xs text-muted-foreground">{clock.format(new Date(report.window_end))}</span>
                  </div>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody className={storageTableStyles.body}>
              {report.buckets.map((bucket) => {
                const checks = new Map(bucket.checks.map((check) => [Date.parse(check.slot), check]))
                return (
                  <TableRow key={bucket.id} className={storageTableStyles.row}>
                    <TableHead scope="row" className={storageTableStyles.name}>{bucket.name}</TableHead>
                    <TableCell className={storageTableStyles.cell}>{providerNames[bucket.type] ?? bucket.type}</TableCell>
                    <TableCell className={storageTableStyles.cell}>
                      <Badge variant={bucket.status === "failed" ? "destructive" : "outline"}
                        className={cn(bucket.status === "healthy" && "border-storage-healthy/25 bg-storage-healthy/10 text-storage-healthy")}>
                        <span aria-hidden="true" className="size-1.5 rounded-full bg-current" />
                        {statusLabels[bucket.status]}
                      </Badge>
                    </TableCell>
                    <TableCell className={cn(storageTableStyles.cell, "tabular-nums")}>{bucket.success_rate === null ? "—" : number.format(bucket.success_rate) + "%"}</TableCell>
                    <TableCell className={cn(storageTableStyles.cell, "tabular-nums")}>{bucket.p50_ms === null ? "—" : duration(bucket.p50_ms)}</TableCell>
                    <TableCell className={storageTableStyles.cell}>
                      <div className="flex h-6 items-center gap-0.5">
                        {times.map((time) => {
                          const check = checks.get(time)
                          if (!check) return <span key={time} className="h-4 min-w-0 flex-1 rounded-full bg-muted" title={clock.format(time) + " · 无记录"} />
                          const label = timestamp.format(new Date(check.checked_at)) + " · " + (check.success ? "检测成功" : "检测失败")
                          return <button type="button" key={time} aria-label={label} title={label + " · " + duration(check.duration_ms)}
                            className={cn("h-5 min-w-0 flex-1 rounded-full outline-offset-2 hover:opacity-70 focus-visible:outline-2 focus-visible:outline-ring",
                              check.success ? "bg-storage-healthy" : "bg-destructive")}
                            onClick={() => setDetail({ bucket: bucket.name, check })} />
                        })}
                      </div>
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        ) : null}
      </Card>
      {detail ? (
        <Dialog open onOpenChange={(open) => { if (!open) setDetail(undefined) }}>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>{detail.bucket}</DialogTitle>
              <DialogDescription>{timestamp.format(new Date(detail.check.checked_at))}</DialogDescription>
            </DialogHeader>
            <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2">
              <dt className="text-muted-foreground">结果</dt><dd>{detail.check.success ? "检测成功" : "检测失败"}</dd>
              <dt className="text-muted-foreground">耗时</dt><dd>{duration(detail.check.duration_ms)}</dd>
              {detail.check.message ? <><dt className="text-muted-foreground">原因</dt><dd>{detail.check.message}</dd></> : null}
            </dl>
          </DialogContent>
        </Dialog>
      ) : null}
    </section>
  )
}
