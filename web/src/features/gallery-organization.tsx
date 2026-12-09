import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { FolderCog, Pencil, Plus, Tags, Trash2 } from "lucide-react"
import { useId, useState, type FormEvent } from "react"
import { AlertDialog, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@/components/ui/alert-dialog"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog"
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { SelectField } from "@/components/ui/select"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { Textarea } from "@/components/ui/textarea"
import { ErrorNotice, Loading } from "@/components/workspace-ui"
import { api, hasPermission, json, loginSettingsQuery, sessionQuery, type GalleryImage } from "@/lib/api"

interface Filter {
  folder?: number
  tag?: number
}

interface Collection {
  id: number
  name: string
}

interface Folder extends Collection {
  description: string
  image_count: number
  deleting: boolean
}

type CollectionKind = "folders" | "tags"
type Action = { type: "create" } | { type: "edit" | "delete"; item: Collection }

const unfiled = { value: 0, label: "未归档" }
const noTag = { value: 0, label: "无标签" }

export function useGalleryOrganization() {
  const user = useQuery(sessionQuery).data
  const settings = useQuery(loginSettingsQuery)
  const canUseFolders = user?.role === 1 || user?.role === 3
  const canManage = Boolean(user && user.id > 0 && user.role !== 2)
  const queryKey = ["gallery-organization", user?.id]
  const folders = useQuery({
    queryKey: [...queryKey, "folders"], enabled: canUseFolders,
    queryFn: ({ signal }) => api<{ folders: Folder[] }>("/folders", { signal }),
  })
  const tags = useQuery({
    queryKey: [...queryKey, "tags"], enabled: Boolean(user),
    queryFn: ({ signal }) => api<{ total: number; list: Collection[] }>("/tags", { signal }),
  })

  return {
    canUseFolders,
    canWrite: Boolean(user) && settings.isSuccess && !settings.data.demo_read_only,
    canManageTags: {
      create: canManage && hasPermission(user, "tag:create"),
      edit: canManage && hasPermission(user, "tag:update"),
      delete: canManage && hasPermission(user, "tag:delete"),
    },
    folders,
    tags,
  }
}

type Organization = ReturnType<typeof useGalleryOrganization>

function filterItems(items: Collection[], selected: number | undefined, defaultItem: { value: number; label: string }, unavailable: string) {
  const choices = items.map(({ id, name }) => ({ value: id, label: name }))
  if (selected !== undefined && selected !== 0 && !items.some(({ id }) => id === selected)) {
    choices.push({ value: selected, label: unavailable })
  }
  return [{ value: -1, label: "全部" }, defaultItem, ...choices]
}

export function GalleryOrganizationTools({ organization, filter, onFilter }: {
  organization: Organization
  filter: Filter
  onFilter: (filter: Filter) => void
}) {
  const { canUseFolders, canManageTags, canWrite, folders, tags } = organization
  const showManager = canWrite && (canUseFolders || Object.values(canManageTags).some(Boolean))
  const folderRows = folders.data?.folders ?? []
  const tagRows = (tags.data?.list ?? []).filter(({ id }) => id > 0)

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-end gap-3">
        {canUseFolders ? (
          <Field className="w-40 gap-1.5">
            <FieldLabel htmlFor="gallery-folder-filter">文件夹</FieldLabel>
            <SelectField id="gallery-folder-filter" className="w-full" value={filter.folder ?? -1}
              items={filterItems(folderRows, filter.folder, unfiled, "文件夹不可用")}
              onValueChange={(value) => { if (value !== null) onFilter({ ...filter, folder: value < 0 ? undefined : value }) }} />
          </Field>
        ) : null}
        <Field className="w-40 gap-1.5">
          <FieldLabel htmlFor="gallery-tag-filter">标签</FieldLabel>
          <SelectField id="gallery-tag-filter" className="w-full" value={filter.tag ?? -1}
            items={filterItems(tagRows, filter.tag, noTag, "标签不可用")}
            onValueChange={(value) => { if (value !== null) onFilter({ ...filter, tag: value < 0 ? undefined : value }) }} />
        </Field>
        {showManager ? (
          <Dialog>
            <DialogTrigger render={<Button variant="outline" />}><FolderCog data-icon="inline-start" aria-hidden="true" />管理分类</DialogTrigger>
            <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-xl">
              <DialogHeader>
                <DialogTitle>管理分类</DialogTitle>
                <DialogDescription>用文件夹归档图片，用标签跨文件夹筛选。</DialogDescription>
              </DialogHeader>
              <Tabs defaultValue={canUseFolders ? "folders" : "tags"}>
                <TabsList aria-label="分类类型">
                  {canUseFolders ? <TabsTrigger value="folders">文件夹</TabsTrigger> : null}
                  {Object.values(canManageTags).some(Boolean) ? <TabsTrigger value="tags">标签</TabsTrigger> : null}
                </TabsList>
                {canUseFolders ? (
                  <TabsContent value="folders">
                    <CollectionManager kind="folders" items={folderRows} allowed={{ create: true, edit: true, delete: true }}
                      onDeleted={(id) => { if (filter.folder === id) onFilter({ ...filter, folder: undefined }) }} />
                  </TabsContent>
                ) : null}
                {Object.values(canManageTags).some(Boolean) ? (
                  <TabsContent value="tags">
                    <CollectionManager kind="tags" items={tagRows} allowed={canManageTags}
                      onDeleted={(id) => { if (filter.tag === id) onFilter({ ...filter, tag: undefined }) }} />
                  </TabsContent>
                ) : null}
              </Tabs>
            </DialogContent>
          </Dialog>
        ) : null}
      </div>
      {(canUseFolders && folders.isPending) || tags.isPending ? <Loading>正在读取分类</Loading> : null}
      {folders.isError ? <ErrorNotice error={folders.error} retry={() => void folders.refetch()} /> : null}
      {tags.isError ? <ErrorNotice error={tags.error} retry={() => void tags.refetch()} /> : null}
    </div>
  )
}

