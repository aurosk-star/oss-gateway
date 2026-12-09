import { Card, CardContent } from "@/components/ui/card"
import { SelectField } from "@/components/ui/select"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { ArrowLeft, ArrowRight, Copy, ExternalLink, ImageIcon, Search, Trash2 } from "lucide-react"
import { useId, useState, type FormEvent, type ReactNode } from "react"
import {
  AlertDialog,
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
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog"
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty"
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { ErrorNotice, Loading, formatBytes } from "@/components/workspace-ui"
import { GallerySelection, refreshAfterDeletion, safeImageURL } from "@/features/gallery-batch"
import { api, hasPermission, json, loginSettingsQuery, sessionQuery, type GalleryImage, type GalleryPage } from "@/lib/api"
import { cn } from "@/lib/utils"

const layouts = [
  { value: "grid", label: "网格" },
  { value: "list", label: "列表" },
  { value: "masonry", label: "瀑布流" },
] as const
export type GalleryLayout = (typeof layouts)[number]["value"]
const scopes = [{ value: "mine", label: "我的图库" }, { value: "all", label: "全站图库" }] as const

interface GalleryProps {
  page: number
  search: string
  folder?: number
  tag?: number
  managed: boolean
  canViewAll: boolean
  layout: GalleryLayout
  tools?: ReactNode
  renderOrganization?: (image: GalleryImage) => ReactNode
  renderBatchOrganization?: (ids: number[]) => ReactNode
  onSearch: (search: string) => void
  onPage: (page: number) => void
  onScope: (scope: "all" | undefined) => void
  onLayout: (layout: GalleryLayout) => void
}

export function Gallery({ page, search, folder, tag, managed, canViewAll, layout, tools, renderOrganization, renderBatchOrganization, onSearch, onPage, onScope, onLayout }: GalleryProps) {
  const session = useQuery(sessionQuery)
  const settings = useQuery(loginSettingsQuery)
  const canModify = Boolean(session.data) && settings.isSuccess && !settings.data.demo_read_only
  const queryKey = ["gallery", session.data?.id, session.data?.username, managed, search, page, folder, tag]
  const query = useQuery({
    queryKey,
    queryFn: ({ signal }) => {
      const params = new URLSearchParams({ scope: managed ? "all" : "mine", page: String(page), limit: "20", search })
      if (folder !== undefined) params.set("folder_id", String(folder))
      if (tag !== undefined) params.set("tags", String(tag))
      return api<GalleryPage>((managed ? "/admin/images?" : "/images?") + params, { signal })
    },
  })
  const images = query.data?.images ?? []
  const total = query.data?.total ?? 0
  const pages = query.data?.total_pages ?? 0

  function canManageImage(image: GalleryImage, permission: string) {
    const user = session.data
    if (!canModify || !user) return false
    if (!managed || image.user_id === user.id || user.isSuperAdmin) return true
    return image.user_id !== 1 && hasPermission(user, permission)
  }

  function searchImages(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    onSearch(String(form.get("search") ?? "").trim())
  }

  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-3xl font-semibold tracking-tight sm:text-4xl">图库</h1>
          {query.data ? <p className="mt-2 text-sm text-muted-foreground">共 {total} 张图片</p> : null}
        </div>
        <Button nativeButton={false} render={<Link to="/" />}>上传图片</Button>
      </div>
      {tools}
      <div className="flex flex-wrap items-end justify-between gap-3">
        <form key={search} role="search" onSubmit={searchImages} className="flex min-w-56 max-w-lg flex-1 items-end gap-2">
          <FieldGroup className="min-w-0 flex-1">
            <Field>
              <FieldLabel htmlFor="gallery-search" className="sr-only">搜索图片</FieldLabel>
              <Input id="gallery-search" name="search" type="search" placeholder="搜索图片名称" defaultValue={search} maxLength={200} />
            </Field>
          </FieldGroup>
          <Button type="submit" variant="outline">
            <Search data-icon="inline-start" aria-hidden="true" />
            搜索
          </Button>
        </form>
        <div className="flex flex-wrap items-end gap-3">
          {canViewAll ? (
            <Field className="w-auto gap-1.5">
              <FieldLabel htmlFor="gallery-scope">图库范围</FieldLabel>
              <SelectField id="gallery-scope" items={scopes} value={managed ? "all" : "mine"}
                onValueChange={(value) => { if (value) onScope(value === "all" ? "all" : undefined) }} />
            </Field>
          ) : null}
          <Field className="w-auto gap-1.5">
            <FieldLabel htmlFor="gallery-layout">显示方式</FieldLabel>
            <SelectField id="gallery-layout" items={layouts} value={layout}
              onValueChange={(value) => { if (value) onLayout(value) }} />
          </Field>
        </div>
      </div>
      {query.isPending ? <Loading>正在加载图库</Loading> : null}
      {query.isError ? <ErrorNotice error={query.error} retry={() => void query.refetch()} /> : null}
      {query.data && images.length === 0 ? (
        <Empty className="min-h-72 rounded-xl border bg-card">
          <EmptyHeader>
            <EmptyMedia variant="icon"><ImageIcon aria-hidden="true" /></EmptyMedia>
            <EmptyTitle>{search || folder !== undefined || tag !== undefined ? "没有匹配的图片" : "这里还没有图片"}</EmptyTitle>
            {search ? <EmptyDescription>试试其他关键词。</EmptyDescription> : null}
          </EmptyHeader>
          <EmptyContent>
            {search
              ? <Button type="button" variant="outline" onClick={() => onSearch("")}>清除搜索</Button>
              : <Button variant="outline" nativeButton={false} render={<Link to="/" />}>上传第一张图片</Button>}
          </EmptyContent>
        </Empty>
      ) : null}
      <GallerySelection
        key={JSON.stringify(queryKey)}
        images={images}
        canModify={canModify}
        layout={layout}
        canDeleteImage={(image) => canManageImage(image, "image:delete")}
        canSwitchAccess={(image) => canManageImage(image, "image:access:source")}
        renderBatchOrganization={renderBatchOrganization}
        renderImage={(image, selection) => (
          <GalleryCard key={image.id} image={image} layout={layout} showOwner={managed}
            canModify={canModify} canDelete={canManageImage(image, "image:delete")}
            canSwitchAccess={canManageImage(image, "image:access:source")} renderOrganization={renderOrganization} {...selection} />
        )}
      />
      {pages > 1 || page > 1 ? (
        <nav className="flex justify-end gap-2" aria-label="图库分页">
          <Button type="button" variant="outline" onClick={() => onPage(page - 1)} disabled={page <= 1 || query.isFetching}>
            <ArrowLeft data-icon="inline-start" aria-hidden="true" />
            上一页
          </Button>
          <span className="self-center px-2 text-sm tabular-nums text-muted-foreground">第 {page} 页</span>
          <Button type="button" variant="outline" onClick={() => onPage(page + 1)} disabled={page >= pages || query.isFetching}>
            下一页
            <ArrowRight data-icon="inline-end" aria-hidden="true" />
          </Button>
        </nav>
      ) : null}
    </>
  )
}

