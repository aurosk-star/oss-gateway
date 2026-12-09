import { Badge } from "@/components/ui/badge"
import { Card } from "@/components/ui/card"
import { Table, TableBody, TableCaption, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { Checkbox } from "@/components/ui/checkbox"
import { SelectField } from "@/components/ui/select"
import { useQuery, useQueryClient } from "@tanstack/react-query"
import { Plus, Search } from "lucide-react"
import { useEffect, useId, useState, type FormEvent } from "react"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Empty, EmptyHeader, EmptyTitle } from "@/components/ui/empty"
import { Field, FieldDescription, FieldGroup, FieldLabel, FieldLegend, FieldSet } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { ErrorNotice, formatBytes, Loading } from "@/components/workspace-ui"
import { ManagementSuccess, managementRoles } from "@/features/management-ui"
import { api, hasPermission, json, sessionQuery, type User } from "@/lib/api"

const memberRole = { value: "3", label: managementRoles[3] }
const adminRole = { value: "1", label: managementRoles[1] }
const roleFilters = [{ value: "", label: "全部" }, adminRole, memberRole]

interface ManagedUser {
  id: number
  username: string
  role: number
  permission: { buckets: number[]; codes: string[] }
  quota_bytes: number | null
  quota?: { quota_bytes: number; unlimited: boolean; used_bytes: number | null; admin_exempt?: boolean }
  access_summary?: { storage_count: number; inherited_bucket_ids: number[]; additional_permission_count: number; all_management_permissions: boolean }
}

interface UsersPage {
  total: number
  list: ManagedUser[]
  can_manage_quota: boolean
  multi_storage_sync: boolean
}

interface UsersAccessPolicy {
  buckets: { id: number; name: string; type: string; disabled: boolean }[]
}

const permissionLabels: Record<string, string> = {
  "user:create": "新增用户",
  "user:delete": "删除用户",
  "user:role:update": "修改角色",
  "user:permission:update": "编辑用户权限",
  "user:password:reset": "重置密码",
  "file:upload": "上传私有文件",
  "setting:list": "查看设置",
  "setting:upload": "上传与存储设置",
  "setting:image": "图片处理设置",
  "setting:security": "安全与登录设置",
  "setting:notification": "通知设置",
  "setting:api": "API 设置",
  "setting:seo": "站点 SEO 设置",
  "tag:create": "新增标签",
  "tag:delete": "删除标签",
  "tag:update": "编辑标签",
  "storage:create": "新增存储",
  "storage:update": "编辑存储",
  "storage:delete": "删除存储",
  "image:delete": "删除图片",
  "image:tag:add": "添加图片标签",
  "image:tag:delete": "删除图片标签",
  "image:access:source": "切换图片存储源",
}

const userActions = {
  create: "新增用户",
  role: "修改角色",
  quota: "设置配额",
  permissions: "编辑权限",
  reset: "重置密码",
  delete: "删除用户",
}
type UserAction = { kind: "create" } | {
  kind: Exclude<keyof typeof userActions, "create">
  user: ManagedUser
}
const pageSize = 20
const maxQuota = 2 ** 50

export function ManagedUsers() {
  const actor = useQuery(sessionQuery).data
  return actor?.role === 1
    ? <UsersManager key={actor.id} actor={actor} />
    : <ErrorNotice error={new Error("当前账户无权访问用户管理。")} />
}

