import { defaultSiteTitle } from "@/lib/api"
import { createFileRoute } from "@tanstack/react-router"
import { StorageManagement } from "@/features/storage-management"

export const Route = createFileRoute("/_workspace/storage")({
  head: () => ({ meta: [{ title: `存储管理 · ${defaultSiteTitle}` }] }),
  component: StorageManagement,
})
