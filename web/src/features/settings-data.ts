import { queryOptions } from "@tanstack/react-query"
import { apiResponse, hasPermission, type User } from "@/lib/api"

export interface SettingMetadata {
  type?: string
  min: number
  max?: number
}
interface SettingsMetadata {
  setting_permissions: string[]
  writable_fields: string[]
  setting_field_metadata: Record<string, SettingMetadata>
}
export interface SettingItem {
  key: string
  label: string
  options?: readonly { value: string; label: string }[]
  mimeTypes?: "image" | "file"
  pattern?: string
  placeholder?: string
  maxLength?: number
}

export interface SettingsPanel {
  id: string
  title: string
  description?: string
  items: readonly SettingItem[]
}

const sections = [
  { id: "upload", title: "上传与图片", panels: [
    { id: "upload-storage", title: "存储", items: [
      { key: "default_storage", label: "默认存储源 ID" }, { key: "guest_storage", label: "游客存储源 ID" },
      { key: "multi_storage_sync", label: "多存储同步" }, { key: "encrypted_storage", label: "加密存储" },
      { key: "default_path", label: "存储路径模板" },
    ] },
    { id: "upload-processing", title: "图片处理", items: [
      { key: "save_webp", label: "转换为 WebP" }, { key: "thumbnail", label: "生成缩略图" },
      { key: "compress_image", label: "压缩图片" },
    ] },
    { id: "upload-watermark", title: "图片水印", items: [
      { key: "watermark_enable", label: "启用默认图片水印" },
      { key: "watermark_text", label: "水印文字", pattern: ".*\\S.*", maxLength: 256 },
      { key: "watermark_size", label: "水印字号（图片短边百分比）" },
      { key: "watermark_color", label: "水印颜色", pattern: "#?[0-9A-Fa-f]{6}", placeholder: "#000000", maxLength: 7 },
      { key: "watermark_opac", label: "水印不透明度（0–1）" },
      { key: "watermark_pos", label: "水印位置", options: [
        { value: "top-left", label: "左上角" }, { value: "top-right", label: "右上角" },
        { value: "bottom-left", label: "左下角" }, { value: "bottom-right", label: "右下角" },
        { value: "center", label: "居中" },
      ] },
    ] },
    { id: "upload-limits", title: "上传限制", items: [
      { key: "max_file_size", label: "单张大小上限（字节）" },
      { key: "default_user_quota", label: "默认账户配额（字节，0 表示不限）" }, { key: "max_upload_files", label: "单批文件数" },
      { key: "tag_max_length", label: "标签长度上限" },
      { key: "allowed_types", label: "允许的图片类型", mimeTypes: "image" },
    ] },
  ] },
  { id: "files", title: "文件库", panels: [
    { id: "file-upload", title: "文件上传限制", items: [
      { key: "file_upload_max_size", label: "单个文件大小上限（字节）" },
      { key: "file_upload_allowed_types", label: "允许的文件类型", mimeTypes: "file" },
    ] },
  ] },
  { id: "access", title: "访问与登录", panels: [
    { id: "access-accounts", title: "账号与访客", items: [
      { key: "tourist", label: "允许游客登录" }, { key: "start_register", label: "开放注册" },
    ] },
    { id: "access-verification", title: "人机验证", items: [
      { key: "verify_method", label: "人机验证", options: [
        { value: "", label: "自动" }, { value: "none", label: "关闭" }, { value: "cappow", label: "CAP" }, { value: "turnstile", label: "Turnstile" },
      ] },
      { key: "cappow_difficulty", label: "CAP 验证难度" },
      { key: "turnstile_site_key", label: "Turnstile 站点密钥" }, { key: "turnstile_secret_key", label: "Turnstile 私密密钥" },
    ] },
    { id: "access-referer", title: "图片防盗链", items: [
      { key: "referer_white_enable", label: "启用图片防盗链" }, { key: "referer_allow_empty", label: "允许空 Referer" },
      { key: "referer_white_list", label: "来源白名单（逗号分隔）" },
    ] },
  ] },
  { id: "identity", title: "外部身份", panels: [
    { id: "oidc", title: "OIDC", description: "配置 OpenID Connect 登录。", items: [
      { key: "oidc_enable", label: "启用 OIDC" }, { key: "oidc_issuer", label: "OIDC Issuer" },
      { key: "oidc_client_id", label: "OIDC 客户端 ID" }, { key: "oidc_client_secret", label: "OIDC 客户端密钥" },
      { key: "oidc_redirect_url", label: "OIDC 回调地址" }, { key: "oidc_scopes", label: "OIDC Scopes" },
      { key: "oidc_username_claim", label: "OIDC 用户名字段" }, { key: "oidc_display_name", label: "OIDC 登录显示名称" },
      { key: "oidc_auto_provision", label: "OIDC 自动创建账号" }, { key: "oidc_super_admin_username", label: "OIDC 超级管理员绑定" },
    ] },
    { id: "cas", title: "CAS", description: "配置 CAS 单点登录。", items: [
      { key: "cas_enable", label: "启用 CAS" }, { key: "cas_server_url", label: "CAS 服务器地址" },
      { key: "cas_service_url", label: "CAS 回调地址" }, { key: "cas_display_name", label: "CAS 登录显示名称" },
      { key: "cas_auto_provision", label: "CAS 自动创建账号" }, { key: "cas_super_admin_username", label: "CAS 超级管理员绑定" },
    ] },
  ] },
  { id: "site", title: "站点信息", panels: [
    { id: "site-brand", title: "基本信息", items: [
      { key: "seo_title", label: "站点标题" }, { key: "seo_icon", label: "站点图标 URL" },
    ] },
    { id: "site-search", title: "搜索信息", items: [
      { key: "seo_description", label: "站点描述" }, { key: "seo_keywords", label: "搜索关键词" },
    ] },
    { id: "site-registration", title: "备案信息", items: [
      { key: "seo_icp", label: "ICP 备案号" }, { key: "public_security", label: "公安备案号" },
    ] },
  ] },
  { id: "api", title: "API 与随机图", panels: [
    { id: "api-access", title: "API 访问", items: [
      { key: "start_api", label: "启用 API 凭据" },
    ] },
    { id: "api-random", title: "公开随机图", items: [
      { key: "random_graph", label: "启用公开随机图" },
      { key: "random_image_limit", label: "随机图接口每次返回上限" },
    ] },
  ] },
] as const satisfies readonly { id: string; title: string; panels: readonly SettingsPanel[] }[]