function CollectionManager({ kind, items, allowed, onDeleted }: {
  kind: CollectionKind
  items: Collection[]
  allowed: Record<Action["type"], boolean>
  onDeleted: (id: number) => void
}) {
  const client = useQueryClient()
  const fieldId = useId()
  const [action, setAction] = useState<Action>()
  const [message, setMessage] = useState("")
  const isFolder = kind === "folders"
  const label = isFolder ? "文件夹" : "标签"
  const current = action?.type === "edit" ? action.item : undefined
  const deletion = action?.type === "delete" ? action.item : undefined
  const mutation = useMutation({
    mutationFn: (change: { method: string; id?: number; values?: Record<string, string> }) =>
      api("/" + kind + (change.id === undefined ? "" : "/" + change.id), {
        ...(change.values ? json(change.values) : {}), method: change.method,
      }),
    onSuccess: async (_, { method, id }) => {
      if (method === "DELETE" && id !== undefined) onDeleted(id)
      await Promise.all([
        client.invalidateQueries({ queryKey: ["gallery-organization"] }),
        client.invalidateQueries({ queryKey: ["gallery"] }),
        client.invalidateQueries({ queryKey: ["upload-policy"] }),
      ])
      setAction(undefined)
      setMessage(method === "DELETE" ? "已删除" : "已保存")
    },
  })

  function start(next?: Action) {
    if (mutation.isPending) return
    mutation.reset()
    setMessage("")
    setAction(next)
  }

  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    const values = { name: String(form.get("name")).trim() }
    if (!values.name) return
    mutation.mutate({
      method: current ? "PUT" : "POST", id: current?.id,
      values: isFolder ? { ...values, description: String(form.get("description") ?? "") } : values,
    })
  }

  return (
    <div className="flex flex-col gap-3 py-2">
      {allowed.create && !action ? (
        <Button variant="outline" className="self-start" onClick={() => start({ type: "create" })}>
          <Plus data-icon="inline-start" aria-hidden="true" />新建{label}
        </Button>
      ) : null}
      {message ? <p role="status" className="text-sm text-muted-foreground">{message}</p> : null}
      {!deletion && mutation.isError ? <ErrorNotice error={mutation.error} /> : null}
      {action?.type === "create" || action?.type === "edit" ? (
        <form key={current?.id ?? "new"} onSubmit={save} className="flex flex-col gap-3 rounded-lg border p-3">
          <FieldGroup className="gap-3">
            <Field>
              <FieldLabel htmlFor={fieldId + "-name"}>{label}名称</FieldLabel>
              <Input id={fieldId + "-name"} name="name" defaultValue={current?.name} maxLength={isFolder ? 64 : 50} disabled={mutation.isPending} required />
            </Field>
            {isFolder ? (
              <Field>
                <FieldLabel htmlFor={fieldId + "-description"}>说明</FieldLabel>
                <Textarea id={fieldId + "-description"} name="description" defaultValue={(current as Folder | undefined)?.description} maxLength={500} disabled={mutation.isPending} />
              </Field>
            ) : null}
          </FieldGroup>
          <div className="flex justify-end gap-2">
            <Button type="button" variant="ghost" onClick={() => start()} disabled={mutation.isPending}>取消</Button>
            <Button type="submit" disabled={mutation.isPending}>保存{label}</Button>
          </div>
        </form>
      ) : null}
      <ul className="divide-y" aria-label={label + "列表"}>
        {items.map((item) => {
          const folder = isFolder ? item as Folder : undefined
          return (
            <li key={item.id} className="flex items-center gap-2 py-2">
              <div className="min-w-0 flex-1">
                <p className="wrap-break-word text-sm font-medium">{item.name}</p>
                {folder ? <p className="wrap-break-word text-xs text-muted-foreground">{folder.image_count} 张图片{folder.description ? " · " + folder.description : ""}</p> : null}
              </div>
              {folder?.deleting ? <Badge variant="outline">删除中</Badge> : null}
              {allowed.edit && !folder?.deleting ? (
                <Button variant="ghost" size="icon-sm" aria-label={"编辑 " + item.name} disabled={mutation.isPending} onClick={() => start({ type: "edit", item })}>
                  <Pencil aria-hidden="true" />
                </Button>
              ) : null}
              {allowed.delete && !folder?.deleting ? (
                <Button variant="ghost" size="icon-sm" aria-label={"删除 " + item.name} disabled={mutation.isPending} onClick={() => start({ type: "delete", item })}>
                  <Trash2 aria-hidden="true" />
                </Button>
              ) : null}
            </li>
          )
        })}
      </ul>
      <AlertDialog open={Boolean(deletion)} onOpenChange={(open) => { if (!open) start() }}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>删除{label}</AlertDialogTitle>
            <AlertDialogDescription>
              {isFolder ? `「${deletion?.name}」里的图片会移到未归档，图片链接继续可用。` : `「${deletion?.name}」会从所有图片移除，图片继续保留。`}
            </AlertDialogDescription>
          </AlertDialogHeader>
          {deletion && mutation.isError ? <ErrorNotice error={mutation.error} /> : null}
          <AlertDialogFooter>
            <AlertDialogCancel disabled={mutation.isPending}>取消</AlertDialogCancel>
            <Button variant="destructive" disabled={!deletion || mutation.isPending}
              onClick={() => { if (deletion) mutation.mutate({ method: "DELETE", id: deletion.id }) }}>确认删除</Button>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}

