import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { createFileRoute, Outlet, useLocation, useNavigate } from "@tanstack/react-router"
import { useEffect } from "react"
import { LogOut } from "lucide-react"
import { AdminSidebar } from "@/components/admin-sidebar"
import { ThemePicker } from "@/components/theme-picker"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Avatar, AvatarFallback } from "@/components/ui/avatar"
import { Button } from "@/components/ui/button"
import { Separator } from "@/components/ui/separator"
import { SidebarInset, SidebarProvider, SidebarTrigger } from "@/components/ui/sidebar"
import { TooltipProvider } from "@/components/ui/tooltip"
import { ErrorNotice, Loading } from "@/components/workspace-ui"
import { api, loginSettingsQuery, sessionQuery } from "@/lib/api"

export const Route = createFileRoute("/_workspace")({ component: Workspace })

const workspaceTitles: Record<string, string> = {
  "/": "上传",
  "/dashboard": "仪表盘",
  "/gallery": "图库",
  "/files": "文件库",
  "/users": "用户管理",
  "/storage": "存储管理",
  "/settings": "站点设置",
  "/account": "我的账户",
}

function Workspace() {
  const queryClient = useQueryClient()
  const session = useQuery(sessionQuery)
  const loginSettings = useQuery(loginSettingsQuery)
  const navigate = useNavigate()
  const pathname = useLocation({ select: (location) => location.pathname })
  const next = pathname === "/files" ? "files" : pathname === "/gallery" ? "gallery" : undefined
  const needsLogin = session.isSuccess && !session.data
  useEffect(() => {
    if (needsLogin) void navigate({ to: "/login", search: { next }, replace: true })
  }, [navigate, needsLogin, next])
  const logout = useMutation({
    mutationFn: () => api("/logout", { method: "POST" }),
    onSuccess: async () => {
      await queryClient.cancelQueries()
      queryClient.setQueryData(sessionQuery.queryKey, null)
      queryClient.removeQueries({ predicate: (query) => query.queryKey[0] !== "session" })
    },
  })

  if (session.isPending) return <main className="mx-auto max-w-6xl p-8"><Loading>正在检查会话</Loading></main>
  if (session.isError) {
    return <main className="mx-auto max-w-6xl p-8"><ErrorNotice error={session.error} retry={() => void session.refetch()} /></main>
  }
  if (!session.data) return null

  const { username, role, isSuperAdmin } = session.data
  const roleName = isSuperAdmin ? "超级管理员" : role === 1 ? "管理员" : role === 2 ? "游客" : "普通用户"

  return (
    <TooltipProvider>
      <SidebarProvider>
        <a href="#workspace-content" className="sr-only focus:not-sr-only focus:fixed focus:top-3 focus:left-3 focus:z-50 focus:rounded-md focus:bg-card focus:p-3">跳到主要内容</a>
        <AdminSidebar user={session.data} />
        <SidebarInset className="min-w-0 bg-muted/35">
          <header className="sticky top-0 z-10 flex h-15 items-center justify-between gap-3 border-b bg-background/95 px-4 sm:px-6 lg:px-10">
            <div className="flex min-w-0 items-center gap-3">
              <SidebarTrigger />
              <Separator orientation="vertical" className="data-vertical:h-4" />
              <span className="truncate text-sm text-muted-foreground">{workspaceTitles[pathname] ?? "工作区"}</span>
            </div>
            <div className="flex shrink-0 items-center gap-2.5">
              <ThemePicker />
              <Avatar size="sm" aria-hidden="true">
                <AvatarFallback>{Array.from(username)[0]?.toUpperCase()}</AvatarFallback>
              </Avatar>
              <div className="hidden max-w-40 sm:block">
                <p className="truncate text-sm font-medium leading-tight" title={username}>{username}</p>
                <p className="text-xs leading-tight text-muted-foreground">{roleName}</p>
              </div>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                onClick={() => logout.mutate()}
                disabled={logout.isPending}
                aria-label="退出登录"
                title="退出登录"
              >
                <LogOut aria-hidden="true" />
              </Button>
            </div>
          </header>
          <div id="workspace-content" tabIndex={-1} className="mx-auto flex w-full max-w-[90rem] flex-col gap-6 p-4 outline-none sm:p-6 lg:px-10 lg:py-8">
            {loginSettings.data?.demo_read_only ? <Alert role="status"><AlertDescription>演示模式 · 仅可浏览与查询</AlertDescription></Alert> : null}
            {logout.isError ? <ErrorNotice error={logout.error} /> : null}
            <Outlet />
          </div>
        </SidebarInset>
      </SidebarProvider>
    </TooltipProvider>
  )
}