interface GalleryCardProps {
  image: GalleryImage
  layout: GalleryLayout
  showOwner: boolean
  canModify: boolean
  canDelete: boolean
  canSwitchAccess: boolean
  selected: boolean
  disabled: boolean
  onCheckedChange: (checked: boolean) => void
  onDeleted: () => void
  renderOrganization?: GalleryProps["renderOrganization"]
}

function GalleryCard({ image, layout, showOwner, canModify, canDelete, canSwitchAccess, selected, disabled, onCheckedChange, onDeleted, renderOrganization }: GalleryCardProps) {
  const [previewOpen, setPreviewOpen] = useState(false)
  const [failedThumbnail, setFailedThumbnail] = useState(false)
  const thumbnail = safeImageURL(image.thumbnail) || safeImageURL(image.url)
  const row = layout === "list"
  const naturalRatio = layout === "masonry" && image.width > 0 && image.height > 0
    ? Math.max(0.45, Math.min(3, image.width / image.height))
    : undefined

  return (
    <li className={cn("min-w-0", layout === "masonry" && "mb-4 break-inside-avoid")}>
      <Card size="sm" className={cn("gap-0 py-0 transition-shadow hover:shadow-md", row && "flex-row items-center", selected && "ring-2 ring-primary/60")}>
        <Dialog open={previewOpen} onOpenChange={setPreviewOpen}>
          <DialogTrigger render={
            <Button variant="ghost"
              type="button"
              aria-label={`预览 ${image.filename}`}
              style={naturalRatio === undefined ? undefined : { aspectRatio: naturalRatio }}
              className={cn("grid place-items-center overflow-hidden rounded-none bg-muted p-0 hover:bg-muted focus-visible:ring-inset",
                row ? "size-16 shrink-0" : "aspect-[4/3] h-auto w-full")}
            />
          }>
              {thumbnail && !failedThumbnail ? (
                <img className="size-full object-cover" src={thumbnail} alt="" loading="lazy" decoding="async" onError={() => setFailedThumbnail(true)} />
              ) : <ImageIcon aria-hidden="true" className="size-6 text-muted-foreground" />}
          </DialogTrigger>
          {previewOpen ? <Preview image={image} canModify={canModify && !disabled}
            canSwitchAccess={canSwitchAccess && !disabled} renderOrganization={renderOrganization} /> : null}
        </Dialog>
        <CardContent className="flex min-w-0 flex-1 items-center gap-3 py-3">
          <Checkbox aria-label={`选择 ${image.filename}`} checked={selected} disabled={disabled} onCheckedChange={onCheckedChange} />
          <div className="min-w-0 flex-1">
            <p className="truncate text-sm font-medium" title={image.filename}>{image.filename}</p>
            <p className="mt-1 truncate text-xs text-muted-foreground">
              {formatBytes(image.file_size)}
              {showOwner && image.uploader_name ? " · " + image.uploader_name : ""}
            </p>
          </div>
          {canDelete ? <DeleteImage image={image} disabled={disabled} onDeleted={onDeleted} /> : null}
        </CardContent>
      </Card>
    </li>
  )
}

