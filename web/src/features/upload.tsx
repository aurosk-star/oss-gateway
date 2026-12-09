import { uploadMultipart, type FileTransfer } from "@/lib/multipart-upload"
import { Card, CardContent } from "@/components/ui/card"
import { SelectField } from "@/components/ui/select"
import { useQuery, useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { Check, CircleAlert, CloudUpload, Database, FileImage, Files, Link2, X } from "lucide-react"
import { useEffect, useEffectEvent, useRef, useState, type DragEvent, type FormEvent } from "react"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button, buttonVariants } from "@/components/ui/button"
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Progress, ProgressLabel, ProgressValue } from "@/components/ui/progress"
import { Spinner } from "@/components/ui/spinner"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { ErrorNotice, Loading, formatBytes } from "@/components/workspace-ui"
import { api, ApiError, json, loginSettingsQuery, sessionQuery, type UploadBatch, type UploadFileResult, type UploadPolicy } from "@/lib/api"
import { cn } from "@/lib/utils"
import { DirectUpload } from "@/features/direct-upload"
import { PrivateFileUpload } from "@/features/private-file-upload"

export type UploadMode = "images" | "url" | "direct" | "private"

const uploadModes = [
  { value: "images", label: "本地图片", icon: FileImage },
  { value: "url", label: "图片网址", icon: Link2 },
  { value: "direct", label: "R2 直传", icon: Database },
  { value: "private", label: "私有文件", icon: Files },
] as const

