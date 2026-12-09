import { defaultSiteTitle } from "@/lib/api"
import { createFileRoute } from "@tanstack/react-router"
import { Dashboard } from "@/features/dashboard"

export const Route = createFileRoute("/_workspace/dashboard")({
  head: () => ({ meta: [{ title: `仪表盘 · ${defaultSiteTitle}` }] }),
  component: Dashboard,
})
