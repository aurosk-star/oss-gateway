import { AlertDialog, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle, AlertDialogTrigger } from "@/components/ui/alert-dialog"
import { Badge } from "@/components/ui/badge"
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { RefreshCw } from "lucide-react"
import { useEffect, useState, type FormEvent } from "react"
import { Button } from "@/components/ui/button"
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { ErrorNotice, Loading } from "@/components/workspace-ui"
import { api, json, sessionQuery } from "@/lib/api"

interface Session {
  id: string
  created_at: string
  expires_at: string
  current: boolean
}
interface LoginEvent {
  method: string
  created_at: string
}

const timeFormat = new Intl.DateTimeFormat("zh-CN", { dateStyle: "medium", timeStyle: "short" })
const rowsPerPage = 10
type AccountField = "new_username" | "current_password" | "new_password" | "confirm_password"

function remainingValidity(expiresAt: string, now: number) {
  const remaining = Date.parse(expiresAt) - now
  if (!Number.isFinite(remaining)) return "到期时间不可用"
  if (remaining <= 0) return "已过期"
  const minutes = Math.floor(remaining / 60_000)
  if (minutes === 0) return "剩余不到 1 分钟"
  if (minutes < 60) return `剩余 ${minutes} 分钟`
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return `剩余 ${hours} 小时`
  return `剩余 ${Math.floor(hours / 24)} 天`
}