function Preview({ image, canModify, canSwitchAccess, renderOrganization }: Pick<GalleryCardProps, "image" | "canModify" | "canSwitchAccess" | "renderOrganization">) {
  const [copied, setCopied] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const [failedImage, setFailedImage] = useState(false)
  const url = safeImageURL(image.url)

  async function copy() {
    if (!url) return
    setError(null)
    try {
      await navigator.clipboard.writeText(new URL(url, window.location.origin).href)
      setCopied(true)
    } catch {
      setError(new Error("无法访问剪贴板。请打开原图后复制地址。"))
    }
  }

  return (
    <DialogContent showCloseButton={false} className="max-h-[94dvh] max-w-[calc(100%-2rem)] overflow-auto sm:max-w-4xl">
      <DialogHeader className="min-w-0">
        <DialogTitle className="break-all">{image.filename}</DialogTitle>
        <DialogDescription>
          {image.width > 0 && image.height > 0 ? `${image.width} × ${image.height} · ` : ""}
          {formatBytes(image.file_size)}
        </DialogDescription>
      </DialogHeader>
      {url && !failedImage ? (
        <img className="mx-auto max-h-[64dvh] max-w-full rounded-lg object-contain" src={url} alt={image.filename} onError={() => setFailedImage(true)} />
      ) : <ErrorNotice error={new Error("无法加载原图。")} />}
      {error ? <ErrorNotice error={error} /> : null}
      {canSwitchAccess ? <AccessSource image={image} /> : null}
      {canModify ? renderOrganization?.(image) : null}
      <DialogFooter>
        <DialogClose render={<Button variant="ghost" type="button" />}>关闭</DialogClose>
        {url ? (
          <>
            <Button variant="outline" nativeButton={false} render={<a href={url} target="_blank" rel="noopener noreferrer" />}>
                <ExternalLink data-icon="inline-start" aria-hidden="true" />
                打开原图
            </Button>
            <Button type="button" onClick={() => void copy()}>
              <Copy data-icon="inline-start" aria-hidden="true" />
              {copied ? "已复制" : "复制链接"}
            </Button>
          </>
        ) : null}
      </DialogFooter>
    </DialogContent>
  )
}

