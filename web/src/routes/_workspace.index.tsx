import { defaultSiteTitle } from "@/lib/api"
import { createFileRoute } from "@tanstack/react-router"
import { Upload, type UploadMode } from "@/features/upload"

export const Route = createFileRoute("/_workspace/")({
  validateSearch: ({ mode }): { mode?: Exclude<UploadMode, "images"> } => (
    mode === "url" || mode === "direct" || mode === "private" ? { mode } : {}
  ),
  head: () => ({ meta: [{ title: `上传 · ${defaultSiteTitle}` }] }),
  component: UploadRoute,
})

function UploadRoute() {
  const { mode } = Route.useSearch()
  const navigate = Route.useNavigate()
  return <Upload mode={mode ?? "images"} onModeChange={(next) => void navigate({
    search: next === "images" ? {} : { mode: next }, replace: true, resetScroll: false,
  })} />
}
