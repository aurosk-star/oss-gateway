import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { CloudUpload, File, X } from "lucide-react"
import { useRef, useState, type FormEvent } from "react"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Progress, ProgressLabel, ProgressValue } from "@/components/ui/progress"
import { SelectField } from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { ErrorNotice, formatBytes, Loading } from "@/components/workspace-ui"
import { api } from "@/lib/api"
import { uploadMultipart, type FileTransfer } from "@/lib/multipart-upload"
import { cn } from "@/lib/utils"

interface FileConfig {
  can_upload: boolean
  max_file_size: number
  allowed_types: string[]
  buckets: { id: number; name: string }[]
  default_bucket: number
}

export function PrivateFileUpload({ userID, active }: { userID: number; active: boolean }) {
  const policy = useQuery({
    queryKey: ["file-config", userID],
    queryFn: ({ signal }) => api<FileConfig>("/files/config", { signal }),
    enabled: active,
  })
  if (policy.isError) return <ErrorNotice error={policy.error} retry={() => void policy.refetch()} />
  if (!policy.data) return <Loading>正在获取文件上传设置</Loading>

  const config = policy.data
  if (!config.can_upload || !config.buckets?.length) {
    return <Alert><AlertDescription>{config.can_upload ? "当前没有可用的文件存储源。" : "当前账号没有文件上传权限。"}</AlertDescription></Alert>
  }
  return <PrivateUploadForm userID={userID} config={config} />
}

function PrivateUploadForm({ userID, config }: { userID: number; config: FileConfig }) {
  const queryClient = useQueryClient()
  const input = useRef<HTMLInputElement>(null)
  const [file, setFile] = useState<File>()
  const [selectedBucket, setSelectedBucket] = useState<number>()
  const [transfer, setTransfer] = useState<FileTransfer | null>(null)
  const [dragOver, setDragOver] = useState(false)
  const [selectionError, setSelectionError] = useState<Error | null>(null)
  const bucket = config.buckets.find(({ id }) => id === (selectedBucket ?? config.default_bucket))?.id ?? config.buckets[0].id
  const allowedTypes = config.allowed_types.includes("*") ? "" : config.allowed_types.join(",")
  const acceptsMarkdown = config.allowed_types.some((type) => type === "text/markdown" || type === "text/plain" || type === "text/*")
  const accept = allowedTypes && acceptsMarkdown ? allowedTypes + ",.md,.markdown" : allowedTypes
  const upload = useMutation({
    mutationFn: async ({ file, bucket }: { file: File; bucket: number }) => {
      const data = new FormData()
      data.append("file", file)
      data.append("bucket_id", String(bucket))
      setTransfer({ phase: "sending", percent: null })
      try {
        return await uploadMultipart<{ filename: string }>("/files", data, setTransfer)
      } finally {
        setTransfer(null)
      }
    },
    onSuccess: async () => {
      setFile(undefined)
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ["files", userID] }),
        queryClient.invalidateQueries({ queryKey: ["dashboard"] }),
      ])
    },
  })

  function selectFiles(files: FileList) {
    if (upload.isPending || files.length === 0) return
    if (files.length > 1) {
      setSelectionError(new Error("每次请选择一个文件。"))
      return
    }
    const selected = files[0]
    if (selected.size > config.max_file_size) {
      setSelectionError(new Error(`${selected.name} 超过单文件上限 ${formatBytes(config.max_file_size)}。`))
      return
    }
    upload.reset()
    setSelectionError(null)
    setFile(selected)
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (file && file.size <= config.max_file_size && !selectionError && !upload.isPending) {
      upload.mutate({ file, bucket })
    }
  }

  return (
    <form className="flex flex-col gap-4" onSubmit={submit}>
      <FieldGroup className="gap-4">
        <Field className="max-w-xs">
          <FieldLabel htmlFor="private-upload-bucket">存储源</FieldLabel>
          <SelectField id="private-upload-bucket" value={bucket} disabled={upload.isPending} className="w-full"
            items={config.buckets.map(({ id, name }) => ({ value: id, label: name }))}
            onValueChange={(value) => setSelectedBucket(value ?? undefined)} />
        </Field>
        <Field>
          <div
            className={cn("flex min-h-60 flex-col items-center justify-center gap-3 rounded-xl border border-dashed border-input bg-muted/35 p-6 text-center transition-colors", dragOver && "border-primary bg-secondary")}
            onDragOver={(event) => { event.preventDefault(); if (!upload.isPending) setDragOver(true) }}
            onDragLeave={(event) => {
              if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setDragOver(false)
            }}
            onDrop={(event) => {
              event.preventDefault()
              setDragOver(false)
              selectFiles(event.dataTransfer.files)
            }}
          >
            <span className="grid size-12 place-items-center rounded-xl bg-secondary text-primary">
              <CloudUpload className="size-5" aria-hidden="true" />
            </span>
            <strong className="text-base font-medium">拖放文件到这里</strong>
            <FieldLabel htmlFor="private-upload-file" className="sr-only">选择文件</FieldLabel>
            <Input id="private-upload-file" ref={input} className="hidden" type="file" disabled={upload.isPending}
              aria-describedby="private-upload-limit" accept={accept || undefined}
              onChange={(event) => {
                if (event.currentTarget.files) selectFiles(event.currentTarget.files)
                event.currentTarget.value = ""
              }} />
            <Button type="button" variant="outline" disabled={upload.isPending} onClick={() => input.current?.click()}>选择文件</Button>
            <FieldDescription id="private-upload-limit" className="max-w-full break-all">
              单文件不超过 {formatBytes(config.max_file_size)}
              {allowedTypes ? " · " + config.allowed_types.join("、") : ""}
            </FieldDescription>
          </div>
        </Field>
      </FieldGroup>
      {file ? (
        <div className="flex items-center gap-3 rounded-xl border px-3 py-2">
          <File className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
          <span className="min-w-0 flex-1 truncate" title={file.name}>{file.name}</span>
          <span className="shrink-0 text-xs text-muted-foreground">{formatBytes(file.size)}</span>
          <Button type="button" variant="ghost" size="icon-sm" disabled={upload.isPending} aria-label={`移除 ${file.name}`}
            onClick={() => { setFile(undefined); setSelectionError(null); upload.reset() }}>
            <X aria-hidden="true" />
          </Button>
        </div>
      ) : null}
      {transfer?.phase === "sending" ? (
        <Progress value={transfer.percent}>
          <ProgressLabel>文件上传进度</ProgressLabel>
          {transfer.percent !== null ? <ProgressValue /> : null}
        </Progress>
      ) : null}
      {transfer?.phase === "processing" ? <Loading>正在写入存储源</Loading> : null}
      {selectionError ? <ErrorNotice error={selectionError} /> : null}
      {upload.isError ? <ErrorNotice error={upload.error} /> : null}
      {upload.isSuccess ? <Alert role="status"><AlertDescription className="break-all">已上传 {upload.data.filename}</AlertDescription></Alert> : null}
      <Button className="self-end" type="submit" size="lg" disabled={!file || file.size > config.max_file_size || Boolean(selectionError) || upload.isPending}>
        {upload.isPending ? <Spinner data-icon="inline-start" aria-hidden="true" /> : null}
        {upload.isPending ? "正在上传" : "上传文件"}
      </Button>
    </form>
  )
}
