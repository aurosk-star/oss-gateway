import { useMutation, useQueryClient, type QueryClient } from "@tanstack/react-query"
import { Copy, HardDrive, Trash2 } from "lucide-react"
import { useId, useRef, useState, type ReactNode } from "react"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog"
import { FieldLabel } from "@/components/ui/field"
import { Label } from "@/components/ui/label"
import { SelectField } from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { Textarea } from "@/components/ui/textarea"
import { ErrorNotice } from "@/components/workspace-ui"
import type { GalleryLayout } from "@/features/gallery"
import { api, json, type GalleryImage } from "@/lib/api"

type DeleteTarget = Pick<GalleryImage, "id" | "filename">

interface BatchDeleteResponse {
  deleted_count: number
  failed: { id: number; message: string }[]
}

interface DeleteResult {
  deletedCount: number
  failures: (DeleteTarget & { message: string })[]
}

interface GallerySelectionProps {
  images: GalleryImage[]
  canModify: boolean
  layout: GalleryLayout
  canDeleteImage: (image: GalleryImage) => boolean
  canSwitchAccess: (image: GalleryImage) => boolean
  renderBatchOrganization?: (ids: number[]) => ReactNode
  renderImage: (image: GalleryImage, selection: {
    selected: boolean
    disabled: boolean
    onCheckedChange: (checked: boolean) => void
    onDeleted: () => void
  }) => ReactNode
}

const copyFormats = [
  { value: "link", label: "原图链接" },
  { value: "markdown", label: "Markdown" },
] as const
const maxDeleteTargets = 200
const imageLayouts: Record<GalleryLayout, string> = {
  grid: "grid grid-cols-1 gap-4 min-[420px]:grid-cols-2 md:grid-cols-3 lg:grid-cols-4",
  list: "flex flex-col gap-2",
  masonry: "columns-1 gap-4 min-[420px]:columns-2 md:columns-3 lg:columns-4",
}

