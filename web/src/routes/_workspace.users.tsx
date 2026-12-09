import { defaultSiteTitle } from "@/lib/api"
import { createFileRoute } from "@tanstack/react-router"
import { ManagedUsers } from "@/features/managed-users"

export const Route = createFileRoute("/_workspace/users")({
  head: () => ({ meta: [{ title: `用户管理 · ${defaultSiteTitle}` }] }),
  component: ManagedUsers,
})