type ImageChange = { action: "move" | "add" | "remove"; target: number }
const tagActions = [{ value: "add", label: "添加标签" }, { value: "remove", label: "移除标签" }]

export function OrganizeImages({ organization, ids, image, onSaved }: {
  organization: Organization
  ids: number[]
  image?: GalleryImage
  onSaved: (message: string) => void
}) {
  const client = useQueryClient()
  const fieldId = useId()
  const [open, setOpen] = useState(false)
  const [message, setMessage] = useState("")
  const { canUseFolders, canWrite, folders, tags } = organization
  const tagItems = (tags.data?.list ?? []).filter(({ id }) => id > 0).map(({ id, name }) => ({ value: id, label: name }))
  const folderItems = [unfiled, ...(folders.data?.folders ?? []).filter((folder) => !folder.deleting).map(({ id, name }) => ({ value: id, label: name }))]
  const canMove = canUseFolders && folders.isSuccess
  const mutation = useMutation({
    mutationFn: ({ action, target }: ImageChange) => action === "move"
      ? api("/images/folder", { ...json({ image_ids: ids, folder_id: target }), method: "PUT" })
      : api("/images/tags", { ...json({ image_ids: ids, tag_id: target }), method: action === "add" ? "POST" : "DELETE" }),
    onSuccess: async (_, { action }) => {
      const message = action === "move" ? "图片已移动" : "标签已更新"
      setMessage(message)
      onSaved(message)
      await Promise.all([
        client.invalidateQueries({ queryKey: ["gallery-organization"] }),
        client.invalidateQueries({ queryKey: ["gallery"] }),
      ])
    },
  })

  function apply(event: FormEvent<HTMLFormElement>, move = false) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    const action = move ? "move" : form.get("action")
    const target = form.get("target")
    if ((action === "move" || action === "add" || action === "remove") && typeof target === "string" && target !== "") {
      mutation.mutate({ action, target: Number(target) })
    }
  }

  if (!canWrite || (!canMove && !tagItems.length)) return null
  return (
    <Dialog open={open} onOpenChange={(next) => {
      if (mutation.isPending) return
      setMessage("")
      mutation.reset()
      setOpen(next)
    }}>
      <DialogTrigger render={<Button variant="outline" type="button" />}>
        <Tags data-icon="inline-start" aria-hidden="true" />{image ? "整理图片" : "整理所选"}
      </DialogTrigger>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{image ? "整理图片" : "整理所选图片"}</DialogTitle>
          <DialogDescription>{image ? image.filename : `已选 ${ids.length} 张图片`}</DialogDescription>
        </DialogHeader>
        {image?.tags?.length ? (
          <div className="flex flex-wrap gap-1.5">{image.tags.map(({ id, name }) => <Badge key={id} variant="secondary">{name}</Badge>)}</div>
        ) : null}
        {canMove ? (
          <form onSubmit={(event) => apply(event, true)} className="flex flex-wrap items-end gap-2">
            <Field className="min-w-36 flex-1 gap-1.5">
              <FieldLabel htmlFor={fieldId + "-folder"}>目标文件夹</FieldLabel>
              <SelectField id={fieldId + "-folder"} name="target" className="w-full"
                items={folderItems} defaultValue={folderItems.some(({ value }) => value === image?.folder_id) ? image?.folder_id : 0}
                disabled={mutation.isPending} />
            </Field>
            <Button type="submit" disabled={mutation.isPending}>移动图片</Button>
          </form>
        ) : null}
        {tagItems.length ? (
          <form onSubmit={applyTag} className="flex flex-col gap-2">
            <FieldGroup className="grid grid-cols-2 gap-2">
              <Field className="gap-1.5">
                <FieldLabel htmlFor={fieldId + "-action"}>标签操作</FieldLabel>
                <SelectField id={fieldId + "-action"} name="action" className="w-full" defaultValue="add" items={tagActions} disabled={mutation.isPending} />
              </Field>
              <Field className="gap-1.5">
                <FieldLabel htmlFor={fieldId + "-tag"}>目标标签</FieldLabel>
                <SelectField id={fieldId + "-tag"} name="target" className="w-full" items={tagItems}
                  defaultValue={tagItems[0]?.value} disabled={mutation.isPending} />
              </Field>
            </FieldGroup>
            <Button type="submit" className="self-end" disabled={mutation.isPending}>更新标签</Button>
          </form>
        ) : null}
        {mutation.isError ? <ErrorNotice error={mutation.error} /> : null}
        {message ? <p role="status" className="text-sm text-muted-foreground">{message}</p> : null}
        <DialogFooter>
          <DialogClose render={<Button variant="outline" />} disabled={mutation.isPending}>完成</DialogClose>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )

  function applyTag(event: FormEvent<HTMLFormElement>) {
    apply(event)
  }
}
