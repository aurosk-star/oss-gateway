import { Badge } from "@/components/ui/badge"
import { Card } from "@/components/ui/card"
import { Table, TableBody, TableCaption, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { Checkbox } from "@/components/ui/checkbox"
import { SelectField } from "@/components/ui/select"
import { useQuery, useQueryClient } from "@tanstack/react-query"
import { Plus } from "lucide-react"
import { useId, useState, type FormEvent } from "react"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Empty, EmptyHeader, EmptyTitle } from "@/components/ui/empty"
import { Field, FieldDescription, FieldGroup, FieldLabel, FieldLegend, FieldSet } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { ErrorNotice, formatBytes, Loading } from "@/components/workspace-ui"
import { StorageHealth } from "@/features/storage-health"
import { S3Settings } from "@/features/s3-settings"
import { storageTableStyles } from "@/features/storage-table"
import { ManagementSuccess, managementRoles } from "@/features/management-ui"
import { api, hasPermission, json, sessionQuery, type User } from "@/lib/api"
import { cn } from "@/lib/utils"

const providerNames = { default: "本地存储", s3: "S3", r2: "Cloudflare R2", webdav: "WebDAV", ftp: "FTP", telegram: "Telegram" }
type Provider = keyof typeof providerNames
type RemoteProvider = Exclude<Provider, "default">
const providerOptions = (Object.keys(providerNames) as Provider[])
  .filter((type): type is RemoteProvider => type !== "default")
  .map((value) => ({ value, label: providerNames[value] }))
const cdnModeOptions = [
  { value: "public", label: "公开访问" },
  { value: "signed_proxy", label: "签名代理" },
]


interface BucketSummary {
  id: number
  name: string
  type: Provider
  disabled: boolean
  capacity: number
  usage: number
}

interface Bucket extends BucketSummary {
  reserved: number
  public_base_url: string
  config: Record<string, string | number>
}

type Mode = "legacy" | "custom"
const assignmentModeOptions: { value: Mode; label: string }[] = [
  { value: "legacy", label: "继承站点默认" },
  { value: "custom", label: "自定义" },
]


interface Assignment {
  role: number
  mode: Mode
  bucket_ids: number[]
  effective_bucket_ids: number[]
}

interface Assignments {
  multi_storage_sync: boolean
  can_edit: boolean
  buckets: BucketSummary[]
  roles: Assignment[]
}

type BucketAction = { kind: "create" } | { kind: "edit" | "test" | "toggle" | "delete"; bucket: Bucket }

interface ProviderField {
  name: string
  label: string
  type?: "password" | "url" | "number"
  secret?: boolean
  optional?: boolean
}

const providerFields: Record<RemoteProvider, ProviderField[]> = {
  s3: [
    { name: "s3_endpoint", label: "S3 端点", type: "url" },
    { name: "s3_bucket", label: "桶名称" },
    { name: "s3_region", label: "S3 签名区域", optional: true },
    { name: "s3_access_key", label: "Access Key", secret: true },
    { name: "s3_secret_key", label: "Secret Key", type: "password", secret: true },
  ],
  r2: [
    { name: "r2_endpoint", label: "R2 端点", type: "url" },
    { name: "r2_bucket", label: "桶名称" },
    { name: "r2_access_key", label: "Access Key", secret: true },
    { name: "r2_secret_key", label: "Secret Key", type: "password", secret: true },
    { name: "r2_cdn_domain", label: "CDN 自定义域名", optional: true },
  ],
  webdav: [
    { name: "webdav_url", label: "WebDAV 地址", type: "url" },
    { name: "webdav_user", label: "WebDAV 用户名", secret: true },
    { name: "webdav_pass", label: "WebDAV 密码", type: "password", secret: true },
  ],
  ftp: [
    { name: "ftp_host", label: "FTP 主机" },
    { name: "ftp_port", label: "FTP 端口", type: "number" },
    { name: "ftp_user", label: "FTP 用户名", secret: true },
    { name: "ftp_pass", label: "FTP 密码", type: "password", secret: true },
  ],
  telegram: [
    { name: "tg_bot_token", label: "机器人令牌", type: "password", secret: true },
    { name: "tg_receivers", label: "聊天 ID" },
  ],
}
const bytesPerGiB = 2 ** 30