export function Upload({ mode, onModeChange }: { mode: UploadMode; onModeChange: (mode: UploadMode) => void }) {
  const queryClient = useQueryClient()
  const user = useQuery(sessionQuery).data
  const demo = useQuery(loginSettingsQuery).data?.demo_read_only === true
  const canOpenPrivate = Boolean(user && user.role !== 2 && !demo)
  const privateMode = mode === "private" && canOpenPrivate
  const policy = useQuery({
    queryKey: ["upload-policy"],
    queryFn: ({ signal }) => api<UploadPolicy>("/uploadConfig", { signal }),
  })
  const [selectedBucket, setSelectedBucket] = useState<number>()
  const [result, setResult] = useState<UploadBatch | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [pending, setPending] = useState(false)
  const inFlight = useRef(false)

  async function upload(request: () => Promise<UploadBatch>) {
    if (inFlight.current) return null
    inFlight.current = true
    setError(null)
    setResult(null)
    setPending(true)
    try {
      const batch = await request()
      setResult(batch)
      if (batch.count > 0) {
        void queryClient.invalidateQueries({ queryKey: ["gallery"] })
        void queryClient.invalidateQueries({ queryKey: ["dashboard"] })
      }
      return batch
    } catch (error) {
      if (error instanceof ApiError && isUploadBatch(error.data)) {
        setResult(error.data)
        return error.data
      }
      setError(error)
      return null
    } finally {
      inFlight.current = false
      setPending(false)
    }
  }

  const storage = policy.data
  const bucket = storage?.buckets?.some(({ id }) => id === selectedBucket) ? selectedBucket : storage?.default_bucket
  const hasDirect = Boolean(storage?.direct_buckets?.length)
  const activeMode = (mode === "private" && !canOpenPrivate) || (mode === "direct" && !hasDirect) ? "images" : mode
  const availableModes = uploadModes.filter(({ value }) => {
    if (value === "direct") return hasDirect
    if (value === "private") return canOpenPrivate
    return true
  })

  return (
    <>
      <div className="flex flex-wrap items-end justify-between gap-4">
        <h1 className="text-3xl font-semibold tracking-tight sm:text-4xl">上传</h1>
        {privateMode ? (
          <Link to="/files" className={buttonVariants({ variant: "outline" })}>查看文件库</Link>
        ) : (
          <Button variant="outline" nativeButton={false} render={<Link to="/gallery" />}>查看图库</Button>
        )}
      </div>
      <Tabs value={activeMode} onValueChange={(value) => onModeChange(value as UploadMode)} className="min-w-0 gap-5">
        <TabsList aria-label="上传方式" className="grid w-full grid-cols-2 gap-3 bg-transparent p-0 group-data-horizontal/tabs:h-auto md:flex">
          {availableModes.map(({ value, label, icon: Icon }) => (
            <TabsTrigger key={value} value={value} disabled={pending}
              className="group/mode h-full min-h-20 min-w-0 flex-col items-start justify-between gap-2 rounded-xl border-border! bg-card p-3 text-card-foreground hover:bg-accent hover:text-accent-foreground data-active:border-primary! data-active:bg-accent dark:data-active:border-primary! dark:data-active:bg-accent"
            >
              <span className="flex w-full items-center justify-between gap-2">
                <span className="grid size-8 place-items-center rounded-lg bg-secondary text-secondary-foreground group-data-active/mode:bg-primary group-data-active/mode:text-primary-foreground">
                  <Icon aria-hidden="true" />
                </span>
                <Check aria-hidden="true" className="invisible text-primary group-data-active/mode:visible" />
              </span>
              <span>{label}</span>
            </TabsTrigger>
          ))}
        </TabsList>
        <Card className="w-full">
          <CardContent className="flex flex-col gap-5">
            {!privateMode && policy.isPending ? <Loading>正在获取图片上传设置</Loading> : null}
            {!privateMode && policy.isError ? <ErrorNotice error={policy.error} retry={() => void policy.refetch()} /> : null}
            {storage ? (
              <>
                {(activeMode === "images" || activeMode === "url") && !storage.multi_storage_sync && (storage.buckets?.length ?? 0) > 1 ? (
                  <Field className="max-w-xs">
                    <FieldLabel htmlFor="upload-storage">存储源</FieldLabel>
                    <SelectField
                      id="upload-storage"
                      className="w-full"
                      value={bucket ?? null}
                      placeholder="选择存储源"
                      items={storage.buckets?.map(({ id, name }) => ({ value: id, label: name })) ?? []}
                      onValueChange={(value) => setSelectedBucket(value ?? undefined)}
                      disabled={pending}
                    />
                  </Field>
                ) : null}
                <TabsContent keepMounted value="images">
                  <FileUpload active={activeMode === "images"} policy={storage} bucket={bucket} pending={pending} upload={upload} />
                </TabsContent>
                <TabsContent keepMounted value="url">
                  <URLUpload bucket={bucket} pending={pending} upload={upload} />
                </TabsContent>
                {storage.direct_buckets?.length ? (
                  <TabsContent value="direct">
                    <DirectUpload buckets={storage.direct_buckets} maxBytes={storage.max_file_size} />
                  </TabsContent>
                ) : null}
              </>
            ) : null}
            {user && canOpenPrivate ? (
              <TabsContent keepMounted value="private">
                <PrivateFileUpload key={user.id} userID={user.id} active={privateMode} />
              </TabsContent>
            ) : null}
          </CardContent>
        </Card>
      </Tabs>
      {!privateMode && error ? <ErrorNotice error={error} /> : null}
      {!privateMode && result ? <UploadResult result={result} /> : null}
    </>
  )
}

type UploadRequest = (request: () => Promise<UploadBatch>) => Promise<UploadBatch | null>