export function GallerySelection({ images, canModify, layout, canDeleteImage, canSwitchAccess, renderBatchOrganization, renderImage }: GallerySelectionProps) {
  const [selected, setSelected] = useState<Set<number>>(() => new Set())
  const [copyFormat, setCopyFormat] = useState<(typeof copyFormats)[number]["value"]>("link")
  const [copyNotice, setCopyNotice] = useState("")
  const [manualCopy, setManualCopy] = useState("")
  const [deleteOpen, setDeleteOpen] = useState(false)
  const [deleteResult, setDeleteResult] = useState<DeleteResult>()
  const selectPageID = useId()
  const copyFormatID = useId()
  const copyButton = useRef<HTMLButtonElement>(null)
  const copyField = useRef<HTMLTextAreaElement>(null)
  const queryClient = useQueryClient()

  const visibleSelection = images.filter((image) => selected.has(image.id))
  const visibleIDs = new Set(images.map(({ id }) => id))
  // A storage error can leave an image in the deletion state, outside the active list.
  const hiddenFailures = deleteResult?.failures.filter(({ id }) => selected.has(id) && !visibleIDs.has(id)) ?? []
  const deleteTargets = [...visibleSelection, ...hiddenFailures]
  const originals = visibleSelection.flatMap((image) => {
    const url = safeImageURL(image.url)
    return url ? [{ filename: image.filename, url }] : []
  })
  const unavailableOriginals = visibleSelection.length - originals.length
  const allVisibleSelected = images.length > 0 && visibleSelection.length === images.length

  const deletion = useMutation({
    mutationFn: (targets: DeleteTarget[]) => api<BatchDeleteResponse>("/images/batch-delete", json({ ids: targets.map(({ id }) => id) })),
    onSuccess: (result, targets) => {
      const filenames = new Map(targets.map(({ id, filename }) => [id, filename]))
      const failures = result.failed.map((failure) => ({ ...failure, filename: filenames.get(failure.id) ?? String(failure.id) }))
      setDeleteResult({ deletedCount: result.deleted_count, failures })
      setSelected(new Set(failures.map(({ id }) => id)))
      setCopyNotice("")
      setDeleteOpen(false)
      return refreshAfterDeletion(queryClient)
    },
  })

  const canDeleteSelection = deleteTargets.length > 0 && deleteTargets.length <= maxDeleteTargets
    && visibleSelection.every(canDeleteImage) && !deletion.isPending

  function setChecked(targets: DeleteTarget[], checked: boolean) {
    setCopyNotice("")
    setSelected((previous) => {
      const next = new Set(previous)
      for (const { id } of targets) {
        if (checked) next.add(id)
        else next.delete(id)
      }
      return next
    })
  }

  async function copySelected() {
    setCopyNotice("")
    const content = originals.map(({ filename, url }) => {
      const absolute = new URL(url, window.location.origin).href
      if (copyFormat === "link") return absolute
      const alt = filename.replace(/[\r\n]+/g, " ").replace(/[\\[\]`*_<>~&]/g, "\\$&")
      const escaped = absolute.replace(/[\\&<>]/g, "\\$&")
      const destination = /[()]/.test(absolute) ? `<${escaped}>` : escaped
      return `![${alt}](${destination})`
    }).join("\n")

    try {
      await navigator.clipboard.writeText(content)
      setCopyNotice(`已复制 ${originals.length} 张图片的${copyFormat === "link" ? "原图链接" : " Markdown"}。`)
    } catch {
      setManualCopy(content)
    }
  }

  return (
    <>
      {images.length > 0 || deleteTargets.length > 0 ? (
        <div role="group" aria-label="图片批量操作" className="flex flex-wrap items-center gap-x-4 gap-y-3 rounded-xl border bg-card p-3">
          {images.length > 0 ? (
            <div className="flex min-h-8 items-center gap-2">
              <Checkbox
                id={selectPageID}
                checked={allVisibleSelected}
                indeterminate={visibleSelection.length > 0 && !allVisibleSelected}
                disabled={deletion.isPending}
                onCheckedChange={(checked) => setChecked(images, checked)}
                className="data-indeterminate:[&>span]:h-0.5 data-indeterminate:[&>span]:w-2 data-indeterminate:[&>span]:rounded-full data-indeterminate:[&>span]:bg-current data-indeterminate:[&_svg]:hidden"
              />
              <Label htmlFor={selectPageID}>全选本页</Label>
            </div>
          ) : null}
          <p role="status" className="text-sm text-muted-foreground">已选 {deleteTargets.length} 张图片</p>
          <div className="flex flex-wrap items-center gap-2 sm:ml-auto">
            <FieldLabel htmlFor={copyFormatID} className="sr-only">复制格式</FieldLabel>
            <SelectField
              id={copyFormatID}
              items={copyFormats}
              value={copyFormat}
              disabled={!originals.length || deletion.isPending}
              onValueChange={(value) => {
                if (value) {
                  setCopyFormat(value)
                  setCopyNotice("")
                }
              }}
            />
            <Button ref={copyButton} type="button" variant="outline" disabled={!originals.length || deletion.isPending} onClick={() => void copySelected()}>
              <Copy data-icon="inline-start" aria-hidden="true" />
              复制所选
            </Button>
            {canModify && !deletion.isPending && visibleSelection.length ? renderBatchOrganization?.(visibleSelection.map(({ id }) => id)) : null}
            {canModify && visibleSelection.length > 1 && visibleSelection.every(canSwitchAccess)
              ? <BatchAccessSource images={visibleSelection} disabled={deletion.isPending} />
              : null}
            {canModify ? (
              <AlertDialog open={deleteOpen} onOpenChange={(open) => {
                if (deletion.isPending) return
                if (open) deletion.reset()
                setDeleteOpen(open)
              }}>
                <AlertDialogTrigger render={<Button variant="destructive" />} disabled={!canDeleteSelection}>
                  <Trash2 data-icon="inline-start" aria-hidden="true" />
                  批量删除
                </AlertDialogTrigger>
                <AlertDialogContent>
                  <AlertDialogHeader>
                    <AlertDialogTitle>批量删除</AlertDialogTitle>
                    <AlertDialogDescription>删除 {deleteTargets.length} 张图片后，这些图片的共享链接将失效。</AlertDialogDescription>
                  </AlertDialogHeader>
                  {deletion.isError ? <ErrorNotice error={deletion.error} /> : null}
                  <AlertDialogFooter>
                    <AlertDialogCancel disabled={deletion.isPending}>取消</AlertDialogCancel>
                    <AlertDialogAction
                      variant="destructive"
                      type="button"
                      disabled={!canDeleteSelection}
                      onClick={() => deletion.mutate(deleteTargets)}
                    >
                      {deletion.isPending ? <Spinner data-icon="inline-start" aria-hidden="true" /> : null}
                      确认删除
                    </AlertDialogAction>
                  </AlertDialogFooter>
                </AlertDialogContent>
              </AlertDialog>
            ) : null}
            {deleteTargets.length ? (
              <Button type="button" variant="ghost" disabled={deletion.isPending} onClick={() => {
                setSelected(new Set())
                setCopyNotice("")
              }}>清空选择</Button>
            ) : null}
          </div>
          {copyNotice ? <p role="status" className="basis-full text-sm text-muted-foreground">{copyNotice}</p> : null}
          {unavailableOriginals ? <p role="status" className="basis-full text-sm text-muted-foreground">{unavailableOriginals} 张图片缺少可用的原图链接。</p> : null}
          {canModify && deleteTargets.length > maxDeleteTargets ? <p role="status" className="basis-full text-sm text-muted-foreground">每次最多删除 {maxDeleteTargets} 张图片，请减少选择。</p> : null}
        </div>
      ) : null}

      {deleteResult ? (
        <Alert role={deleteResult.failures.length ? "alert" : "status"} variant={deleteResult.failures.length ? "destructive" : "default"}>
          <AlertTitle>
            {deleteResult.failures.length
              ? `已删除 ${deleteResult.deletedCount} 张图片，${deleteResult.failures.length} 张失败。`
              : `已删除 ${deleteResult.deletedCount} 张图片。`}
          </AlertTitle>
          {deleteResult.failures.length ? (
            <AlertDescription>
              <ul className="mt-1 list-disc pl-4">
                {deleteResult.failures.map(({ id, filename, message }) => <li key={id} className="wrap-anywhere">{filename}：{message}</li>)}
              </ul>
            </AlertDescription>
          ) : null}
        </Alert>
      ) : null}

      <Dialog open={manualCopy.length > 0} onOpenChange={(open) => {
        if (!open) setManualCopy("")
      }}>
        <DialogContent initialFocus={copyField} finalFocus={copyButton} showCloseButton={false}>
          <DialogHeader>
            <DialogTitle>手动复制</DialogTitle>
            <DialogDescription>浏览器无法访问剪贴板，请复制下方文本。</DialogDescription>
          </DialogHeader>
          <Textarea ref={copyField} aria-label="待复制文本" className="max-h-[50dvh]" readOnly value={manualCopy} onFocus={(event) => event.currentTarget.select()} />
          <DialogFooter><DialogClose render={<Button variant="outline" />}>关闭</DialogClose></DialogFooter>
        </DialogContent>
      </Dialog>

      {images.length ? (
        <ul aria-label="图片结果" className={imageLayouts[layout]}>
          {images.map((image) => renderImage(image, {
            selected: selected.has(image.id),
            disabled: deletion.isPending,
            onCheckedChange: (checked) => setChecked([image], checked),
            onDeleted: () => setChecked([image], false),
          }))}
        </ul>
      ) : null}
    </>
  )
}

function BatchAccessSource({ images, disabled }: { images: GalleryImage[]; disabled: boolean }) {
  const client = useQueryClient()
  const fieldID = useId()
  const [open, setOpen] = useState(false)
  const [target, setTarget] = useState<number | null>(null)
  const sources = images.map((image) => new Set(
    image.storage_statuses?.filter((source) => source.status === "success" && !source.bucket_disabled)
      .map((source) => source.bucket_id),
  ))
  const choices = (images[0]?.storage_statuses ?? [])
    .filter(({ bucket_id }) => sources.every((ids) => ids.has(bucket_id))
      && images.some((image) => (image.access_bucket_id || image.bucket_id) !== bucket_id))
    .map(({ bucket_id, bucket_name }) => ({ value: bucket_id, label: bucket_name }))
  const change = useMutation({
    mutationFn: ({ ids, bucketID }: { ids: number[]; bucketID: number }) =>
      api("/images/access-source", { ...json({ image_ids: ids, bucket_id: bucketID }), method: "PUT" }),
    onSuccess: async () => {
      setOpen(false)
      await client.invalidateQueries({ queryKey: ["gallery"] })
    },
  })

  return (
    <>
      <Dialog open={open} onOpenChange={(next) => {
        if (change.isPending) return
        if (next) {
          change.reset()
          setTarget(null)
        }
        setOpen(next)
      }}>
        <DialogTrigger render={<Button type="button" variant="outline" />} disabled={disabled}>
          <HardDrive data-icon="inline-start" aria-hidden="true" />
          批量切换访问源
        </DialogTrigger>
        <DialogContent showCloseButton={false}>
          <DialogHeader>
            <DialogTitle>批量切换访问源</DialogTitle>
            <DialogDescription>{choices.length
              ? `从 ${images.length} 张图片均可访问的副本中选择一个存储源。`
              : "所选图片没有可切换的共同访问源。"}</DialogDescription>
          </DialogHeader>
          {choices.length ? (
            <div className="flex flex-col gap-2">
              <FieldLabel htmlFor={fieldID}>目标存储源</FieldLabel>
              <SelectField id={fieldID} items={choices} value={target} placeholder="选择存储源"
                onValueChange={setTarget} disabled={change.isPending} className="w-full" />
            </div>
          ) : null}
          {change.isError ? <ErrorNotice error={change.error} /> : null}
          <DialogFooter>
            <DialogClose render={<Button variant="outline" disabled={change.isPending} />}>取消</DialogClose>
            {choices.length ? (
              <Button type="button" disabled={change.isPending || !choices.some(({ value }) => value === target)}
                onClick={() => {
                  if (target !== null) change.mutate({ ids: images.map(({ id }) => id), bucketID: target })
                }}>
                {change.isPending ? <Spinner data-icon="inline-start" aria-hidden="true" /> : null}
                确认切换
              </Button>
            ) : null}
          </DialogFooter>
        </DialogContent>
      </Dialog>
      {change.isSuccess ? <span role="status" className="text-sm text-muted-foreground">已切换 {change.variables.ids.length} 张图片的访问源。</span> : null}
    </>
  )
}

export async function refreshAfterDeletion(queryClient: QueryClient) {
  await Promise.all([
    queryClient.invalidateQueries({ queryKey: ["gallery"] }),
    queryClient.invalidateQueries({ queryKey: ["gallery-organization"] }),
    queryClient.invalidateQueries({ queryKey: ["dashboard"] }),
  ])
}

export function safeImageURL(url: string) {
  if (/^\/(?![\/\\])/.test(url) && !/[\t\r\n]/.test(url)) return url
  try {
    const parsed = new URL(url)
    if (parsed.protocol === "https:" || parsed.protocol === "http:") return parsed.href
  } catch {
    return ""
  }
  return ""
}