function AccessSource({ image }: { image: GalleryImage }) {
  const client = useQueryClient()
  const inputID = useId()
  const sources = image.storage_statuses?.filter((source) => source.status === "success" && !source.bucket_disabled) ?? []
  const current = sources.find((source) => source.bucket_id === (image.access_bucket_id || image.bucket_id))
  const setSource = useMutation({
    mutationFn: (id: number) => api(`/images/${image.id}/access-source`, { ...json({ bucket_id: id }), method: "PUT" }),
    onSuccess: () => client.invalidateQueries({ queryKey: ["gallery"] }),
  })
  if (!sources.some((source) => source.bucket_id !== current?.bucket_id)) return null

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const id = Number(new FormData(event.currentTarget).get("bucket"))
    if (id > 0 && id !== current?.bucket_id) setSource.mutate(id)
  }

  return (
    <form key={current?.bucket_id} onSubmit={submit} className="flex flex-wrap items-center gap-2">
      <FieldLabel htmlFor={inputID}>图片访问源</FieldLabel>
      <SelectField
        id={inputID}
        name="bucket"
        defaultValue={current?.bucket_id ?? sources[0]?.bucket_id}
        items={sources.map(({ bucket_id, bucket_name }) => ({ value: bucket_id, label: bucket_name }))}
        size="sm"
      />
      <Button variant="outline" size="sm" type="submit" disabled={setSource.isPending}>切换访问源</Button>
      {setSource.isSuccess ? <span role="status" className="text-sm">访问源已切换。</span> : null}
      {setSource.isError ? <ErrorNotice error={setSource.error} /> : null}
    </form>
  )
}

function DeleteImage({ image, disabled, onDeleted }: Pick<GalleryCardProps, "image" | "disabled" | "onDeleted">) {
  const [open, setOpen] = useState(false)
  const queryClient = useQueryClient()
  const deletion = useMutation({
    mutationFn: () => api(`/images/${image.id}`, { method: "DELETE" }),
    onSuccess: () => {
      setOpen(false)
      onDeleted()
      return refreshAfterDeletion(queryClient)
    },
  })

  return (
    <AlertDialog open={open} onOpenChange={(value) => {
      if (!deletion.isPending) {
        if (value) deletion.reset()
        setOpen(value)
      }
    }}>
      <AlertDialogTrigger render={<Button variant="ghost" size="icon-sm" />} disabled={disabled} aria-label={`删除 ${image.filename}`} title="删除图片">
        <Trash2 aria-hidden="true" />
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>删除图片</AlertDialogTitle>
          <AlertDialogDescription className="break-all">删除后，{image.filename} 的共享链接将失效。</AlertDialogDescription>
        </AlertDialogHeader>
        {deletion.isError ? <ErrorNotice error={deletion.error} /> : null}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={deletion.isPending}>取消</AlertDialogCancel>
          <Button variant="destructive" type="button" disabled={disabled || deletion.isPending} onClick={() => deletion.mutate()}>
            {deletion.isPending ? <Spinner data-icon="inline-start" aria-hidden="true" /> : null}
            确认删除
          </Button>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
