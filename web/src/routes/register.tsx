import { defaultSiteTitle } from "@/lib/api"
import { createFileRoute } from "@tanstack/react-router"
import { Login } from "@/features/login"

export const Route = createFileRoute("/register")({
  head: () => ({ meta: [{ title: `注册 · ${defaultSiteTitle}` }] }),
  component: () => <Login registering redirectTo="/" externalError={false} />,
})
