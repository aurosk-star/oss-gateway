import { defaultSiteTitle } from "@/lib/api"
import { createFileRoute } from "@tanstack/react-router"
import { Account } from "@/features/account"

export const Route = createFileRoute("/_workspace/account")({
  head: () => ({ meta: [{ title: `我的账户 · ${defaultSiteTitle}` }] }),
  component: Account,
})
