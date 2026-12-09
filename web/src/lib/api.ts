import { queryOptions } from "@tanstack/react-query"

export class ApiError extends Error {
  constructor(readonly status: number, message: string, readonly data: unknown) {
    super(message)
    this.name = "ApiError"
  }
}

export async function api<T>(path: string, init?: RequestInit): Promise<T> {
  return (await apiResponse<T>(path, init)).data
}

export async function apiResponse<T, Metadata extends object = object>(
  path: string, init?: RequestInit,
): Promise<{ data: T } & Metadata> {
  const response = await fetch("/api" + path, { cache: "no-store", ...init })
  const body = await response.json().catch(() => null)
  if (!response.ok || typeof body?.code !== "number" || body.code >= 400) {
    const status = response.ok ? (body?.code ?? 502) : response.status
    throw new ApiError(status, body?.message || body?.msg || "服务暂时不可用，请重试。", body?.data)
  }
  return body
}

export function json(body: unknown): RequestInit {
  return { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) }
}

export interface User {
  id: number
  username: string
  role: number
  permissions?: string[]
  isSuperAdmin?: boolean
}

export function hasPermission(user: User | null | undefined, permission: string) {
  return user?.isSuperAdmin === true || user?.permissions?.some((code) => code === "*" || code === permission) === true
}

export type VerifyMethod = "none" | "cappow" | "turnstile"

export interface LoginSettings {
  verify_method: VerifyMethod
  turnstile_site_key: string
  tourist: boolean
  start_register?: boolean
  demo_read_only?: boolean
  oidc_enabled: boolean
  oidc_display_name: string
  cas_enabled: boolean
  cas_display_name: string
}

export const sessionQuery = queryOptions({
  queryKey: ["session"],
  refetchOnWindowFocus: true,
  queryFn: async ({ signal }) => {
    try {
      return await api<User>("/user/status", { signal })
    } catch (error) {
      if (error instanceof ApiError && error.status === 401) return null
      throw error
    }
  },
})

export const loginSettingsQuery = queryOptions({
  queryKey: ["login-settings"],
  queryFn: ({ signal }) => api<LoginSettings>("/settings/login", { signal }),
})

export const defaultSiteTitle = "对象港"

export const siteBrandQuery = queryOptions({
  queryKey: ["site-brand"],
  queryFn: ({ signal }) => api<{ seo_title?: string; seo_icon?: string }>("/settings/seo", { signal }),
})

export interface UploadPolicy {
  max_upload_files: number
  max_file_size: number
  allowed_types?: string[] | string
  default_bucket?: number
  multi_storage_sync?: boolean
  buckets?: { id: number; name: string }[]
  direct_buckets?: { id: number; name: string }[]
}

export interface UploadFileResult {
  success: boolean
  filename: string
  id?: number
  url?: string
  thumbnail_url?: string
  message?: string
}

export interface UploadBatch {
  files: UploadFileResult[]
  count: number
  failed_count: number
}

export interface ImageStorageStatus {
  bucket_id: number
  bucket_name: string
  bucket_disabled: boolean
  status: string
}

export interface GalleryImage {
  id: number
  filename: string
  url: string
  thumbnail: string
  file_size: number
  width: number
  height: number
  created_at: string
  folder_id?: number
  user_id?: number
  uploader_name?: string
  tags?: { id: number; name: string }[]
  storage_statuses?: ImageStorageStatus[]
  access_bucket_id?: number
  bucket_id?: number
}

export interface GalleryPage {
  images: GalleryImage[]
  total: number
  page: number
  total_pages: number
}

export function errorMessage(error: unknown) {
  return error instanceof Error ? error.message : "操作失败，请重试。"
}
