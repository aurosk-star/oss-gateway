import { defaultSiteTitle } from "@/lib/api"
import { createFileRoute } from "@tanstack/react-router"
import { Settings } from "@/features/settings"
import { parseSettingsSection, type SettingsSectionId } from "@/features/settings-data"

export const Route = createFileRoute("/_workspace/settings")({
  validateSearch: (search): { section?: SettingsSectionId } => ({ section: parseSettingsSection(search.section) }),
  head: () => ({ meta: [{ title: `站点设置 · ${defaultSiteTitle}` }] }),
  component: SettingsRoute,
})

function SettingsRoute() {
  const { section } = Route.useSearch()
  return <Settings section={section} />
}
