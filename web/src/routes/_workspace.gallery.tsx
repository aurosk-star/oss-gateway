import { defaultSiteTitle } from "@/lib/api"
import { createFileRoute } from "@tanstack/react-router"
import { useQuery } from "@tanstack/react-query"
import { useState } from "react"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Gallery, type GalleryLayout } from "@/features/gallery"
import { GalleryOrganizationTools, OrganizeImages, useGalleryOrganization } from "@/features/gallery-organization"
import { sessionQuery } from "@/lib/api"

interface GallerySearch {
  page?: number
  search?: string
  folder?: number
  tag?: number
  scope?: "all"
  view?: GalleryLayout
}

function filterId(value: unknown) {
  return typeof value === "number" && Number.isInteger(value) && value >= 0 && value <= 2147483647 ? value : undefined
}

export const Route = createFileRoute("/_workspace/gallery")({
  validateSearch: (query): GallerySearch => {
    const page = typeof query.page === "number" && Number.isSafeInteger(query.page) && query.page > 1
      ? query.page
      : undefined
    const search = typeof query.search === "string" ? query.search.trim().slice(0, 200) : undefined
    const scope = query.scope === "all" ? "all" : undefined
    const view = query.view === "list" || query.view === "grid" || query.view === "masonry" ? query.view : undefined
    return { page, search: search || undefined, folder: filterId(query.folder), tag: filterId(query.tag), scope, view }
  },
  head: () => ({ meta: [{ title: `图库 · ${defaultSiteTitle}` }] }),
  component: GalleryRoute,
})

function GalleryRoute() {
  const { page, search, folder, tag, scope, view } = Route.useSearch()
  const navigate = Route.useNavigate()
  const [notice, setNotice] = useState("")
  const organization = useGalleryOrganization()
  const canViewAll = useQuery(sessionQuery).data?.role === 1
  const managed = canViewAll && scope === "all"
  const activeFolder = !managed && organization.canUseFolders ? folder : undefined

  return (
    <Gallery
      page={page ?? 1}
      search={search ?? ""}
      folder={activeFolder}
      tag={tag}
      managed={managed}
      canViewAll={canViewAll}
      layout={view ?? "grid"}
      onScope={(scope) => {
        setNotice("")
        void navigate({ search: { search, tag, scope, view } })
      }}
      onLayout={(view) => void navigate({ search: (previous) => ({ ...previous, view }), replace: true, resetScroll: false })}
      tools={
        <>
          {notice ? <Alert role="status"><AlertDescription>{notice}</AlertDescription></Alert> : null}
          <GalleryOrganizationTools organization={managed ? { ...organization, canUseFolders: false } : organization} filter={{ folder: activeFolder, tag }}
            onFilter={(filter) => {
              setNotice("")
              void navigate({ search: { search, scope, view, ...filter } })
            }} />
        </>
      }
      renderOrganization={managed ? undefined : (image) => <OrganizeImages organization={organization} ids={[image.id]} image={image} onSaved={setNotice} />}
      renderBatchOrganization={managed ? undefined : (ids) => <OrganizeImages organization={organization} ids={ids} onSaved={setNotice} />}
      onSearch={(search) => void navigate({ search: { search, folder: activeFolder, tag, scope, view } })}
      onPage={(page) => void navigate({ search: (previous) => ({ ...previous, page }) })}
    />
  )
}
