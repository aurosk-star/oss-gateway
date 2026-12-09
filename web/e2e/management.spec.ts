import { expect, test } from "@playwright/test"

const admin = { id: 1, username: "admin", role: 1, isSuperAdmin: true, permissions: [] }
const user = {
  id: 41, username: "gallery-user", role: 3, quota_bytes: null,
  permission: { buckets: [], codes: [] },
  quota: { unlimited: false, used_bytes: 0, quota_bytes: 1024 },
  access_summary: { storage_count: 1 },
}

test("user management paginates and shows rejected and successful quota changes", async ({ page }) => {
  let quotaAttempts = 0
  await page.route("**/api/**", async (route) => {
    const { searchParams, pathname } = new URL(route.request().url())
    if (pathname === "/api/user/status") return route.fulfill({ json: { code: 200, data: admin } })
    if (pathname === "/api/users") {
      return route.fulfill({ json: { code: 200, data: {
        total: 21,
        list: searchParams.get("page") === "2" ? [user] : [admin].map((row) => ({ ...user, ...row })),
        can_manage_quota: true,
      } } })
    }
    if (pathname === "/api/users/quota/41") {
      expect(route.request().postDataJSON()).toEqual({ quota_bytes: 0 })
      quotaAttempts++
      if (quotaAttempts === 1) return route.fulfill({ status: 403, json: { code: 403, message: "无配额权限" } })
      return route.fulfill({ json: { code: 200, data: null } })
    }
    return route.fulfill({ status: 404, json: { code: 404 } })
  })

  await page.goto("/users")
  await expect(page.getByRole("heading", { name: "用户管理" })).toBeVisible()
  await expect(page.getByRole("button", { name: "上一页" })).toBeDisabled()
  await page.getByRole("button", { name: "下一页" }).click()
  await expect(page.getByText("共 21 位用户 · 第 2 / 2 页")).toBeVisible()
  await page.getByRole("button", { name: "设置配额 · gallery-user" }).click()
  const dialog = page.getByRole("dialog")
  await dialog.getByLabel("配额字节数").fill("0")
  await dialog.getByRole("button", { name: "保存" }).click()
  await expect(dialog.getByRole("alert")).toContainText("无配额权限")
  await dialog.getByRole("button", { name: "保存" }).click()
  await expect(dialog).toBeHidden()
  await expect(page.getByText("用户信息已保存。")).toBeVisible()
})

test("storage management lists credentials safely and saves a role assignment", async ({ page }) => {
  const bucket = {
    id: 2, name: "图床备份", type: "s3", disabled: false, capacity: 2 ** 30, usage: 0, reserved: 0,
    public_base_url: "", config: { s3_endpoint: "https://storage.example.test", s3_bucket: "images" },
  }
  let role = { role: 3, mode: "legacy", bucket_ids: [] as number[], effective_bucket_ids: [] as number[] }
  await page.route("**/api/**", async (route) => {
    const { pathname } = new URL(route.request().url())
    const respond = (data: unknown) => route.fulfill({ json: { code: 200, data } })
    if (pathname === "/api/user/status") return respond(admin)
    if (pathname === "/api/buckets") return respond([bucket])
    if (pathname === "/api/admin/storage-assignments") return respond({
      multi_storage_sync: false, can_edit: true, buckets: [bucket], roles: [role],
    })
    if (pathname === "/api/admin/storage-assignments/3") {
      expect(route.request().method()).toBe("PUT")
      expect(route.request().postDataJSON()).toEqual({ mode: "custom", bucket_ids: [2] })
      role = { ...role, mode: "custom", bucket_ids: [2], effective_bucket_ids: [2] }
      return respond(null)
    }
    if (pathname === "/api/buckets/test") {
      const data = route.request().postDataJSON()
      expect(data.id).toBe(2)
      expect(data.config.s3_access_key).toBe("")
      expect(data.config.s3_secret_key).toBe("")
      return respond({ detail: "连接正常" })
    }
    return route.fulfill({ status: 404, json: { code: 404 } })
  })

  await page.goto("/storage")
  await expect(page.getByRole("heading", { name: "存储管理" })).toBeVisible()
  await page.getByRole("button", { name: "编辑 · 图床备份" }).click()
  const dialog = page.getByRole("dialog")
  await expect(dialog.getByLabel("Secret Key")).toHaveValue("")
  await dialog.getByRole("button", { name: "测试连接" }).click()
  await expect(dialog.getByRole("status")).toContainText("连接正常")
  await dialog.getByRole("button", { name: "取消" }).click()

  await page.getByRole("button", { name: "新增存储源" }).click()
  await dialog.getByRole("combobox", { name: "存储类型" }).click()
  await page.getByRole("option", { name: "Cloudflare R2" }).click()
  const cdnMode = dialog.getByRole("combobox", { name: "CDN 访问方式" })
  await cdnMode.click()
  await page.getByRole("option", { name: "签名代理" }).click()
  await expect(cdnMode.locator("[data-slot=select-value]")).toHaveText("签名代理")
  await dialog.getByRole("button", { name: "取消" }).click()

  await page.getByRole("combobox", { name: "分配方式" }).click()
  await page.getByRole("option", { name: "自定义" }).click()
  await page.getByRole("checkbox", { name: "图床备份" }).check()
  await page.getByRole("button", { name: "保存分配" }).click()
  await expect(page.getByText("角色存储分配已保存。")).toBeVisible()
  await expect(page.getByText("当前生效：图床备份")).toBeVisible()
})
