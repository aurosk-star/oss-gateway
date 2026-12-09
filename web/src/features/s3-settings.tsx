import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { useState, type FormEvent } from "react"
import { AlertDialog, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { SelectField } from "@/components/ui/select"
import { ErrorNotice, Loading } from "@/components/workspace-ui"
import { api, ApiError, json } from "@/lib/api"

interface S3Config {
  enabled: boolean
  region: string
  can_issue: boolean
  can_create_bucket: boolean
  can_update_bucket: boolean
  can_delete_bucket: boolean
}

interface S3Bucket {
  id: number
  name: string
  enabled: boolean
}

interface S3Credential {
  id: number
  bucket_id: number
  label: string
  access_key: string
  read: boolean
  write: boolean
  delete: boolean
  revoked: boolean
  expires_at: string | null
}

export function S3Settings({ userID, active }: { userID: number; active: boolean }) {
  const config = useQuery({
    queryKey: ["s3-settings", userID, "config"], enabled: active,
    queryFn: ({ signal }) => api<S3Config>("/s3/config", { signal }),
    retry: false,
  })
  if (!config.data || ![config.data.can_issue, config.data.can_create_bucket, config.data.can_update_bucket, config.data.can_delete_bucket].some(Boolean)) return null
  return <S3Management userID={userID} config={config.data} />
}

const expiryOptions = [
  { value: 7, label: "7 天" }, { value: 30, label: "30 天" }, { value: 90, label: "90 天" },
]

const bucketNamePattern = /^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*$/

function S3Management({ userID, config }: { userID: number; config: S3Config }) {
  const client = useQueryClient()
  const queryKey = ["s3-settings", userID]
  const [storageID, setStorageID] = useState(0)
  const [bucketNameError, setBucketNameError] = useState("")
  const [bucketID, setBucketID] = useState<number | null>(null)
  const [expiryDays, setExpiryDays] = useState(30)
  const [access, setAccess] = useState<string | null>(null)
  const [issued, setIssued] = useState<{ access_key: string; secret_key: string }>()
  const [deleteBucket, setDeleteBucket] = useState<S3Bucket>()
  const buckets = useQuery({
    queryKey: [...queryKey, "buckets"],
    queryFn: ({ signal }) => api<S3Bucket[]>("/s3/buckets", { signal }),
  })
  const sources = useQuery({
    queryKey: [...queryKey, "sources"], enabled: config.enabled && config.can_create_bucket,
    queryFn: ({ signal }) => api<{ id: number; name: string }[]>("/s3/bucket-sources", { signal }),
  })
  const keys = useQuery({
    queryKey: [...queryKey, "credentials"], enabled: config.enabled && config.can_issue,
    queryFn: ({ signal }) => api<S3Credential[]>("/s3/credentials", { signal }),
  })
  const currentKey = keys.data?.find((key) => key.bucket_id === bucketID)
  const selectedAccess = access ?? (currentKey ? "current" : "read")
  const mutate = useMutation({
    mutationFn: ({ path, init }: { path: string; init: RequestInit }) => api<{ access_key?: string; secret_key?: string } | null>(path, init),
    onSuccess: async (value) => {
      if (value?.access_key && value.secret_key) setIssued({ access_key: value.access_key, secret_key: value.secret_key })
      await client.invalidateQueries({ queryKey })
    },
    onError: async (error, { path }) => {
      if (path === "/s3/credentials" && error instanceof ApiError && error.status === 409) {
        await client.invalidateQueries({ queryKey: [...queryKey, "credentials"] })
      }
    },
  })
  function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const name = String(new FormData(event.currentTarget).get("name") ?? "").trim()
    if (!name) {
      setBucketNameError("请输入 S3 桶名。")
      return
    }
    if (name.length < 3 || name.length > 63 || !bucketNamePattern.test(name)) {
      setBucketNameError("请输入 3–63 个字符，只能使用小写字母、数字、短横线和点。点分隔的每段须以字母或数字开头和结尾。")
      return
    }
    mutate.mutate({ path: "/s3/buckets", init: json(storageID ? { name, storage_bucket_id: storageID } : { name }) })
  }
  function issue(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!bucketID || !keys.isSuccess) return
    const label = String(new FormData(event.currentTarget).get("label") ?? "").trim()
    const permissions = currentKey && selectedAccess === "current"
      ? { read: currentKey.read, write: currentKey.write, delete: currentKey.delete }
      : { read: true, write: selectedAccess !== "read", delete: selectedAccess === "manage" }
    setIssued(undefined)
    mutate.mutate({ path: "/s3/credentials", init: json({
      label, bucket_id: bucketID, ...permissions, replace_id: currentKey?.id,
      expires_at: new Date(Date.now() + expiryDays * 86400000).toISOString(),
    }) })
  }

  if (!config.enabled && !buckets.data?.length) return null

  return (
    <Card>
      <CardHeader>
        <CardTitle><h3>S3 访问</h3></CardTitle>
        <CardDescription>{config.enabled ? `区域 ${config.region}，寻址方式选择路径式，地址由部署配置提供。` : "S3 监听已关闭。"}</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {buckets.isPending ? <Loading>正在读取 S3 桶</Loading> : null}
        {buckets.isError ? <ErrorNotice error={buckets.error} /> : null}
        {sources.isError ? <ErrorNotice error={sources.error} /> : null}
        {keys.isError ? <ErrorNotice error={keys.error} /> : null}
        {!deleteBucket && mutate.isError ? <ErrorNotice error={mutate.error} /> : null}
        {config.enabled && config.can_create_bucket ? (
          <form onSubmit={create} noValidate className="flex flex-col gap-2">
            <FieldGroup className="grid gap-3 sm:grid-cols-[1fr_1fr_auto] sm:items-end">
              <Field data-invalid={Boolean(bucketNameError)}>
                <FieldLabel htmlFor="s3-bucket-name">S3 桶名</FieldLabel>
                <Input id="s3-bucket-name" name="name" required placeholder="test-bucket" autoCapitalize="none" spellCheck={false}
                  aria-invalid={Boolean(bucketNameError)} aria-describedby="s3-bucket-name-hint"
                  onChange={() => { setBucketNameError(""); if (mutate.isError) mutate.reset() }} />
              </Field>
              <Field>
                <FieldLabel htmlFor="s3-storage">存储源</FieldLabel>
                <SelectField id="s3-storage" value={storageID} className="w-full"
                  onValueChange={(value) => setStorageID(value ?? 0)}
                  items={[{ value: 0, label: "使用站点默认存储源" }, ...(sources.data ?? []).map(({ id, name }) => ({ value: id, label: name }))]} />
              </Field>
              <Button type="submit" disabled={mutate.isPending}>创建 S3 桶</Button>
            </FieldGroup>
            {bucketNameError
              ? <FieldError id="s3-bucket-name-hint">{bucketNameError}</FieldError>
              : <FieldDescription id="s3-bucket-name-hint">使用 3–63 个字符，可包含小写字母、数字、短横线和点。</FieldDescription>}
          </form>
        ) : null}
        {buckets.data?.length ? (
          <ul className="divide-y rounded-xl border px-3">
            {buckets.data.map((bucket) => (
              <li key={bucket.id} className="flex items-center justify-between gap-2 py-2">
                <span className="break-all">{bucket.name} · {bucket.enabled ? "已启用" : "已停用"}</span>
                <div className="flex shrink-0 gap-2">
                  {config.can_update_bucket ? <Button variant="outline" size="sm" disabled={mutate.isPending}
                    onClick={() => mutate.mutate({ path: "/s3/buckets/" + bucket.id + "/enabled", init: { ...json({ enabled: !bucket.enabled }), method: "PUT" } })}>
                    {bucket.enabled ? "停用" : "启用"}
                  </Button> : null}
                  {config.can_delete_bucket && !bucket.enabled ? <Button variant="outline" size="sm" disabled={mutate.isPending}
                    onClick={() => { mutate.reset(); setDeleteBucket(bucket) }}>删除</Button> : null}
                </div>
              </li>
            ))}
          </ul>
        ) : null}
        <AlertDialog open={!!deleteBucket} onOpenChange={(open) => { if (!open) setDeleteBucket(undefined) }}>
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>删除 S3 桶 {deleteBucket?.name}？</AlertDialogTitle>
              <AlertDialogDescription>删除停用的空桶时，绑定到此桶的凭据也会删除。</AlertDialogDescription>
            </AlertDialogHeader>
            {deleteBucket && mutate.isError ? <ErrorNotice error={mutate.error} /> : null}
            <AlertDialogFooter>
              <AlertDialogCancel disabled={mutate.isPending}>取消</AlertDialogCancel>
              <Button variant="destructive" disabled={mutate.isPending || !deleteBucket} onClick={() => {
                if (deleteBucket) mutate.mutate({ path: "/s3/buckets/" + deleteBucket.id, init: { method: "DELETE" } },
                  { onSuccess: () => setDeleteBucket(undefined) })
              }}>删除 S3 桶</Button>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
        {config.enabled && config.can_issue && buckets.data?.some((bucket) => bucket.enabled) ? (
          <form onSubmit={issue} className="flex flex-col gap-2">
            <FieldGroup className="grid gap-3 sm:grid-cols-2">
              <Field><FieldLabel htmlFor="s3-key-label">凭据名称</FieldLabel><Input key={currentKey?.id ?? "new"} id="s3-key-label" name="label" defaultValue={currentKey?.label} required maxLength={100} /></Field>
              <Field><FieldLabel htmlFor="s3-key-bucket">授权桶</FieldLabel><SelectField id="s3-key-bucket" value={bucketID}
                onValueChange={(value) => { setBucketID(value); setAccess(null) }} className="w-full" placeholder="选择 S3 桶"
                items={buckets.data.filter(({ enabled }) => enabled).map(({ id, name }) => ({ value: id, label: name }))} /></Field>
              <Field><FieldLabel htmlFor="s3-key-access">访问权限</FieldLabel><SelectField id="s3-key-access" value={selectedAccess} className="w-full"
                onValueChange={setAccess}
                items={[
                  ...(currentKey ? [{ value: "current", label: "沿用当前权限" }] : []),
                  { value: "read", label: "仅读取" }, { value: "write", label: "读取和写入" }, { value: "manage", label: "读取、写入和删除" },
                ]} /></Field>
              <Field><FieldLabel htmlFor="s3-key-expiry">S3 凭据有效期</FieldLabel><SelectField id="s3-key-expiry" value={expiryDays} className="w-full"
                onValueChange={(value) => { if (value) setExpiryDays(value) }} items={expiryOptions} /></Field>
              <Button type="submit" className="justify-self-start" disabled={!bucketID || !keys.isSuccess || mutate.isPending}
                aria-describedby={currentKey ? "s3-rotation-hint" : undefined}>
                {currentKey ? "轮转 S3 凭据" : "签发 S3 凭据"}
              </Button>
            </FieldGroup>
            {currentKey ? <FieldDescription id="s3-rotation-hint">轮转成功后，此桶的所有旧密钥立即失效。请用新密钥更新客户端。</FieldDescription> : null}
          </form>
        ) : null}
        {issued ? <FieldGroup className="rounded-xl border p-3">
          <Field><FieldLabel htmlFor="s3-access-key">Access Key ID</FieldLabel><Input id="s3-access-key" value={issued.access_key} readOnly /></Field>
          <Field><FieldLabel htmlFor="s3-secret-key">Secret Access Key（仅显示一次）</FieldLabel><Input id="s3-secret-key" value={issued.secret_key} readOnly /></Field>
          <Button variant="outline" className="self-start" onClick={() => setIssued(undefined)}>隐藏凭据</Button>
        </FieldGroup> : null}
        {keys.data?.length ? <ul className="divide-y rounded-xl border px-3">
          {keys.data.map((key) => {
            const expired = key.expires_at !== null && Date.parse(key.expires_at) <= Date.now()
            const bucket = buckets.data?.find(({ id }) => id === key.bucket_id)?.name ?? String(key.bucket_id)
            return <li key={key.id} className="flex items-center justify-between gap-2 py-2">
              <div className="min-w-0 break-all">
                <p>{key.label} · {bucket}</p>
                <p className="text-xs text-muted-foreground">{key.access_key} · {key.revoked ? "已撤销" : expired ? "已过期" : "可用"}</p>
              </div>
              {!key.revoked ? <Button variant="outline" size="sm" disabled={mutate.isPending} aria-label={`撤销 ${key.label}`}
                onClick={() => mutate.mutate({ path: "/s3/credentials/" + key.id, init: { method: "DELETE" } })}>撤销</Button> : null}
            </li>
          })}
        </ul> : null}
      </CardContent>
    </Card>
  )
}
