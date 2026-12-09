import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { useState } from "react"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { SelectField } from "@/components/ui/select"
import { ErrorNotice, Loading } from "@/components/workspace-ui"
import { api, json } from "@/lib/api"

interface FileShare {
  id: number
  expires_at: string
  url?: string
}

const durations = [
  { label: "1 小时", value: 3600 },
  { label: "1 天", value: 86400 },
  { label: "7 天", value: 604800 },
  { label: "30 天", value: 2592000 },
]

const shareDate = new Intl.DateTimeFormat("zh-CN", { dateStyle: "medium", timeStyle: "short" })

export function FileShares({ fileID, filename, userID, onClose }: {
  fileID: number; filename: string; userID: number; onClose: () => void
}) {
  const queryClient = useQueryClient()
  const [duration, setDuration] = useState(86400)
  const [newLink, setNewLink] = useState<{ id: number; url: string }>()
  const [copyStatus, setCopyStatus] = useState("")
  const queryKey = ["file-shares", userID, fileID] as const
  const path = "/files/" + fileID + "/shares"
  const shares = useQuery({ queryKey, queryFn: ({ signal }) => api<FileShare[]>(path, { signal }) })
  const create = useMutation({
    mutationFn: (seconds: number) => api<FileShare>(path, json({ expires_in: seconds })),
    onSuccess: async (share) => {
      if (share.url) setNewLink({ id: share.id, url: new URL(share.url, window.location.origin).href })
      setCopyStatus("")
      await queryClient.invalidateQueries({ queryKey })
    },
  })
  const revoke = useMutation({
    mutationFn: (id: number) => api(path + "/" + id, { method: "DELETE" }),
    onSuccess: async (_, id) => {
      if (newLink?.id === id) {
        setNewLink(undefined)
        setCopyStatus("")
      }
      await queryClient.invalidateQueries({ queryKey })
    },
  })

  async function copyLink(url: string) {
    try {
      await navigator.clipboard.writeText(url)
      setCopyStatus("链接已复制")
    } catch {
      setCopyStatus("浏览器无法自动复制，请选中链接手动复制。")
    }
  }

  return (
    <Dialog open onOpenChange={(open) => { if (!open) onClose() }}>
      <DialogContent className="max-h-[calc(100dvh-2rem)] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>分享文件</DialogTitle>
          <DialogDescription className="break-all">{filename}。持有链接的人可在有效期内下载。</DialogDescription>
        </DialogHeader>
        <Field>
          <FieldLabel htmlFor="share-duration">有效期</FieldLabel>
          <div className="flex flex-wrap gap-2">
            <SelectField id="share-duration" value={duration} items={durations} disabled={create.isPending}
              onValueChange={(value) => { if (value !== null) setDuration(value) }} />
            <Button disabled={create.isPending} onClick={() => create.mutate(duration)}>
              {create.isPending ? "正在生成" : "生成链接"}
            </Button>
          </div>
        </Field>
        {create.isError ? <ErrorNotice error={create.error} /> : null}
        {newLink ? <Field>
          <FieldLabel htmlFor="file-share-url">分享链接</FieldLabel>
          <div className="flex gap-2">
            <Input id="file-share-url" readOnly value={newLink.url} onFocus={(event) => event.currentTarget.select()} />
            <Button variant="outline" onClick={() => void copyLink(newLink.url)}>复制</Button>
          </div>
          <p className="text-xs text-muted-foreground" role="status">{copyStatus || "请现在保存链接。关闭后仍可查看有效期和撤销授权。"}</p>
        </Field> : null}
        {shares.isPending ? <Loading>正在读取分享链接</Loading> : null}
        {shares.isError ? <ErrorNotice error={shares.error} retry={() => void shares.refetch()} /> : null}
        {revoke.isError ? <ErrorNotice error={revoke.error} /> : null}
        {shares.data?.length ? (
          <ul className="flex flex-col divide-y">
            {shares.data.map((share) => (
              <li key={share.id} className="flex items-center justify-between gap-3 py-2">
                <span className="text-sm">到期时间 {shareDate.format(new Date(share.expires_at))}</span>
                <Button size="sm" variant="outline" disabled={revoke.isPending} onClick={() => revoke.mutate(share.id)}>撤销</Button>
              </li>
            ))}
          </ul>
        ) : shares.isSuccess ? (
          <p className="text-sm text-muted-foreground">暂无有效分享链接。</p>
        ) : null}
      </DialogContent>
    </Dialog>
  )
}