export type SettingsSectionId = typeof sections[number]["id"]

export function parseSettingsSection(value: unknown) {
  return sections.find(({ id }) => id === value)?.id
}

export function settingsQuery(user: User | null | undefined, enabled = true) {
  return queryOptions({
    queryKey: ["settings", user?.id],
    enabled: enabled && hasPermission(user, "setting:list"),
    queryFn: ({ signal }) => apiResponse<Record<string, unknown>, SettingsMetadata>("/settings/get", { signal }),
  })
}

export function visibleSettingsSections(data: Record<string, unknown> | undefined, user: User | null | undefined) {
  if (!data) return []

  return sections.map((section) => ({
    ...section,
    panels: section.panels.map((panel) => ({
      ...panel,
      items: panel.items.filter(({ key }) => Object.hasOwn(data, key) || Object.hasOwn(data, key + "_configured")),
    })).filter(({ items }) => items.length > 0),
  })).filter(({ id, panels }) => panels.length > 0 || (id === "api" && hasPermission(user, "setting:api")))
}

export function activeSettingsSection(sections: readonly { id: SettingsSectionId }[], requested: SettingsSectionId | undefined) {
  return sections.find(({ id }) => id === requested)?.id
    ?? sections.find(({ id }) => id === "access")?.id
    ?? sections[0]?.id
}