export function StorageManagement() {
  const actor = useQuery(sessionQuery).data
  if (!actor || (!actor.isSuperAdmin && actor.role !== 1 && !["storage:create", "storage:update", "storage:delete"].some((code) => hasPermission(actor, code)))) {
    return <ErrorNotice error={new Error("当前账户无权访问存储管理。")} />
  }
  return <StorageManager key={actor.id} actor={actor} />
}

function StorageManager({ actor }: { actor: User }) {
  const queryClient = useQueryClient()
  const [action, setAction] = useState<BucketAction>()
  const [notice, setNotice] = useState("")
  const can = (code: string) => hasPermission(actor, code)
  const canCreate = can("storage:create")
  const canEdit = can("storage:update")
  const canDelete = can("storage:delete")
  const canList = canCreate || canEdit || canDelete
  const bucketsKey = ["storage-management", "buckets", actor.id, actor.permissions]
  const assignmentsKey = ["storage-management", "assignments", actor.id, actor.permissions]
  const buckets = useQuery({ queryKey: bucketsKey, enabled: canList, queryFn: ({ signal }) => api<Bucket[]>("/buckets", { signal }) })
  const assignments = useQuery({
    queryKey: assignmentsKey,
    enabled: actor.role === 1,
    queryFn: ({ signal }) => api<Assignments>("/admin/storage-assignments", { signal }),
  })

  function open(next: BucketAction) {
    setNotice("")
    setAction(next)
  }

  async function saved(message: string) {
    setNotice(message)
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: bucketsKey }),
      queryClient.invalidateQueries({ queryKey: assignmentsKey }),
      queryClient.invalidateQueries({ queryKey: ["storage-health", actor.id] }),
      queryClient.invalidateQueries({ queryKey: ["upload-policy"] }),
      queryClient.invalidateQueries({ queryKey: ["managed-users"] }),
      queryClient.invalidateQueries({ queryKey: ["managed-users-access"] }),
    ])
  }

  const rows = buckets.data ?? assignments.data?.buckets
  return (
    <section className="flex flex-col gap-5">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="text-3xl font-semibold tracking-tight sm:text-4xl">存储管理</h1>
        {canCreate ? <Button onClick={() => open({ kind: "create" })}><Plus data-icon="inline-start" />新增存储源</Button> : null}
      </header>
      {notice ? <ManagementSuccess>{notice}</ManagementSuccess> : null}
      <StorageHealth userID={actor.id} providerNames={providerNames} />
      {canList && !(can("setting:list") && can("setting:api")) ? <S3Settings userID={actor.id} active /> : null}
      {(canList ? buckets.isPending : assignments.isPending) ? <Loading>正在加载存储源</Loading> : null}
      {canList && buckets.isError ? <ErrorNotice error={buckets.error} retry={() => void buckets.refetch()} /> : null}
      {rows?.length === 0 ? <Empty className="border"><EmptyHeader><EmptyTitle>暂无存储源</EmptyTitle></EmptyHeader></Empty> : null}
      {rows?.length ? (
        <Card className={storageTableStyles.card}>
          <Table className={cn(storageTableStyles.table, "min-w-[36rem]")}>
            <TableCaption className="sr-only">存储源、状态和容量</TableCaption>
            <TableHeader className={storageTableStyles.header}>
              <TableRow>{["存储源", "类型", "状态", "已用 / 容量", "操作"].map((label) => <TableHead key={label} className={storageTableStyles.cell} scope="col">{label}</TableHead>)}</TableRow>
            </TableHeader>
            <TableBody className={storageTableStyles.body}>
              {rows.map((item) => {
                const full = "reserved" in item ? item as Bucket : undefined
                const remote = item.id !== 1 && item.type !== "default"
                return (
                  <TableRow key={item.id} className={storageTableStyles.row}>
                    <TableHead className={storageTableStyles.name} scope="row">{item.name}</TableHead>
                    <TableCell className={storageTableStyles.cell}>{providerNames[item.type] ?? item.type}</TableCell>
                    <TableCell className={storageTableStyles.cell}><Badge variant={item.disabled ? "outline" : "secondary"}>{item.disabled ? "已停用" : "已启用"}</Badge></TableCell>
                    <TableCell className={cn(storageTableStyles.cell, "tabular-nums")}>
                      <div>{formatBytes(item.usage)} / {item.capacity > 0 ? formatBytes(item.capacity) : "不限"}</div>
                      {full && full.reserved > 0 ? <div className="text-xs text-muted-foreground">预留 {formatBytes(full.reserved)}</div> : null}
                    </TableCell>
                    <TableCell className={storageTableStyles.cell}>
                      {full ? <div className="flex flex-wrap gap-1">
                        {canEdit ? <BucketButton label="测试连接" kind="test" bucket={full} open={open} /> : null}
                        {remote && canEdit ? <BucketButton label="编辑" kind="edit" bucket={full} open={open} /> : null}
                        {remote && canEdit ? <BucketButton label={item.disabled ? "启用" : "停用"} kind="toggle" bucket={full} open={open} /> : null}
                        {remote && canDelete ? <BucketButton label="删除" kind="delete" bucket={full} open={open} /> : null}
                      </div> : null}
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        </Card>
      ) : null}
      {actor.role === 1 && assignments.isError ? <ErrorNotice error={assignments.error} retry={() => void assignments.refetch()} /> : null}
      {assignments.data ? (
        <section className="flex flex-col gap-3" aria-labelledby="storage-assignments-heading">
          <h2 id="storage-assignments-heading" className="text-xl font-semibold tracking-tight">角色存储分配</h2>
          <div className="grid gap-3 md:grid-cols-3">
            {assignments.data.roles.map((assignment) => (
              <RoleAssignment key={JSON.stringify([assignment.role, assignment.mode, assignment.bucket_ids])} assignment={assignment} settings={assignments.data!} saved={saved} />
            ))}
          </div>
        </section>
      ) : null}
      {action?.kind === "create" || action?.kind === "edit" ? (
        <BucketForm bucket={action.kind === "edit" ? action.bucket : undefined} close={() => setAction(undefined)} saved={saved} />
      ) : action ? (
        <BucketConfirmation action={action} close={() => setAction(undefined)} saved={saved} />
      ) : null}
    </section>
  )
}

function BucketButton({ label, kind, bucket, open }: { label: string; kind: Exclude<BucketAction["kind"], "create">; bucket: Bucket; open: (action: BucketAction) => void }) {
  return <Button variant={kind === "delete" ? "destructive" : "ghost"} size="sm" aria-label={label + " · " + bucket.name} onClick={() => open({ kind, bucket })}>{label}</Button>
}

function BucketForm({ bucket, close, saved }: { bucket?: Bucket; close: () => void; saved: (message: string) => Promise<void> }) {
  const fieldId = useId()
  const [provider, setProvider] = useState<RemoteProvider>((bucket?.type as RemoteProvider | undefined) ?? "s3")
  const [pending, setPending] = useState<"test" | "save">()
  const [error, setError] = useState<unknown>(null)
  const [notice, setNotice] = useState("")

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const test = (event.nativeEvent as SubmitEvent).submitter?.getAttribute("value") === "test"
    const data = new FormData(event.currentTarget)
    const config = Object.fromEntries(data.entries())
    delete config.name
    delete config.capacity
    if (provider === "ftp" && !config.ftp_port) config.ftp_port = "21"
    if (provider === "r2" && !config.r2_cdn_domain && !bucket?.config.r2_cdn_mode) delete config.r2_cdn_mode
    setPending(test ? "test" : "save")
    setError(null)
    setNotice("")
    try {
      const capacity = provider === "telegram" || test ? undefined : Math.round(Number(data.get("capacity")) * bytesPerGiB)
      if (capacity !== undefined && (!Number.isSafeInteger(capacity) || capacity < 1)) throw new Error("请输入有效的存储容量。")
      const body = {
        id: bucket?.id,
        type: provider,
        name: data.get("name"),
        capacity,
        public_base_url: bucket?.public_base_url ?? "",
        config,
      }
      if (test) {
        const result = await api<{ detail: string }>("/buckets/test", json(body))
        setNotice(result.detail || "连接正常。")
        return
      }
      await api(bucket ? "/buckets/update/" + bucket.id : "/buckets", json(body))
      await saved("存储源已保存。")
      close()
    } catch (failure) {
      setError(failure)
    } finally {
      setPending(undefined)
    }
  }

  return (
    <Dialog open onOpenChange={(open) => { if (!open && !pending) close() }}>
      <DialogContent className="max-h-[85dvh] overflow-y-auto sm:max-w-lg" showCloseButton={false}>
        <DialogHeader>
          <DialogTitle>{bucket ? "编辑存储源" : "新增存储源"}</DialogTitle>
          <DialogDescription>{bucket ? "凭据留空将保留原值。更改端点时，请重新填写凭据。" : "填写存储端点和连接凭据。"}</DialogDescription>
        </DialogHeader>
        <form onSubmit={submit} onChange={() => setNotice("")} className="flex flex-col gap-4">
          <FieldGroup>
            <Field>
              <FieldLabel htmlFor={fieldId + "-name"}>存储源名称</FieldLabel>
              <Input id={fieldId + "-name"} name="name" required maxLength={100} defaultValue={bucket?.name} />
            </Field>
            <Field>
              <FieldLabel htmlFor={fieldId + "-provider"}>存储类型</FieldLabel>
              <SelectField
                id={fieldId + "-provider"}
                value={provider}
                items={providerOptions}
                disabled={!!bucket || !!pending}
                onValueChange={(value) => {
                  if (value !== null) setProvider(value)
                  setNotice("")
                }}
                className="w-full"
              />
            </Field>
            {provider === "telegram" ? null : (
              <Field>
                <FieldLabel htmlFor={fieldId + "-capacity"}>容量（GiB）</FieldLabel>
                <Input id={fieldId + "-capacity"} name="capacity" required type="number" min={1 / bytesPerGiB} step="any" defaultValue={bucket?.capacity ? bucket.capacity / bytesPerGiB : ""} />
              </Field>
            )}
            {providerFields[provider].map((field) => (
              <Field key={field.name}>
                <FieldLabel htmlFor={fieldId + "-" + field.name}>{field.label}</FieldLabel>
                <Input
                  id={fieldId + "-" + field.name}
                  name={field.name}
                  type={field.type ?? "text"}
                  min={field.name === "ftp_port" ? 1 : undefined}
                  max={field.name === "ftp_port" ? 65535 : undefined}
                  defaultValue={field.secret ? "" : bucket?.config[field.name] ?? (field.name === "ftp_port" ? 21 : "")}
                  autoComplete={field.type === "password" ? "new-password" : "off"}
                  required={!field.optional && (!field.secret || !bucket)}
                  aria-describedby={field.name === "s3_region" ? fieldId + "-region-help" : undefined}
                />
                {field.name === "s3_region" ? (
                  <FieldDescription id={fieldId + "-region-help"}>七牛留空会从端点识别区域，其他 S3 服务可填写 Region ID。</FieldDescription>
                ) : null}
              </Field>
            ))}
            {provider === "r2" ? (
              <Field>
                <FieldLabel htmlFor={fieldId + "-cdn-mode"}>CDN 访问方式</FieldLabel>
                <SelectField
                  id={fieldId + "-cdn-mode"}
                  name="r2_cdn_mode"
                  defaultValue={bucket?.config.r2_cdn_mode || "public"}
                  items={cdnModeOptions}
                  onValueChange={() => setNotice("")}
                  className="w-full"
                />
              </Field>
            ) : null}
          </FieldGroup>
          {notice ? <ManagementSuccess>{notice}</ManagementSuccess> : null}
          {error ? <ErrorNotice error={error} /> : null}
          <DialogFooter>
            <Button type="button" variant="ghost" disabled={!!pending} onClick={close}>取消</Button>
            <Button type="submit" variant="outline" value="test" formNoValidate disabled={!!pending}>{pending === "test" ? "正在测试" : "测试连接"}</Button>
            <Button type="submit" value="save" disabled={!!pending}>{pending === "save" ? "正在保存" : "保存"}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

function BucketConfirmation({ action, close, saved }: {
  action: Exclude<BucketAction, { kind: "create" }>
  close: () => void
  saved: (message: string) => Promise<void>
}) {
  const { bucket, kind } = action
  const [error, setError] = useState<unknown>(null)
  const [pending, setPending] = useState(false)
  const label = kind === "delete" ? "删除" : kind === "test" ? "测试连接" : bucket.disabled ? "启用" : "停用"

  async function confirm() {
    setPending(true)
    setError(null)
    try {
      if (kind === "delete") await api("/buckets/" + bucket.id, { method: "DELETE" })
      else if (kind === "toggle") await api("/buckets/" + bucket.id + "/enabled", { ...json({ enabled: bucket.disabled }), method: "PUT" })
      else await api("/buckets/test", json({ id: bucket.id, type: bucket.type }))
      await saved(kind === "test" ? "连接正常。" : "存储源已" + label + "。")
      close()
    } catch (failure) {
      setError(failure)
    } finally {
      setPending(false)
    }
  }

  return (
    <Dialog open onOpenChange={(open) => { if (!open && !pending) close() }}>
      <DialogContent showCloseButton={false}>
        <DialogHeader>
          <DialogTitle>{label} · {bucket.name}</DialogTitle>
          <DialogDescription>{kind === "delete" ? "已保存的存储配置将被移除。" : kind === "test" ? "使用该存储源已保存的连接配置。" : "切换该存储源的可用状态。"}</DialogDescription>
        </DialogHeader>
        {error ? <ErrorNotice error={error} /> : null}
        <DialogFooter>
          <Button variant="outline" disabled={pending} onClick={close}>取消</Button>
          <Button variant={kind === "delete" ? "destructive" : "default"} disabled={pending} onClick={() => void confirm()}>{pending ? "正在处理" : "确认" + label}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function RoleAssignment({ assignment, settings, saved }: { assignment: Assignment; settings: Assignments; saved: (message: string) => Promise<void> }) {
  const fieldId = useId()
  const [mode, setMode] = useState(assignment.mode)
  const [pending, setPending] = useState(false)
  const [error, setError] = useState<unknown>(null)

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const data = new FormData(event.currentTarget)
    setError(null)
    setPending(true)
    try {
      await api("/admin/storage-assignments/" + assignment.role, {
        ...json({ mode, bucket_ids: mode === "custom" ? data.getAll("bucket").map(Number) : [] }),
        method: "PUT",
      })
      await saved("角色存储分配已保存。")
    } catch (failure) {
      setError(failure)
    } finally {
      setPending(false)
    }
  }

  const choices = settings.buckets.filter((bucket) => !settings.multi_storage_sync || bucket.type !== "default")
  const effective = settings.buckets.filter((bucket) => assignment.effective_bucket_ids.includes(bucket.id)).map((bucket) => bucket.name)
  return (
    <form onSubmit={submit} className="flex flex-col gap-4 rounded-xl border bg-card p-4">
      <h3 className="font-medium">{managementRoles[assignment.role]}</h3>
      <p className="text-sm text-muted-foreground">当前生效：{effective.length ? effective.join("、") : "无可用存储源"}</p>
      <FieldGroup>
        <Field>
          <FieldLabel htmlFor={fieldId + "-mode"}>分配方式</FieldLabel>
          <SelectField
            id={fieldId + "-mode"}
            value={mode}
            items={assignmentModeOptions}
            disabled={!settings.can_edit || pending}
            onValueChange={(value) => { if (value !== null) setMode(value) }}
            className="w-full"
          />
        </Field>
        {mode === "custom" ? (
          <FieldSet className="gap-2">
            <FieldLegend variant="label">分配的存储源</FieldLegend>
            {choices.length === 0 ? <FieldDescription>无可分配的存储源。</FieldDescription> : choices.map((bucket) => (
              <FieldLabel key={bucket.id} className="flex items-center gap-2 text-sm">
                <Checkbox
                  name="bucket"
                  value={String(bucket.id)}
                  defaultChecked={assignment.bucket_ids.includes(bucket.id)}
                  disabled={!settings.can_edit || (bucket.disabled && !assignment.bucket_ids.includes(bucket.id))}
                />
                {bucket.name}{bucket.disabled ? "（已停用）" : ""}
              </FieldLabel>
            ))}
          </FieldSet>
        ) : null}
      </FieldGroup>
      {error ? <ErrorNotice error={error} /> : null}
      {settings.can_edit ? <Button type="submit" variant="outline" className="self-start" disabled={pending}>{pending ? "正在保存" : "保存分配"}</Button> : null}
    </form>
  )
}