function FileUpload({ active, policy, bucket, pending, upload }: { active: boolean; policy: UploadPolicy; bucket?: number; pending: boolean; upload: UploadRequest }) {
  const input = useRef<HTMLInputElement>(null)
  const [{ files, error: selectionError }, setSelection] = useState<{ files: File[]; error: Error | null }>({ files: [], error: null })
  const [dragOver, setDragOver] = useState(false)
  const [transfer, setTransfer] = useState<FileTransfer | null>(null)
  const maxFiles = policy.max_upload_files > 0 ? policy.max_upload_files : Infinity
  const maxBytes = policy.max_file_size > 0 ? policy.max_file_size : Infinity
  const allowedTypes = (typeof policy.allowed_types === "string" ? policy.allowed_types.split(",") : policy.allowed_types ?? [])
    .map((item) => item.trim())
    .filter(Boolean)
    .map((item) => item.includes("/") || item.startsWith(".") ? item : "." + item)

  function addFiles(selection: FileList | File[]) {
    const picked = Array.from(selection)
    setSelection((current) => {
      if (current.files.length + picked.length > maxFiles) {
        return { ...current, error: new Error(`每批最多上传 ${maxFiles} 张图片。`) }
      }
      const oversized = picked.find((file) => file.size > maxBytes)
      if (oversized) {
        return { ...current, error: new Error(`${oversized.name} 超过单文件上限 ${formatBytes(maxBytes)}。`) }
      }
      return { files: [...current.files, ...picked], error: null }
    })
  }

  const pasteImages = useEffectEvent((event: ClipboardEvent) => {
    if (!active || pending || event.defaultPrevented || !event.clipboardData) return
    if (event.composedPath().some((element) => element instanceof HTMLElement && (
      element.isContentEditable || element.matches("input, textarea, select, [role='textbox']")
    ))) return

    const images = Array.from(event.clipboardData.files).filter((file) => file.type.startsWith("image/"))
    if (!images.length) {
      for (const item of event.clipboardData.items) {
        if (item.kind !== "file" || !item.type.startsWith("image/")) continue
        const file = item.getAsFile()
        if (file) images.push(file)
      }
    }
    if (!images.length) return
    event.preventDefault()
    addFiles(images)
  })

  useEffect(() => {
    if (!active) return
    document.addEventListener("paste", pasteImages)
    return () => document.removeEventListener("paste", pasteImages)
  }, [active])

  function drop(event: DragEvent) {
    event.preventDefault()
    setDragOver(false)
    if (!pending && event.dataTransfer.files.length) addFiles(event.dataTransfer.files)
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!files.length || pending) return
    setSelection((current) => ({ ...current, error: null }))
    const data = new FormData()
    if (bucket) data.append("bucket_id", String(bucket))
    for (const file of files) data.append("images[]", file)
    const batch = await upload(async () => {
      setTransfer({ phase: "sending", percent: null })
      try {
        return await uploadMultipart<UploadBatch>("/upload/images", data, setTransfer)
      } finally {
        setTransfer(null)
      }
    })
    if (batch?.files.length === files.length) {
      setSelection({ files: files.filter((_, index) => !batch.files[index].success), error: null })
    } else if (batch?.count === files.length) {
      setSelection({ files: [], error: null })
    }
  }

  return (
    <form onSubmit={submit} className="flex flex-col gap-4">
      <FieldGroup>
        <Field>
          <div
            className={cn("flex min-h-60 flex-col items-center justify-center gap-3 rounded-xl border border-dashed border-input bg-muted/35 p-6 text-center transition-colors", dragOver && "border-primary bg-secondary")}
            onDragOver={(event) => { event.preventDefault(); setDragOver(true) }}
            onDragLeave={(event) => {
              if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setDragOver(false)
            }}
            onDrop={drop}
          >
            <span className="grid size-12 place-items-center rounded-xl bg-secondary text-primary">
              <CloudUpload className="size-5" aria-hidden="true" />
            </span>
            <strong className="text-base font-medium">拖放图片到这里，或直接粘贴</strong>
            <FieldLabel htmlFor="upload-files" className="sr-only">选择图片</FieldLabel>
            <Input
              id="upload-files"
              ref={input}
              className="hidden"
              type="file"
              accept={allowedTypes.length ? allowedTypes.join(",") : "image/*"}
              multiple
              disabled={pending}
              onChange={(event) => {
                if (event.currentTarget.files?.length) addFiles(event.currentTarget.files)
                event.currentTarget.value = ""
              }}
            />
            <Button type="button" variant="outline" onClick={() => input.current?.click()} disabled={pending}>
              选择图片
            </Button>
            {Number.isFinite(maxFiles) || Number.isFinite(maxBytes) ? (
              <FieldDescription>
                {[
                  Number.isFinite(maxFiles) ? `每批最多 ${maxFiles} 张` : "",
                  Number.isFinite(maxBytes) ? `单文件不超过 ${formatBytes(maxBytes)}` : "",
                ].filter(Boolean).join(" · ")}
              </FieldDescription>
            ) : null}
          </div>
        </Field>
      </FieldGroup>
      {selectionError ? <ErrorNotice error={selectionError} /> : null}
      {files.length ? (
        <ul className="divide-y rounded-xl border">
          {files.map((file, index) => (
            <li key={`${file.name}-${file.lastModified}-${index}`} className="flex items-center gap-3 px-3 py-2">
              <FileImage className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
              <span className="min-w-0 flex-1 truncate text-sm" title={file.name}>{file.name}</span>
              <span className="shrink-0 text-xs text-muted-foreground">{formatBytes(file.size)}</span>
              <Button type="button" variant="ghost" size="icon-sm" disabled={pending} aria-label={`移除 ${file.name}`} onClick={() => setSelection((current) => ({
                ...current, files: current.files.filter((_, itemIndex) => index !== itemIndex),
              }))}>
                <X aria-hidden="true" />
              </Button>
            </li>
          ))}
        </ul>
      ) : null}
      {transfer?.phase === "sending" ? (
        <Progress value={transfer.percent}>
          <ProgressLabel>文件上传进度</ProgressLabel>
          {transfer.percent === null ? null : <ProgressValue />}
        </Progress>
      ) : null}
      {transfer?.phase === "processing" ? (
        <p role="status" className="text-sm font-medium">文件已传输，正在处理图片</p>
      ) : null}
      <Button type="submit" className="self-end" size="lg" disabled={!files.length || pending}>
        {pending ? <Spinner data-icon="inline-start" aria-hidden="true" /> : null}
        {transfer?.phase === "processing" ? "正在处理" : pending ? "正在上传" : "开始上传"}
      </Button>
    </form>
  )
}

