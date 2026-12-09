import { defaultSiteTitle } from "@/lib/api"
import { createFileRoute } from "@tanstack/react-router"
import { Login } from "@/features/login"

interface LoginSearch {
  next?: "gallery" | "files"
  registered?: boolean
  external_login?: "error" | "success"
}

export const Route = createFileRoute("/login")({
  validateSearch: (search: Record<string, unknown>): LoginSearch => ({
    registered: search.registered === true || undefined,
    next: search.next === "gallery" || search.next === "files" ? search.next : undefined,
    external_login: search.external_login === "error" || search.external_login === "success" ? search.external_login : undefined,
  }),
  head: () => ({ meta: [{ title: `登录 · ${defaultSiteTitle}` }] }),
  component: LoginRoute,
})

function LoginRoute() {
  const { next, external_login, registered } = Route.useSearch()
  return <Login registered={registered} redirectTo={next ? (next === "files" ? "/files" : "/gallery") : "/"} externalError={external_login === "error"} />
}
