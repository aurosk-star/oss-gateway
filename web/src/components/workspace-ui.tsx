import { CircleAlert, ImageIcon } from "lucide-react"
import { useQuery } from "@tanstack/react-query"
import type { ReactNode } from "react"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { defaultSiteTitle, errorMessage, siteBrandQuery } from "@/lib/api"

export function Brand() {
  const site = useQuery(siteBrandQuery).data
  return (
    <span className="inline-flex items-center gap-2.5 font-semibold tracking-[-.035em] text-foreground">
      <span className="grid size-9 place-items-center rounded-[.8rem] bg-primary text-primary-foreground">
        <ImageIcon className="size-4.5" aria-hidden="true" />
      </span>
      {site?.seo_title?.trim() || defaultSiteTitle}
    </span>
  )
}

export function Loading({ children }: { children: ReactNode }) {
  return (
    <div role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
      <Spinner className="size-4" aria-hidden="true" />
      {children}
    </div>
  )
}

export function ErrorNotice({ error, retry }: { error: unknown; retry?: () => void }) {
  return (
    <Alert variant="destructive">
      <CircleAlert aria-hidden="true" />
      <AlertDescription className="flex flex-wrap items-center gap-3">
        {errorMessage(error)}
        {retry ? <Button type="button" variant="outline" onClick={retry}>重试</Button> : null}
      </AlertDescription>
    </Alert>
  )
}

const sizes = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 1 })

export function formatBytes(bytes: number) {
  if (bytes >= 1024 * 1024) return `${sizes.format(bytes / (1024 * 1024))} MB`
  if (bytes >= 1024) return `${sizes.format(bytes / 1024)} KB`
  return `${bytes} B`
}
