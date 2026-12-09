import { Progress } from "@/components/ui/progress"
import { SelectField } from "@/components/ui/select"
import { useQuery, useQueryClient } from "@tanstack/react-query"
import { useEffect, useRef, useState, type FormEvent } from "react"
import { Button } from "@/components/ui/button"
import { Field, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { ErrorNotice, formatBytes } from "@/components/workspace-ui"
import { api, json } from "@/lib/api"

interface UploadInstruction {
  url: string
  method: string
  headers: Record<string, string>
}

interface DirectTask {
  id: string
  filename: string
  status: string
  retryable: boolean
  upload?: UploadInstruction
}

const labels: Record<string, string> = {
  created: "等待签名",
  signed: "等待上传",
  uploading: "上传中",
  queued: "等待处理",
  processing: "正在处理图片",
  cleanup_pending: "正在完成上传",
  completed: "已发布到图库",
  cancelling: "正在取消",
  cancelled: "已取消",
  expired: "已过期",
  failed: "处理失败",
}
const pollingStatuses = new Set(["uploading", "queued", "processing", "cleanup_pending", "cancelling"])
const tasksPath = "/uploads/direct"
const tasksKey = ["direct-upload-tasks"]

export function DirectUpload({ buckets, maxBytes }: { buckets: { id: number; name: string }[]; maxBytes: number }) {
  const queryClient = useQueryClient()
  const query = useQuery({
    queryKey: tasksKey,
    queryFn: ({ signal }) => api<DirectTask[]>(tasksPath, { signal }),
    refetchInterval: ({ state }) => state.data?.some((task) => pollingStatuses.has(task.status)) ? 1500 : false,
  })
  const [selectedBucket, setSelectedBucket] = useState(buckets[0].id)
  const bucketID = buckets.some((bucket) => bucket.id === selectedBucket) ? selectedBucket : buckets[0].id
  const [file, setFile] = useState<File | null>(null)
  const [pending, setPending] = useState(false)
  const [transfer, setTransfer] = useState<{ label: string; percent: number | null } | null>(null)
  const [error, setError] = useState<unknown>(null)
  const input = useRef<HTMLInputElement>(null)
  const operation = useRef<AbortController | null>(null)
  useEffect(() => () => operation.current?.abort(), [])
  const completed = query.data?.filter((task) => task.status === "completed").map((task) => task.id).join(",")
  useEffect(() => {
    if (completed) {
      void queryClient.invalidateQueries({ queryKey: ["gallery"] })
      void queryClient.invalidateQueries({ queryKey: ["dashboard"] })
    }
  }, [completed, queryClient])

  function record(task: DirectTask) {
    queryClient.setQueryData<DirectTask[]>(tasksKey, (current = []) => [task, ...current.filter((item) => item.id !== task.id)])
  }

  async function run(action: (signal: AbortSignal) => Promise<DirectTask>) {
    if (operation.current) return
    const controller = new AbortController()
    operation.current = controller
    setError(null)
    setPending(true)
    try {
      record(await action(controller.signal))
    } catch (error) {
      if (!controller.signal.aborted) setError(error)
    } finally {
      operation.current = null
      if (!controller.signal.aborted) {
        setPending(false)
        setTransfer(null)
      }
      void queryClient.invalidateQueries({ queryKey: tasksKey })
    }
  }

  async function transferFile(task: DirectTask, selected: File, signal: AbortSignal) {
    record(task)
    const path = tasksPath + "/" + task.id
    function fallback() {
      setTransfer({ label: "正在通过服务器中转", percent: null })
      const data = new FormData()
      data.append("file", selected)
      return api<DirectTask>(path + "/fallback", { method: "POST", body: data, signal })
    }
    if (task.upload) {
      setTransfer({ label: "正在上传到 R2", percent: 0 })
      try {
        await putFile(task.upload, selected, signal, (percent) => setTransfer({ label: "正在上传到 R2", percent }))
      } catch (error) {
        if (signal.aborted) throw error
        return fallback()
      }
    }
    if (task.status === "created") return fallback()
    setTransfer({ label: "正在确认上传", percent: null })
    return api<DirectTask>(path + "/complete", { method: "POST", signal })
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!file) return
    const selected = file
    if (selected.size === 0 || (maxBytes > 0 && selected.size > maxBytes)) {
      setError(new Error(selected.size === 0 ? "请选择非空图片。" : `单文件不得超过 ${formatBytes(maxBytes)}。`))
      return
    }
    void run(async (signal) => {
      const task = await api<DirectTask>(tasksPath, { ...json({
        client_id: createClientID(),
        bucket_id: bucketID,
        filename: selected.name,
        size: selected.size,
        content_type: selected.type,
      }), signal })
      const confirmed = await transferFile(task, selected, signal)
      setFile(null)
      if (input.current) input.current.value = ""
      return confirmed
    })
  }

  function taskAction(task: DirectTask, action: "complete" | "retry" | "cancel") {
    const path = tasksPath + "/" + task.id
    void run(async (signal) => {
      if (action === "cancel") return api<DirectTask>(path, { method: "DELETE", signal })
      if (action === "complete") return api<DirectTask>(path + "/complete", { method: "POST", signal })
      if (!file || file.name !== task.filename) throw new Error("请选择原始图片后重试。")
      const retry = await api<DirectTask>(path + "/retry", { method: "POST", signal })
      return transferFile(retry, file, signal)
    })
  }

  return (
    <div className="flex flex-col gap-4">
      <form onSubmit={submit} className="flex flex-col gap-4">
        <Field>
          <FieldLabel htmlFor="direct-bucket">存储桶</FieldLabel>
          <SelectField
            id="direct-bucket"
            className="w-full"
            disabled={pending}
            value={bucketID}
            items={buckets.map(({ id, name }) => ({ value: id, label: name }))}
            onValueChange={(value) => { if (value !== null) setSelectedBucket(value) }}
          />
        </Field>
        <Field>
          <FieldLabel htmlFor="direct-file">图片</FieldLabel>
          <Input id="direct-file" ref={input} type="file" accept="image/*" disabled={pending} onChange={(event) => setFile(event.currentTarget.files?.[0] ?? null)} />
        </Field>
        <Button type="submit" className="self-end" disabled={pending || !file}>开始直传</Button>
      </form>
      {transfer ? (
        <div className="flex flex-col gap-2" role="status">
          <span className="text-sm">{transfer.label}{transfer.percent === null ? "" : ` · ${transfer.percent}%`}</span>
          <Progress aria-label={transfer.label} value={transfer.percent} />
        </div>
      ) : null}
      {error || query.error ? <ErrorNotice error={error ?? query.error} /> : null}
      {query.data?.length ? (
        <ul className="divide-y rounded-xl border" aria-label="直传任务">
          {query.data.map((task) => (
            <li key={task.id} className="flex flex-wrap items-center gap-2 px-3 py-2 text-sm">
              <span className="min-w-0 flex-1 truncate" title={task.filename}>{task.filename}</span>
              <span className="text-muted-foreground">{labels[task.status] ?? task.status}</span>
              {task.status === "signed" ? <Button type="button" variant="outline" size="sm" disabled={pending} onClick={() => taskAction(task, "complete")}>确认已上传</Button> : null}
              {task.status === "failed" && task.retryable ? <Button type="button" variant="outline" size="sm" disabled={pending || file?.name !== task.filename} onClick={() => taskAction(task, "retry")}>重试</Button> : null}
              {["created", "signed", "queued", "failed"].includes(task.status) ? <Button type="button" variant="ghost" size="sm" disabled={pending} onClick={() => taskAction(task, "cancel")}>取消</Button> : null}
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  )
}

function createClientID() {
  if (typeof crypto.randomUUID === "function") return crypto.randomUUID()
  const bytes = crypto.getRandomValues(new Uint8Array(16))
  bytes[6] = (bytes[6] & 0x0f) | 0x40
  bytes[8] = (bytes[8] & 0x3f) | 0x80
  const hex = Array.from(bytes, (value) => value.toString(16).padStart(2, "0")).join("")
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
}

function putFile(instruction: UploadInstruction, file: File, signal: AbortSignal, progress: (percent: number) => void) {
  return new Promise<void>((resolve, reject) => {
    if (signal.aborted) {
      reject(signal.reason)
      return
    }
    const request = new XMLHttpRequest()
    request.open(instruction.method, instruction.url)
    request.timeout = 120_000
    for (const [key, value] of Object.entries(instruction.headers)) request.setRequestHeader(key, value)
    const abort = () => request.abort()
    signal.addEventListener("abort", abort, { once: true })
    request.upload.onprogress = (event) => {
      if (event.lengthComputable) progress(Math.round(event.loaded / event.total * 100))
    }
    request.onloadend = () => {
      signal.removeEventListener("abort", abort)
      if (request.status >= 200 && request.status < 300) resolve()
      else reject(new Error("R2 直传失败。"))
    }
    request.send(file)
  })
}
