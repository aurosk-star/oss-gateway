import { ArrowUpRight } from "lucide-react"
import { AlertDialog, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@/components/ui/alert-dialog"
import { Badge } from "@/components/ui/badge"
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from "@/components/ui/card"
import { Checkbox } from "@/components/ui/checkbox"
import { SelectField } from "@/components/ui/select"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { useState, type FormEvent } from "react"
import { Button } from "@/components/ui/button"
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { ErrorNotice, Loading } from "@/components/workspace-ui"
import { api, hasPermission, json, sessionQuery, siteBrandQuery } from "@/lib/api"
import { activeSettingsSection, settingsQuery, visibleSettingsSections, type SettingItem, type SettingMetadata, type SettingsPanel, type SettingsSectionId } from "./settings-data"
import { MIMETypeEditor } from "./mime-type-editor"
import { S3Settings } from "./s3-settings"

type SettingValue = boolean | number | string

const booleanOptions = [{ value: "true", label: "启用" }, { value: "false", label: "关闭" }]
const credentialExpiryOptions = [
  { value: "7d", label: "7 天" },
  { value: "30d", label: "30 天" },
  { value: "90d", label: "90 天" },
  { value: "365d", label: "365 天" },
  { value: "permanent", label: "永久有效" },
]

export function Settings({ section }: { section?: SettingsSectionId }) {
  const client = useQueryClient()
  const user = useQuery(sessionQuery).data
  const query = settingsQuery(user)
  const settings = useQuery(query)

  if (!hasPermission(user, "setting:list")) return <ErrorNotice error={new Error("无权查看设置。")} />

  function refresh() {
    return Promise.all([
      client.invalidateQueries({ queryKey: query.queryKey }),
      client.invalidateQueries({ queryKey: ["login-settings"] }),
      client.invalidateQueries({ queryKey: siteBrandQuery.queryKey }),
      client.invalidateQueries({ queryKey: ["upload-policy"] }),
      client.invalidateQueries({ queryKey: ["file-config"] }),
    ])
  }

  const response = settings.data
  const visibleSections = visibleSettingsSections(response?.data, user)
  const activeSection = activeSettingsSection(visibleSections, section)

  return (
    <div className="mx-auto flex w-full max-w-5xl flex-col gap-6">
      <h1 className="text-3xl font-semibold tracking-tight sm:text-4xl">站点设置</h1>
      {settings.isPending ? <Loading>正在获取设置</Loading> : null}
      {settings.isError ? <ErrorNotice error={settings.error} retry={() => void settings.refetch()} /> : null}
      {response && visibleSections.map(({ id, title, panels }) => (
        <section key={id} aria-labelledby={`settings-${id}-heading`} hidden={id !== activeSection}>
          <div className="flex flex-col gap-4">
            <h2 id={`settings-${id}-heading`} className="text-lg font-semibold">{title}</h2>
            {panels.map((panel) => (
              <SectionSettings key={panel.id} {...panel} data={response.data}
                metadata={response.setting_field_metadata} writableFields={response.writable_fields ?? []} onSaved={refresh} />
            ))}
            {id === "api" && user && hasPermission(user, "setting:api") ? (
              <>
                <CredentialControl configured={Boolean(response.data.api_token_configured)} onSaved={refresh} />
                <S3Settings key={user.id} userID={user.id} active={activeSection === "api"} />
                <RandomGraph userID={user.id} />
              </>
            ) : null}
          </div>
        </section>
      ))}
    </div>
  )
}

function SectionSettings({ id, title, description, items, data, metadata, writableFields, onSaved }: SettingsPanel & {
  data: Record<string, unknown>
  metadata?: Record<string, SettingMetadata>
  writableFields: string[]
  onSaved: () => Promise<unknown>
}) {
  const [draft, setDraft] = useState<Record<string, SettingValue>>({})
  const save = useMutation({
    mutationFn: (changes: Record<string, SettingValue>) => api("/settings/update", json({ changes })),
    onSuccess: async () => {
      await onSaved()
      setDraft({})
    },
  })
  const changes = Object.fromEntries(items.flatMap(({ key }) => {
    const next = draft[key]
    if (!writableFields.includes(key) || next === undefined) return []
    const secret = typeof data[key + "_configured"] === "boolean"
    if (secret ? !String(next).trim() : next === data[key]) return []
    return [[key, next]]
  }))
  const hasChanges = Object.keys(changes).length > 0
  const valid = !items.some(({ key, mimeTypes }) => mimeTypes === "image" && writableFields.includes(key) && draft[key] === "")

  function setValue(key: string, value: SettingValue) {
    save.reset()
    setDraft((current) => ({ ...current, [key]: value }))
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (hasChanges && valid && !save.isPending) save.mutate(changes)
  }

  return (
    <form aria-labelledby={`settings-${id}-heading`} onSubmit={submit}>
      <Card className="gap-4">
        <CardHeader>
          <CardTitle><h3 id={`settings-${id}-heading`}>{title}</h3></CardTitle>
          {description ? <CardDescription>{description}</CardDescription> : null}
        </CardHeader>
        {items.length ? (
          <CardContent className="border-t py-0">
            <FieldGroup className="divide-y gap-0">
              {items.map((item) => (
                <SettingEditor key={item.key} item={item} value={data[item.key] as SettingValue}
                  draft={draft[item.key]} secretConfigured={data[item.key + "_configured"] as boolean | undefined}
                  metadata={metadata?.[item.key]} writable={writableFields.includes(item.key)} pending={save.isPending}
                  onChange={(value) => setValue(item.key, value)} />
              ))}
            </FieldGroup>
          </CardContent>
        ) : null}
        {items.some(({ key }) => writableFields.includes(key)) ? (
          <CardFooter className="flex flex-wrap justify-end gap-3 border-t">
            {save.isError ? <div className="w-full"><ErrorNotice error={save.error} /></div> : null}
            {save.isSuccess ? <p role="status" className="text-xs text-muted-foreground">已保存。</p> : null}
            <Button type="submit" disabled={!hasChanges || !valid || save.isPending}>
              {save.isPending ? "保存中" : "保存设置"}
            </Button>
          </CardFooter>
        ) : null}
      </Card>
    </form>
  )
}

function SettingEditor({ item, value, draft, secretConfigured, metadata, writable, pending, onChange }: {
  item: SettingItem
  value: SettingValue
  draft?: SettingValue
  secretConfigured?: boolean
  metadata?: SettingMetadata
  writable: boolean
  pending: boolean
  onChange: (value: SettingValue) => void
}) {
  const isSecret = typeof secretConfigured === "boolean"
  const id = "setting-" + item.key

  if (!writable) {
    const display = isSecret ? (secretConfigured ? "已配置" : "未配置") : typeof value === "boolean" ? (value ? "启用" : "关闭") : value === "" ? "—" : String(value)
    return (
      <dl className="grid gap-2 py-3 text-sm sm:grid-cols-[minmax(0,1fr)_minmax(0,24rem)] sm:items-center">
        <dt className="font-medium">{item.label}</dt>
        <dd className="min-w-0 break-words text-muted-foreground">
          {isSecret || typeof value === "boolean" ? <Badge variant="secondary">{display}</Badge> : display}
        </dd>
      </dl>
    )
  }

  return (
    <Field className="gap-2 py-3 sm:grid sm:grid-cols-[minmax(0,1fr)_minmax(0,24rem)] sm:items-center">
      <FieldLabel htmlFor={id}>{item.label}</FieldLabel>
      {item.mimeTypes ? (
        <MIMETypeEditor key={String(value)} id={id} kind={item.mimeTypes}
          value={String(value)} pending={pending} onChange={onChange} />
      ) : typeof value === "boolean" || item.options ? (
        <SelectField id={id} value={String(draft ?? value)} items={item.options ?? booleanOptions} className="w-full"
          disabled={pending} onValueChange={(next) => { if (next !== null) onChange(typeof value === "boolean" ? next === "true" : next) }} />
      ) : (
        <Input id={id} className="min-w-0" required={typeof value === "number" || Boolean(item.pattern)} disabled={pending}
          type={isSecret ? "password" : typeof value === "number" ? "number" : "text"}
          min={metadata?.min} max={metadata?.max} value={isSecret ? String(draft ?? "") : String(draft ?? value)}
          step={metadata?.type === "number" ? "any" : undefined} pattern={item.pattern} maxLength={item.maxLength}
          placeholder={isSecret && secretConfigured ? "已配置，输入新密钥替换" : item.placeholder}
          autoComplete={isSecret ? "new-password" : undefined}
          onChange={(event) => {
            const next = event.currentTarget.value
            onChange(typeof value === "number" && next !== "" ? event.currentTarget.valueAsNumber : next)
          }}
        />
      )}
    </Field>
  )
}

interface GraphSettings {
  random_graph: { user_ids: number[]; tag_ids: number[] }
  user_ids: { id: number; username: string }[]
  tag_ids: { id: number; name: string }[]
}

function RandomGraph({ userID }: { userID: number }) {
  const client = useQueryClient()
  const key = ["random-graph", userID]
  const graph = useQuery({
    queryKey: key,
    queryFn: ({ signal }) => api<GraphSettings>("/settings/randomGraph", { signal }),
  })
  const save = useMutation({
    mutationFn: (next: { user_ids: number[]; tag_ids: number[] }) => api("/settings/randomGraph", json(next)),
    onSuccess: () => client.invalidateQueries({ queryKey: key }),
  })
  const data = graph.data

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    save.mutate({ user_ids: form.getAll("users").map(Number), tag_ids: form.getAll("tags").map(Number) })
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle><h3>随机图范围</h3></CardTitle>
        <CardDescription>选择公开随机图可使用的图片来源。</CardDescription>
      </CardHeader>
      <CardContent className="space-y-3">
        {graph.isPending ? <Loading>正在读取随机图范围</Loading> : null}
        {graph.isError ? <ErrorNotice error={graph.error} retry={() => void graph.refetch()} /> : null}
        {save.isError ? <ErrorNotice error={save.error} /> : null}
        {save.isSuccess ? <p role="status" className="text-sm">范围已保存。</p> : null}
        {data ? (
          <form className="grid gap-4" onSubmit={submit} key={JSON.stringify(data.random_graph)}>
            <div className="grid gap-4 sm:grid-cols-2">
              <GraphOptions name="users" label="用户" options={data.user_ids.map((user) => ({ id: user.id, name: user.username }))} selected={data.random_graph.user_ids} />
              <GraphOptions name="tags" label="标签" options={[{ id: 0, name: "默认标签（无标签图片）" }, ...data.tag_ids]} selected={data.random_graph.tag_ids} />
            </div>
            <div className="flex flex-wrap items-center gap-3">
              <Button variant="outline" type="submit" disabled={save.isPending}>保存随机图范围</Button>
              <Button variant="ghost" nativeButton={false} render={<a href="/api/images/random" target="_blank" rel="noreferrer" />}>
                打开随机图 API <ArrowUpRight data-icon="inline-end" aria-hidden="true" />
              </Button>
            </div>
          </form>
        ) : null}
      </CardContent>
    </Card>
  )
}