export function Account() {
  const client = useQueryClient()
  const [confirmRevoke, setConfirmRevoke] = useState(false)
  const [validation, setValidation] = useState<{ field?: AccountField; message: string } | null>(null)
  const [requestedSessionPage, setSessionPage] = useState(1)
  const [requestedHistoryPage, setHistoryPage] = useState(1)
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 30_000)
    return () => window.clearInterval(timer)
  }, [])
  const user = useQuery(sessionQuery).data
  const sessionsKey = ["account", user?.id, "sessions"]
  const sessions = useQuery({
    queryKey: sessionsKey, enabled: Boolean(user && user.role !== 2),
    queryFn: ({ signal }) => api<Session[]>("/account/sessions", { signal }),
  })
  const history = useQuery({
    queryKey: ["account", user?.id, "history"], enabled: Boolean(user && user.role !== 2),
    queryFn: ({ signal }) => api<LoginEvent[]>("/account/login-history", { signal }),
  })
  const sessionCount = sessions.data?.length ?? 0
  const sessionPage = Math.min(requestedSessionPage, Math.max(1, Math.ceil(sessionCount / rowsPerPage)))
  const sessionOffset = (sessionPage - 1) * rowsPerPage
  const visibleSessions = sessions.data?.slice(sessionOffset, sessionOffset + rowsPerPage)
  const historyCount = history.data?.length ?? 0
  const historyPage = Math.min(requestedHistoryPage, Math.max(1, Math.ceil(historyCount / rowsPerPage)))
  const historyOffset = (historyPage - 1) * rowsPerPage
  const visibleHistory = history.data?.slice(historyOffset, historyOffset + rowsPerPage)
  async function clearSession() {
    await client.cancelQueries()
    client.setQueryData(sessionQuery.queryKey, null)
    client.removeQueries({ predicate: (query) => query.queryKey[0] !== "session" })
  }

  const revokeAll = useMutation({
    mutationFn: () => api("/account/sessions/revoke", json({ scope: "all" })),
    onSuccess: clearSession,
  })
  const revoke = useMutation({
    mutationFn: (id: string | null) => id
      ? api("/account/sessions/" + id, { method: "DELETE" })
      : api("/account/sessions/revoke", json({ scope: "others" })),
    onSuccess: () => client.invalidateQueries({ queryKey: sessionsKey }),
  })
  const change = useMutation({
    mutationFn: (values: Record<string, string>) => api("/account/change", json(values)),
    onSuccess: clearSession,
  })

  function updateAccount(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (change.isPending) return
    const formElement = event.currentTarget
    const form = new FormData(formElement)
    const current_password = String(form.get("current_password") ?? "")
    const requestedUsername = String(form.get("new_username") ?? "").trim()
    const new_username = requestedUsername === user?.username ? "" : requestedUsername
    const new_password = String(form.get("new_password") ?? "")
    const confirmation = String(form.get("confirm_password") ?? "")
    const usernameLength = Array.from(new_username).length
    const encoder = new TextEncoder()

    function invalid(message: string, field?: AccountField) {
      change.reset()
      setValidation({ field, message })
      const input = field ? formElement.elements.namedItem(field) : null
      if (input instanceof HTMLInputElement) input.focus()
    }

    if (new_username && (usernameLength < 3 || usernameLength > 50)) {
      return invalid("用户名须为 3–50 个字符。", "new_username")
    }
    if (!current_password || encoder.encode(current_password).length > 72) {
      return invalid("请输入有效的当前密码。", "current_password")
    }
    if (new_password && (Array.from(new_password).length < 8 || encoder.encode(new_password).length > 72)) {
      return invalid("新密码至少 8 个字符，最多 72 字节。", "new_password")
    }
    if (new_password !== confirmation) {
      return invalid(confirmation ? "两次输入的新密码不一致。" : "请再次输入新密码。", "confirm_password")
    }
    if (!new_username && !new_password) {
      return invalid("请输入要修改的用户名或密码。")
    }

    setValidation(null)
    change.mutate({
      current_password,
      ...(new_username ? { new_username } : {}),
      ...(new_password ? { new_password } : {}),
    })
  }

  function fieldError(field: AccountField) {
    return validation?.field === field ? validation.message : undefined
  }

  function refreshSessions() {
    setNow(Date.now())
    setSessionPage(1)
    void sessions.refetch()
  }

  if (!user || user.role === 2) return <ErrorNotice error={new Error("请使用账户登录后查看账户设置。")} />

  return (
    <>
      <h1 className="text-3xl font-semibold tracking-tight sm:text-4xl">我的账户</h1>
      <Card aria-labelledby="account-credentials">
        <CardHeader><CardTitle><h2 id="account-credentials">修改账户</h2></CardTitle></CardHeader>
        <CardContent className="flex flex-col gap-4">
          {change.isError ? <ErrorNotice error={change.error} /> : null}
          <form onSubmit={updateAccount} onChange={() => {
            if (validation) setValidation(null)
            if (change.isError) change.reset()
          }} className="max-w-xl">
            <FieldGroup className="gap-4">
              <Field data-invalid={Boolean(fieldError("new_username"))}>
                <FieldLabel htmlFor="account-username">新用户名</FieldLabel>
                <Input id="account-username" name="new_username" autoComplete="username" placeholder={user.username}
                  aria-invalid={Boolean(fieldError("new_username"))} aria-describedby={fieldError("new_username") ? "account-username-error" : undefined} />
                <FieldError id="account-username-error">{fieldError("new_username")}</FieldError>
              </Field>
              <Field data-invalid={Boolean(fieldError("current_password"))}>
                <FieldLabel htmlFor="account-password-current">当前密码</FieldLabel>
                <Input id="account-password-current" name="current_password" type="password" autoComplete="current-password" required
                  aria-invalid={Boolean(fieldError("current_password"))} aria-describedby={fieldError("current_password") ? "account-password-current-error" : undefined} />
                <FieldError id="account-password-current-error">{fieldError("current_password")}</FieldError>
              </Field>
              <FieldGroup className="grid gap-4 sm:grid-cols-2">
                <Field data-invalid={Boolean(fieldError("new_password"))}>
                  <FieldLabel htmlFor="account-password">新密码</FieldLabel>
                  <Input id="account-password" name="new_password" type="password" autoComplete="new-password"
                    aria-invalid={Boolean(fieldError("new_password"))} aria-describedby={fieldError("new_password") ? "account-password-error" : "account-password-hint"} />
                  {fieldError("new_password")
                    ? <FieldError id="account-password-error">{fieldError("new_password")}</FieldError>
                    : <FieldDescription id="account-password-hint">至少 8 个字符</FieldDescription>}
                </Field>
                <Field data-invalid={Boolean(fieldError("confirm_password"))}>
                  <FieldLabel htmlFor="account-password-confirm">确认新密码</FieldLabel>
                  <Input id="account-password-confirm" name="confirm_password" type="password" autoComplete="new-password"
                    aria-invalid={Boolean(fieldError("confirm_password"))} aria-describedby={fieldError("confirm_password") ? "account-password-confirm-error" : undefined} />
                  <FieldError id="account-password-confirm-error">{fieldError("confirm_password")}</FieldError>
                </Field>
              </FieldGroup>
              {validation && !validation.field ? <FieldError>{validation.message}</FieldError> : null}
              <div className="flex flex-wrap items-center gap-3">
                <Button type="submit" disabled={change.isPending}>保存并重新登录</Button>
                <span className="text-sm text-muted-foreground">保存后会撤销所有登录会话。</span>
              </div>
            </FieldGroup>
          </form>
        </CardContent>
      </Card>
      <Card aria-labelledby="account-sessions">
        <CardHeader className="flex flex-wrap items-center justify-between gap-2">
          <CardTitle><h2 id="account-sessions">登录会话</h2></CardTitle>
          <div className="flex flex-wrap gap-2">
            <Button type="button" variant="outline" disabled={sessions.isFetching || revoke.isPending || revokeAll.isPending} onClick={refreshSessions}>
              <RefreshCw data-icon="inline-start" aria-hidden="true" />
              刷新会话
            </Button>
            <Button variant="outline" disabled={revoke.isPending || !sessions.data?.some((item) => !item.current)} onClick={() => revoke.mutate(null)}>撤销其他会话</Button>
            <AlertDialog open={confirmRevoke} onOpenChange={setConfirmRevoke}>
              <AlertDialogTrigger render={<Button variant="outline" />} disabled={revokeAll.isPending}>撤销所有会话</AlertDialogTrigger>
              <AlertDialogContent>
                <AlertDialogHeader>
                  <AlertDialogTitle>撤销所有会话</AlertDialogTitle>
                  <AlertDialogDescription>所有设备上的登录会话都会失效，当前设备也会退出登录。</AlertDialogDescription>
                </AlertDialogHeader>
                <AlertDialogFooter>
                  <AlertDialogCancel>取消</AlertDialogCancel>
                  <Button variant="destructive" onClick={() => {
                    setConfirmRevoke(false)
                    revokeAll.mutate()
                  }}>确认撤销</Button>
                </AlertDialogFooter>
              </AlertDialogContent>
            </AlertDialog>
          </div>
        </CardHeader>
        <CardContent className="space-y-3">
          {sessions.isPending ? <Loading>正在检查会话</Loading> : null}
          {sessions.isError ? <ErrorNotice error={sessions.error} retry={() => void sessions.refetch()} /> : null}
          {revokeAll.isError ? <ErrorNotice error={revokeAll.error} /> : null}
          {revoke.isError ? <ErrorNotice error={revoke.error} /> : null}
          {revoke.isSuccess ? <p role="status" className="text-sm">会话已撤销。</p> : null}
          {sessions.data?.length === 0 ? <p className="mt-4 text-sm text-muted-foreground">暂无活动会话。</p> : null}
          <ul aria-label="当前页登录会话" className="divide-y">
            {visibleSessions?.map((item) => (
              <li key={item.id} className="flex flex-wrap items-center justify-between gap-2 py-3 text-sm">
                <div className="flex flex-col gap-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <Badge variant={item.current ? "secondary" : "outline"}>{item.current ? "当前会话" : "其他会话"}</Badge>
                    <span className="text-xs tabular-nums text-muted-foreground">{remainingValidity(item.expires_at, now)}</span>
                  </div>
                  <p className="text-muted-foreground">{timeFormat.format(new Date(item.created_at))} 登录 · {timeFormat.format(new Date(item.expires_at))} 到期</p>
                </div>
                {!item.current ? <Button variant="outline" size="sm" disabled={revoke.isPending} onClick={() => revoke.mutate(item.id)}>撤销会话</Button> : null}
              </li>
            ))}
          </ul>
          <AccountPagination label="会话分页" page={sessionPage} total={sessionCount} onPageChange={setSessionPage} />
        </CardContent>
      </Card>
      <Card aria-labelledby="account-history">
        <CardHeader><CardTitle><h2 id="account-history">登录历史</h2></CardTitle></CardHeader>
        <CardContent className="flex flex-col gap-3">
          {history.isPending ? <Loading>正在读取登录历史</Loading> : null}
          {history.isError ? <ErrorNotice error={history.error} retry={() => void history.refetch()} /> : null}
          {history.data?.length === 0 ? <p className="text-sm text-muted-foreground">暂无登录记录。</p> : null}
          {visibleHistory && visibleHistory.length > 0 ? (
            <>
              <Table aria-labelledby="account-history">
                <TableHeader className="bg-muted/50">
                  <TableRow>
                    <TableHead scope="col">登录时间</TableHead>
                    <TableHead scope="col" className="text-right">登录方式</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {visibleHistory.map((event, index) => (
                    <TableRow key={event.created_at + "-" + (historyOffset + index)}>
                      <TableCell className="tabular-nums">
                        <time dateTime={event.created_at}>{timeFormat.format(new Date(event.created_at))}</time>
                      </TableCell>
                      <TableCell className="text-right text-muted-foreground">{event.method === "password" ? "密码" : event.method.toUpperCase()}</TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
              <AccountPagination label="登录历史分页" page={historyPage} total={historyCount} onPageChange={setHistoryPage} />
            </>
          ) : null}
        </CardContent>
      </Card>
    </>
  )
}

function AccountPagination({ label, page, total, onPageChange }: {
  label: string
  page: number
  total: number
  onPageChange: (page: number) => void
}) {
  if (total <= rowsPerPage) return null
  const lastVisible = Math.min(page * rowsPerPage, total)
  return (
    <nav aria-label={label} className="flex flex-wrap items-center justify-between gap-2">
      <span className="text-sm tabular-nums text-muted-foreground" aria-live="polite">
        第 {(page - 1) * rowsPerPage + 1}–{lastVisible} 条，共 {total} 条
      </span>
      <div className="flex gap-2">
        <Button type="button" variant="outline" size="sm" disabled={page === 1} onClick={() => onPageChange(page - 1)}>上一页</Button>
        <Button type="button" variant="outline" size="sm" disabled={lastVisible === total} onClick={() => onPageChange(page + 1)}>下一页</Button>
      </div>
    </nav>
  )
}
