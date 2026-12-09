import { useQuery } from "@tanstack/react-query"
import { Link, useLocation, useSearch } from "@tanstack/react-router"
import { ChartNoAxesCombined, ChevronRight, Database, Files, FolderOpen, ImageIcon, Settings, UploadCloud, UserRound, UsersRound } from "lucide-react"
import { useState, type ReactNode } from "react"
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar"
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible"
import {
  Sidebar,
  SidebarContent,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarMenuSub,
  SidebarMenuSubButton,
  SidebarMenuSubItem,
  useSidebar,
} from "@/components/ui/sidebar"
import { activeSettingsSection, settingsQuery, visibleSettingsSections } from "@/features/settings-data"
import { defaultSiteTitle, hasPermission, siteBrandQuery, type User } from "@/lib/api"

const workspaceLinks = [
  { to: "/dashboard", label: "仪表盘", icon: ChartNoAxesCombined },
  { to: "/", label: "上传", icon: UploadCloud },
  { to: "/gallery", label: "图库", icon: FolderOpen },
  { to: "/files", label: "文件", icon: Files },
] as const

const managementLinks = [
  { to: "/users", label: "用户", icon: UsersRound, allowed: (user: User) => user.role === 1 },
  { to: "/storage", label: "存储", icon: Database, allowed: (user: User) => user.role === 1 || ["storage:create", "storage:update", "storage:delete"].some((permission) => hasPermission(user, permission)) },
] as const

const accountLink = { to: "/account", label: "账户", icon: UserRound } as const

type NavigationItem = typeof workspaceLinks[number] | typeof managementLinks[number] | typeof accountLink

export function AdminSidebar({ user }: { user: User }) {
  const { setOpenMobile } = useSidebar()
  const site = useQuery(siteBrandQuery).data
  const siteTitle = site?.seo_title?.trim() || defaultSiteTitle
  const icon = site?.seo_icon?.trim()
  const siteIcon = icon && /^(https?:\/\/|\/(?![\\/]))/i.test(icon) ? icon : undefined
  const adminLinks = managementLinks.filter((item) => item.allowed(user))
  const canReadSettings = hasPermission(user, "setting:list")

  return (
    <Sidebar collapsible="icon" className="border-sidebar-border">
      <SidebarHeader className="flex h-17 justify-center px-3 group-data-[collapsible=icon]:px-2">
        <SidebarMenu>
          <SidebarMenuItem>
            <SidebarMenuButton size="lg" tooltip={siteTitle} render={<Link to="/" aria-label={siteTitle + " 首页"} onClick={() => setOpenMobile(false)} />}>
              <Avatar key={siteIcon} aria-hidden="true">
                {siteIcon ? <AvatarImage src={siteIcon} alt="" referrerPolicy="no-referrer" /> : null}
                <AvatarFallback className="bg-primary text-primary-foreground"><ImageIcon /></AvatarFallback>
              </Avatar>
              <span className="truncate font-semibold tracking-tight group-data-[collapsible=icon]:sr-only">{siteTitle}</span>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarHeader>
      <SidebarContent>
        <nav aria-label="主导航">
          <NavigationGroup label="工作区" items={workspaceLinks.filter(({ to }) => to !== "/files" || user.role !== 2)} />
          {adminLinks.length || canReadSettings ? (
            <NavigationGroup label="管理" items={adminLinks}>
              {canReadSettings ? <SettingsNavigation user={user} /> : null}
            </NavigationGroup>
          ) : null}
          {user.role !== 2 ? <NavigationGroup label="个人" items={[accountLink]} /> : null}
        </nav>
      </SidebarContent>
    </Sidebar>
  )
}

function NavigationGroup({ label, items, children }: { label: string; items: readonly NavigationItem[]; children?: ReactNode }) {
  const { setOpenMobile } = useSidebar()
  const pathname = useLocation({ select: (location) => location.pathname })

  return (
    <SidebarGroup className="px-3 group-data-[collapsible=icon]:px-2">
      <SidebarGroupLabel className="group-data-[collapsible=icon]:pointer-events-none">{label}</SidebarGroupLabel>
      <SidebarGroupContent>
        <SidebarMenu>
          {items.map(({ to, label, icon: Icon }) => (
            <SidebarMenuItem key={to}>
              <SidebarMenuButton className="h-9" tooltip={label} isActive={pathname === to}
                render={<Link to={to} activeOptions={{ exact: true, includeSearch: false }} onClick={() => setOpenMobile(false)} />}
              >
                <Icon aria-hidden="true" />
                <span>{label}</span>
              </SidebarMenuButton>
            </SidebarMenuItem>
          ))}
          {children}
        </SidebarMenu>
      </SidebarGroupContent>
    </SidebarGroup>
  )
}

function SettingsNavigation({ user }: { user: User }) {
  const { isMobile, open: sidebarOpen, setOpen, setOpenMobile } = useSidebar()
  const search = useSearch({ from: "/_workspace/settings", shouldThrow: false })
  const isSettings = search !== undefined
  const [expanded, setExpanded] = useState<boolean>()
  const open = expanded ?? isSettings
  const settings = useQuery(settingsQuery(user, open))
  const sections = visibleSettingsSections(settings.data?.data, user)
  const activeSection = isSettings ? activeSettingsSection(sections, search.section) : undefined

  return (
    <Collapsible
      render={<SidebarMenuItem />}
      open={open}
      onOpenChange={(next) => {
        if (!isMobile && !sidebarOpen) {
          setOpen(true)
          setExpanded(true)
        } else {
          setExpanded(next)
        }
      }}
    >
      <CollapsibleTrigger render={<SidebarMenuButton className="group/settings h-9" tooltip="设置" isActive={isSettings} />}>
        <Settings aria-hidden="true" />
        <span className="flex-1">设置</span>
        <ChevronRight aria-hidden="true" className="transition-transform group-aria-expanded/settings:rotate-90 group-data-[collapsible=icon]:hidden" />
      </CollapsibleTrigger>
      <CollapsibleContent>
        <SidebarMenuSub aria-label="站点设置分类">
          {settings.isPending ? <SidebarMenuSubItem className="px-3 py-1.5 text-sm text-muted-foreground">正在读取分类</SidebarMenuSubItem> : null}
          {settings.isError || (settings.isSuccess && sections.length === 0) ? (
            <SidebarMenuSubItem>
              <SidebarMenuSubButton render={<Link to="/settings" onClick={() => setOpenMobile(false)} />}>站点设置</SidebarMenuSubButton>
            </SidebarMenuSubItem>
          ) : null}
          {sections.map(({ id, title }) => (
            <SidebarMenuSubItem key={id}>
              <SidebarMenuSubButton
                className="h-8 data-active:font-medium"
                isActive={activeSection === id}
                render={
                  <Link
                    to="/settings"
                    search={{ section: id }}
                    aria-current={activeSection === id ? "page" : undefined}
                    activeOptions={{ exact: true }}
                    onClick={() => setOpenMobile(false)}
                  />
                }
              >
                <span>{title}</span>
              </SidebarMenuSubButton>
            </SidebarMenuSubItem>
          ))}
        </SidebarMenuSub>
      </CollapsibleContent>
    </Collapsible>
  )
}