function GraphOptions({ name, label, options, selected }: { name: string; label: string; options: { id: number; name: string }[]; selected: number[] }) {
  return (
    <fieldset className="max-h-52 overflow-auto rounded-md border px-3 pb-3">
      <legend className="px-1 text-sm font-medium">{label}</legend>
      {options.length === 0 ? <p className="text-sm text-muted-foreground">暂无可用选项。</p> : null}
      {options.map(({ id, name: title }) => (
        <Label className="w-fit py-1.5 leading-snug" key={id}>
          <Checkbox name={name} value={String(id)} defaultChecked={selected.includes(id)} />{title}
        </Label>
      ))}
    </fieldset>
  )
}

function CredentialControl({ configured, onSaved }: { configured: boolean; onSaved: () => void }) {
  const [token, setToken] = useState("")
  const [replacementExpiry, setReplacementExpiry] = useState<string | null>(null)
  const update = useMutation({
    mutationFn: ({ expiry, action }: { expiry: string; action: string }) => api<{ api_token?: string }>(
      action === "expiry" ? "/settings/api-credential/expiry" : "/settings/regenerate", json({ expiry }),
    ),
    onSuccess: (result) => {
      if (result.api_token) setToken(result.api_token)
      onSaved()
    },
  })
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const action = (event.nativeEvent as SubmitEvent).submitter
    const value = action instanceof HTMLButtonElement ? action.value : ""
    if (value !== "issue" && value !== "expiry") return
    const expiry = String(new FormData(event.currentTarget).get("expiry") ?? "")
    if (value === "issue" && configured) {
      setReplacementExpiry(expiry)
      return
    }
    update.mutate({ expiry, action: value })
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle><h3>API 凭据</h3></CardTitle>
        <CardDescription>签发用于程序访问的凭据，或更新现有凭据的有效期。</CardDescription>
      </CardHeader>
      <CardContent className="space-y-3">
        {token ? (
          <Field className="mt-3">
            <FieldLabel htmlFor="issued-token">新凭据，仅显示一次</FieldLabel>
            <Input id="issued-token" value={token} readOnly onFocus={(event) => event.currentTarget.select()} />
            <Button variant="ghost" className="self-start" onClick={() => setToken("")}>隐藏凭据</Button>
          </Field>
        ) : null}
        {update.isError ? <ErrorNotice error={update.error} /> : null}
        {update.isSuccess && !token ? <p role="status" className="text-sm">凭据设置已更新。</p> : null}
        <form className="mt-4 flex flex-wrap items-end gap-2" onSubmit={submit}>
          <Field className="w-48">
            <FieldLabel htmlFor="credential-expiry">有效期</FieldLabel>
            <SelectField id="credential-expiry" name="expiry" items={credentialExpiryOptions}
              defaultValue="30d" className="w-full" required disabled={update.isPending} />
          </Field>
          <Button type="submit" value="issue" disabled={update.isPending}>签发新凭据</Button>
          {configured ? <Button type="submit" variant="outline" value="expiry" disabled={update.isPending}>仅更新有效期</Button> : null}
        </form>
        <AlertDialog open={replacementExpiry !== null} onOpenChange={(open) => { if (!open) setReplacementExpiry(null) }}>
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>签发新凭据</AlertDialogTitle>
              <AlertDialogDescription>签发新凭据后，旧凭据将失效。使用旧凭据的应用需要更新配置。</AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel>取消</AlertDialogCancel>
              <Button type="button" onClick={() => {
                if (replacementExpiry === null) return
                update.mutate({ expiry: replacementExpiry, action: "issue" })
                setReplacementExpiry(null)
              }}>确认签发</Button>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      </CardContent>
    </Card>
  )
}
