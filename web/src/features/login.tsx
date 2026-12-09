import { useQuery, useQueryClient } from "@tanstack/react-query"
import { Link, useNavigate } from "@tanstack/react-router"
import { ArrowRight } from "lucide-react"
import { useEffect, useState, type FormEvent } from "react"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardHeader } from "@/components/ui/card"
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { Brand, ErrorNotice, Loading } from "@/components/workspace-ui"
import { api, ApiError, json, loginSettingsQuery, sessionQuery, type User } from "@/lib/api"
import { Verification } from "./verification"

interface LoginProps {
  redirectTo: "/" | "/gallery" | "/files"
  externalError: boolean
  registering?: boolean
  registered?: boolean
}

export function Login({ redirectTo, externalError, registering = false, registered = false }: LoginProps) {
  const session = useQuery(sessionQuery)
  const settings = useQuery(loginSettingsQuery)
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const [token, setToken] = useState("")
  const [fallback, setFallback] = useState(false)
  const [verificationAttempt, setVerificationAttempt] = useState(0)
  const [error, setError] = useState<unknown>(externalError ? new Error("外部登录失败，请重试。") : null)
  const [pending, setPending] = useState(false)
  const config = settings.data
  const method = fallback ? "cappow" : config?.verify_method ?? "none"

  const signedIn = !!session.data
  useEffect(() => {
    if (signedIn) void navigate({ to: redirectTo, replace: true })
  }, [navigate, redirectTo, signedIn])

  if (signedIn) return null

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!config || pending || (method !== "none" && !token)) return
    const form = new FormData(event.currentTarget)
    const button = (event.nativeEvent as SubmitEvent).submitter
    const action = button instanceof HTMLButtonElement ? button.value : ""
    const guest = action === "guest"
    const credentials = guest
      ? { action: "guest" }
      : { username: String(form.get("username") ?? "").trim(), password: String(form.get("password") ?? "") }
    const verification = method === "cappow" ? { capToken: token } : method === "turnstile" ? { turnstileToken: token } : {}

    setError(null)
    setPending(true)
    try {
      if (registering) {
        await api("/register", json({ ...credentials, ...verification }))
        void navigate({ to: "/login", search: { registered: true }, replace: true })
        return
      }
      const result = await api<{ user: User }>("/login", json({ ...credentials, ...verification }))
      await queryClient.cancelQueries({ queryKey: sessionQuery.queryKey })
      queryClient.removeQueries({ predicate: (query) => query.queryKey[0] !== "session" && query.queryKey[0] !== "login-settings" })
      queryClient.setQueryData(sessionQuery.queryKey, result.user)
      void queryClient.invalidateQueries({ queryKey: sessionQuery.queryKey })
    } catch (error) {
      if (error instanceof ApiError && method === "turnstile" && (error.data as { verify_fallback?: string } | null)?.verify_fallback === "cappow") {
        setFallback(true)
        setError(new Error("请完成人机验证后重试。"))
      } else {
        setError(error)
      }
      setToken("")
      setVerificationAttempt((attempt) => attempt + 1)
    } finally {
      setPending(false)
    }
  }

  return (
    <main className="grid min-h-dvh place-items-center bg-background px-5 py-10">
      <Card aria-labelledby="login-title" className="w-full max-w-sm sm:[--card-spacing:--spacing(8)]">
        <CardHeader className="gap-5">
          <Brand />
          <h1 id="login-title" className="text-2xl font-semibold tracking-tight">{registering ? "注册" : "登录"}</h1>
        </CardHeader>
        <CardContent className="flex flex-col gap-5">
          {registered ? <p role="status" className="text-sm">注册成功，请登录。</p> : null}
          {error ? <ErrorNotice error={error} /> : null}
          {settings.isError ? <ErrorNotice error={settings.error} retry={() => void settings.refetch()} /> : null}
          {settings.isPending ? <Loading>正在获取登录设置</Loading> : null}
          {registering && config && !config.start_register ? <ErrorNotice error={new Error("暂未开放注册")} /> : null}
          {config && (!registering || config.start_register) ? (
            <form onSubmit={submit} className="flex flex-col gap-5">
              <FieldGroup className="gap-4">
                <Field>
                  <FieldLabel htmlFor="username">用户名</FieldLabel>
                  <Input className="h-10" id="username" name="username" autoComplete="username" required />
                </Field>
                <Field>
                  <FieldLabel htmlFor="password">密码</FieldLabel>
                  <Input className="h-10" id="password" name="password" type="password" autoComplete={registering ? "new-password" : "current-password"} required />
                </Field>
              </FieldGroup>
              <Verification
                key={verificationAttempt}
                method={method}
                siteKey={config.turnstile_site_key}
                onToken={setToken}
              />
              <Button type="submit" size="lg" disabled={pending || (method !== "none" && !token)}>
                {pending ? <Spinner data-icon="inline-start" aria-hidden="true" /> : null}
                {registering ? "注册" : "登录"}
                <ArrowRight data-icon="inline-end" aria-hidden="true" />
              </Button>
              {!registering && config.tourist ? (
                <Button type="submit" value="guest" formNoValidate variant="outline" size="lg" disabled={pending || (method !== "none" && !token)}>
                  访客登录
                </Button>
              ) : null}
              {!registering && (config.oidc_enabled || config.cas_enabled) ? (
                <div className="flex flex-wrap gap-2">
                  {config.oidc_enabled ? <Button variant="outline" nativeButton={false} render={<a href="/api/auth/oidc/login" />}>{config.oidc_display_name || "OIDC 登录"}</Button> : null}
                  {config.cas_enabled ? <Button variant="outline" nativeButton={false} render={<a href="/api/auth/cas/login" />}>{config.cas_display_name || "CAS 登录"}</Button> : null}
                </div>
              ) : null}
            </form>
          ) : null}
          {registering ? <Link className="text-sm underline" to="/login" search={{}}>返回登录</Link> : null}
          {!registering && config?.start_register ? <Link className="text-sm underline" to="/register">创建账户</Link> : null}
        </CardContent>
      </Card>
    </main>
  )
}
