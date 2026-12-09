import { defaultSiteTitle } from "@/lib/api"
import { createFileRoute } from "@tanstack/react-router"
import { FileLibrary } from "@/features/file-library"

export const Route = createFileRoute("/_workspace/files")({
  head: () => ({ meta: [{ title: `文件库 · ${defaultSiteTitle}` }] }),
  component: FileLibrary,
})