function UsersManager({ actor }: { actor: User }) {
  const queryClient = useQueryClient()
  const [search, setSearch] = useState("")
  const [filter, setFilter] = useState({ username: "", role: "" })
  const [page, setPage] = useState(1)
  const [action, setAction] = useState<UserAction>()
  const [notice, setNotice] = useState("")
  const queryKey = ["managed-users", actor.id, actor.permissions]
  const users = useQuery({
    queryKey: [...queryKey, filter, page],
    queryFn: ({ signal }) => api<UsersPage>("/users?" + new URLSearchParams({
      page: String(page), limit: String(pageSize), username: filter.username, role: filter.role,
    }), { signal }),
  })
  const totalPages = Math.max(1, Math.ceil((users.data?.total ?? 0) / pageSize))
  useEffect(() => {
    if (users.isSuccess && page > totalPages) setPage(totalPages)
  }, [page, totalPages, users.isSuccess])

  const can = (code: string) => hasPermission(actor, code)

  function openAction(next: UserAction) {
    setNotice("")
    setAction(next)
  }

  function searchUsers(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setFilter({ username: search.trim(), role: String(new FormData(event.currentTarget).get("role") ?? "") })
    setPage(1)
  }

  async function finish(message: string) {
    setNotice(message)
    await queryClient.invalidateQueries({ queryKey })
  }

  return (
    <section className="flex flex-col gap-5">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="text-3xl font-semibold tracking-tight sm:text-4xl">用户管理</h1>
        {can("user:create") ? <Button onClick={() => openAction({ kind: "create" })}><Plus data-icon="inline-start" />新增用户</Button> : null}
      </header>
      {notice ? <ManagementSuccess>{notice}</ManagementSuccess> : null}
      <form className="flex flex-wrap items-end gap-3 rounded-xl border bg-card p-4" onSubmit={searchUsers}>
        <Field className="max-w-64">
          <FieldLabel htmlFor="user-search">用户名</FieldLabel>
          <Input id="user-search" type="search" value={search} onChange={(event) => setSearch(event.currentTarget.value)} />
        </Field>
        <Field className="max-w-36">
          <FieldLabel htmlFor="user-role-filter">角色</FieldLabel>
          <SelectField id="user-role-filter" name="role" defaultValue="" items={roleFilters} className="w-full" />
        </Field>
        <Button type="submit" variant="outline"><Search data-icon="inline-start" />搜索用户</Button>
      </form>
      {users.isPending ? <Loading>正在加载用户</Loading> : null}
      {users.isError ? <ErrorNotice error={users.error} retry={() => void users.refetch()} /> : null}
      {users.data && users.data.list.length > 0 ? (
        <Card className="min-w-0 py-0">
          <Table className="w-full min-w-[44rem] text-left text-sm">
            <TableCaption className="sr-only">用户账户、存储和配额</TableCaption>
            <TableHeader className="border-b bg-muted/50 text-muted-foreground">
              <TableRow>{["用户名", "角色", "存储", "已用 / 配额", "操作"].map((label) => <TableHead className="px-4 py-3 font-medium" scope="col" key={label}>{label}</TableHead>)}</TableRow>
            </TableHeader>
            <TableBody className="divide-y">
              {users.data.list.map((user) => {
                const protectedTarget = user.id === 1 || user.id === actor.id
                const canEditBuckets = !!users.data?.multi_storage_sync
                const quota = user.quota
                return (
                  <TableRow key={user.id}>
                    <TableHead className="max-w-48 break-words px-4 py-3 font-medium" scope="row">{user.username}</TableHead>
                    <TableCell className="px-4 py-3"><Badge variant={user.role === 1 ? "secondary" : "outline"}>{user.id === 1 ? "超级管理员" : managementRoles[user.role]}</Badge></TableCell>
                    <TableCell className="px-4 py-3">{user.access_summary?.storage_count ?? 0} 个存储源</TableCell>
                    <TableCell className="px-4 py-3 tabular-nums">
                      {quota?.used_bytes != null ? formatBytes(quota.used_bytes) : "—"} / {quota?.unlimited ? "不限" : quota ? formatBytes(quota.quota_bytes) : "—"}
                    </TableCell>
                    <TableCell className="px-4 py-3">
                      <div className="flex flex-wrap gap-1">
                        {!protectedTarget && can("user:role:update") ? <ActionButton kind="role" user={user} onClick={openAction} /> : null}
                        {user.id !== 1 && users.data?.can_manage_quota && (user.role !== 1 || actor.isSuperAdmin) ? <ActionButton kind="quota" user={user} onClick={openAction} /> : null}
                        {(!protectedTarget || canEditBuckets) && can("user:permission:update") ? <ActionButton kind="permissions" user={user} onClick={openAction} /> : null}
                        {!protectedTarget && can("user:password:reset") && (user.role !== 1 || actor.isSuperAdmin) ? <ActionButton kind="reset" user={user} onClick={openAction} /> : null}
                        {!protectedTarget && can("user:delete") ? <ActionButton kind="delete" user={user} onClick={openAction} /> : null}
                      </div>
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        </Card>
      ) : null}
      {users.data?.list.length === 0 ? <Empty className="border"><EmptyHeader><EmptyTitle>没有匹配的用户</EmptyTitle></EmptyHeader></Empty> : null}
      {users.data && users.data.total > 0 ? (
        <nav className="flex flex-wrap items-center justify-between gap-3 text-sm" aria-label="用户分页">
          <p role="status">共 {users.data.total} 位用户 · 第 {page} / {totalPages} 页</p>
          <div className="flex gap-2">
            <Button variant="outline" disabled={page <= 1} onClick={() => setPage(page - 1)}>上一页</Button>
            <Button variant="outline" disabled={page >= totalPages} onClick={() => setPage(page + 1)}>下一页</Button>
          </div>
        </nav>
      ) : null}
      {action ? <UserActionDialog action={action} actor={actor} multiStorage={!!users.data?.multi_storage_sync} close={() => setAction(undefined)} finish={finish} /> : null}
    </section>
  )
}

function ActionButton({ kind, user, onClick }: { kind: Exclude<UserAction["kind"], "create">; user: ManagedUser; onClick: (next: UserAction) => void }) {
  return (
    <Button variant={kind === "delete" ? "destructive" : "ghost"} size="sm" aria-label={userActions[kind] + " · " + user.username} onClick={() => onClick({ kind, user })}>
      {userActions[kind]}
    </Button>
  )
}

function UserActionDialog({ action, actor, multiStorage, close, finish }: {
  action: UserAction
  actor: User
  multiStorage: boolean
  close: () => void
  finish: (message: string) => Promise<void>
}) {
  const fieldId = useId()
  const [error, setError] = useState<unknown>(null)
  const [pending, setPending] = useState(false)
  const [password, setPassword] = useState("")
  const user = "user" in action ? action.user : null
  const isPermissions = action.kind === "permissions"
  const canEditCodes = !!user && user.id !== 1 && user.id !== actor.id
    && user.permission.codes.every((code) => Object.hasOwn(permissionLabels, code) && (actor.isSuperAdmin || actor.permissions?.includes(code)))
  const choices = Object.entries(permissionLabels).filter(([code]) => actor.isSuperAdmin || actor.permissions?.includes(code))
  const access = useQuery({
    queryKey: ["managed-users-access", actor.id, actor.permissions],
    enabled: isPermissions,
    queryFn: ({ signal }) => api<UsersAccessPolicy>("/admin/access-policy", { signal }),
  })
  const canCreateAdmin = actor.isSuperAdmin || actor.permissions?.includes("user:role:update")

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const data = new FormData(event.currentTarget)
    setPending(true)
    setError(null)
    try {
      if (action.kind === "create") {
        await api("/users/Add", json({ username: data.get("username"), password: data.get("password"), role: Number(data.get("role")) }))
      } else {
        const id = action.user.id
        switch (action.kind) {
          case "role":
            await api("/users/updateRole", json({ id, role: Number(data.get("role")) }))
            break
          case "quota": {
            const value = String(data.get("quota") ?? "").trim()
            if (value && (!/^\d+$/.test(value) || Number(value) > maxQuota)) throw new Error("请输入 0 至 1 PiB 范围内的整数字节数。")
            await api("/users/quota/" + id, json({ quota_bytes: value ? Number(value) : null }))
            break
          }
          case "permissions":
            await api("/users/updatePermission/" + id, json({
              permission: data.getAll("bucket").map(Number),
              ...(canEditCodes ? { codes: data.getAll("code") } : {}),
            }))
            break
          case "reset": {
            const result = await api<{ new_password: string }>("/users/resetPassword/" + id, { method: "POST" })
            setPassword(result.new_password)
            await finish("密码已重置。")
            return
          }
          case "delete":
            await api("/users/" + id, { method: "DELETE" })
            break
        }
      }
      await finish(action.kind === "delete" ? "用户已删除。" : "用户信息已保存。")
      close()
    } catch (failure) {
      setError(failure)
    } finally {
      setPending(false)
    }
  }

  const descriptions: Record<UserAction["kind"], string> = {
    create: "为新用户设置用户名、密码和角色。",
    role: "更改角色会撤销该用户现有会话与 API 凭据。",
    quota: "配额以字节计。留空使用站点默认值，填 0 表示不限。",
    permissions: "角色继承的存储始终按站点策略生效。",
    reset: "重置会撤销该用户现有会话与 API 凭据。",
    delete: "将删除此账户，并撤销该用户的登录会话与 API 凭据。",
  }

  return (
    <Dialog open onOpenChange={(open) => { if (!open && !pending) close() }}>
      <DialogContent showCloseButton={false} className="max-h-[85dvh] overflow-y-auto sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{userActions[action.kind]}{user ? " · " + user.username : ""}</DialogTitle>
          <DialogDescription>{descriptions[action.kind]}</DialogDescription>
        </DialogHeader>
        {password ? (
          <>
            <Field><FieldLabel htmlFor={fieldId + "-generated"}>新密码</FieldLabel><Input id={fieldId + "-generated"} readOnly value={password} onFocus={(event) => event.currentTarget.select()} /></Field>
            <DialogFooter><Button onClick={close}>完成</Button></DialogFooter>
          </>
        ) : (
          <form onSubmit={submit} className="flex flex-col gap-4">
            <FieldGroup>
              {action.kind === "create" ? (
                <>
                  <Field><FieldLabel htmlFor={fieldId + "-name"}>用户名</FieldLabel><Input id={fieldId + "-name"} name="username" required minLength={3} maxLength={50} autoComplete="off" /></Field>
                  <Field><FieldLabel htmlFor={fieldId + "-password"}>密码</FieldLabel><Input id={fieldId + "-password"} name="password" type="password" required minLength={8} maxLength={72} autoComplete="new-password" /></Field>
                </>
              ) : null}
              {action.kind === "create" || action.kind === "role" ? (
                <Field>
                  <FieldLabel htmlFor={fieldId + "-role"}>角色</FieldLabel>
                  <SelectField
                    id={fieldId + "-role"}
                    name="role"
                    defaultValue={user?.role === 1 && actor.isSuperAdmin ? "1" : "3"}
                    items={(action.kind === "create" ? canCreateAdmin : actor.isSuperAdmin) ? [memberRole, adminRole] : [memberRole]}
                    className="w-full"
                  />
                </Field>
              ) : null}
              {action.kind === "quota" ? (
                <Field><FieldLabel htmlFor={fieldId + "-quota"}>配额字节数</FieldLabel><Input id={fieldId + "-quota"} name="quota" inputMode="numeric" defaultValue={user?.quota_bytes ?? ""} /></Field>
              ) : null}
              {isPermissions && access.isPending ? <Loading>正在加载存储源</Loading> : null}
              {isPermissions && access.isError ? <ErrorNotice error={access.error} retry={() => void access.refetch()} /> : null}
              {isPermissions && access.data && user ? (
                <>
                  <FieldSet className="gap-2">
                    <FieldLegend variant="label">额外存储授权</FieldLegend>
                    {access.data.buckets.filter((bucket) => !multiStorage || bucket.type !== "default" || user.permission.buckets.includes(bucket.id)).map((bucket) => (
                      <FieldLabel className="flex items-center gap-2" key={bucket.id}>
                        <Checkbox name="bucket" value={String(bucket.id)} defaultChecked={user.permission.buckets.includes(bucket.id)} />
                        {bucket.name}{bucket.disabled ? "（已停用）" : ""}
                      </FieldLabel>
                    ))}
                    {access.data.buckets.length === 0 ? <FieldDescription>暂无存储源。</FieldDescription> : null}
                  </FieldSet>
                  {canEditCodes ? (
                    <FieldSet className="gap-2">
                      <FieldLegend variant="label">管理权限</FieldLegend>
                      <div className="grid gap-2 sm:grid-cols-2">
                        {choices.map(([code, label]) => (
                          <FieldLabel className="flex items-center gap-2" key={code}>
                            <Checkbox name="code" value={code} defaultChecked={user.permission.codes.includes(code)} />{label}
                          </FieldLabel>
                        ))}
                      </div>
                    </FieldSet>
                  ) : <FieldDescription>此账户的管理权限只能由有权授予这些权限的管理员修改。</FieldDescription>}
                </>
              ) : null}
            </FieldGroup>
            {error ? <ErrorNotice error={error} /> : null}
            <DialogFooter>
              <Button type="button" variant="outline" onClick={close} disabled={pending}>取消</Button>
              <Button type="submit" variant={action.kind === "delete" ? "destructive" : "default"} disabled={pending || (isPermissions && !access.data)}>
                {pending ? "正在处理" : action.kind === "delete" ? "确认删除" : action.kind === "reset" ? "确认重置" : "保存"}
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  )
}