function URLUpload({ bucket, pending, upload }: { bucket?: number; pending: boolean; upload: UploadRequest }) {
  const [url, setURL] = useState("")

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!url.trim() || pending) return
    const batch = await upload(async () => {
      const { file } = await api<{ file: UploadFileResult }>("/images/url", json({ url: url.trim(), bucket_id: bucket ? String(bucket) : undefined }))
      return { files: [file], count: file.success ? 1 : 0, failed_count: file.success ? 0 : 1 }
    })
    if (batch?.count) setURL("")
  }

  return (
    <form onSubmit={submit} className="flex flex-col gap-4">
      <FieldGroup>
        <Field>
          <FieldLabel htmlFor="image-url">图片网址</FieldLabel>
          <Input id="image-url" className="h-10" type="url" autoComplete="off" placeholder="https://example.com/image.png" value={url} onChange={(event) => setURL(event.currentTarget.value)} disabled={pending} required />
          <FieldDescription>请输入可公开访问的图片链接。</FieldDescription>
        </Field>
      </FieldGroup>
      <Button type="submit" className="self-end" size="lg" disabled={!url.trim() || pending}>
        {pending ? <Spinner data-icon="inline-start" aria-hidden="true" /> : null}
        {pending ? "正在导入" : "导入图片"}
      </Button>
    </form>
  )
}

function UploadResult({ result }: { result: UploadBatch }) {
  return (
    <Alert variant={result.count ? "default" : "destructive"}>
      {result.count ? <Check aria-hidden="true" /> : <CircleAlert aria-hidden="true" />}
      <AlertTitle>
        {result.count ? `已上传 ${result.count} 张图片` : "图片上传失败"}
        {result.count && result.failed_count ? `，${result.failed_count} 项失败` : ""}
      </AlertTitle>
      <AlertDescription>
        {result.files.length ? (
          <ul className="flex flex-col gap-1.5">
            {result.files.map((file, index) => (
              <li key={`${file.filename}-${index}`} className="break-all">
                {file.filename || "图片"}
                {file.success ? " · 成功" : ` · ${file.message || "上传失败"}`}
              </li>
            ))}
          </ul>
        ) : null}
      </AlertDescription>
    </Alert>
  )
}

function isUploadBatch(value: unknown): value is UploadBatch {
  if (typeof value !== "object" || value === null) return false
  const batch = value as Partial<UploadBatch>
  return Array.isArray(batch.files) && typeof batch.count === "number" && typeof batch.failed_count === "number"
}
