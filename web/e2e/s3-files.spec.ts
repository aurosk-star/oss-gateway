import { expect, test } from "@playwright/test"

test("creates S3 buckets and rotates a scoped credential", async ({ page }) => {
  const buckets: { id: number; name: string; enabled: boolean }[] = []
  const keys: Record<string, unknown>[] = []
  await page.route("**/api/**", async (route) => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    const reply = (data: unknown) => route.fulfill({ json: { code: 200, data } })
    if (path === "/api/user/status") return reply({ id: 1, username: "admin", role: 1, isSuperAdmin: true })
    if (path === "/api/settings/get") return reply({ start_api: false })
    if (path === "/api/settings/randomGraph") return reply({ random_graph: { user_ids: [], tag_ids: [] }, user_ids: [], tag_ids: [] })
    if (path === "/api/s3/bucket-sources") return reply([{ id: 5, name: "MinIO" }])
    if (path === "/api/s3/config") return reply({ enabled: true, region: "us-east-1", can_issue: true, can_create_bucket: true })
    if (path === "/api/s3/buckets") {
      if (request.method() === "POST") {
        const payload = request.postDataJSON()
        expect(payload).toEqual(buckets.length ? { name: "manual-archive", storage_bucket_id: 5 } : { name: "my-archive" })
        const bucket = { id: 8 + buckets.length, name: payload.name, enabled: true }
        buckets.push(bucket)
        return reply(bucket)
      }
      return reply(buckets)
    }
    if (path === "/api/s3/credentials") {
      if (request.method() === "POST") {
        const payload = request.postDataJSON()
        expect(payload).toMatchObject({ label: "归档读取", bucket_id: 8, read: true, write: false, delete: false })
        expect(payload.replace_id).toBe(keys[0]?.id)
        for (const key of keys) key.revoked = true
        const id = 3 + keys.length
        keys.unshift({ ...payload, id, access_key: "TESTACCESSKEY" + id, revoked: false, expires_at: null })
        return reply({ ...keys[0], secret_key: "fixture-secret-" + id })
      }
      return reply(keys)
    }
    if (path === "/api/s3/credentials/4" && request.method() === "DELETE") {
      keys[0].revoked = true
      return reply(null)
    }
    return reply({})
  })

  await page.goto("/settings?section=api")
  const bucketName = page.getByLabel("S3 桶名")
  const storage = page.getByRole("combobox", { name: "存储源" })
  await expect(storage).toContainText("使用站点默认存储源")
  await bucketName.fill("测试")
  await page.getByRole("button", { name: "创建 S3 桶" }).click()
  await expect(bucketName).toHaveAttribute("aria-invalid", "true")
  await expect(page.getByRole("alert").filter({ hasText: "小写字母" })).toBeVisible()
  expect(buckets).toHaveLength(0)
  await bucketName.fill("my-archive")
  await expect(bucketName).not.toHaveAttribute("aria-invalid", "true")
  await page.getByRole("button", { name: "创建 S3 桶" }).click()
  await expect(page.getByText("my-archive · 已启用")).toBeVisible()
  await page.getByLabel("S3 桶名").fill("manual-archive")
  await storage.click()
  await page.getByRole("option", { name: "MinIO" }).click()
  await page.getByRole("button", { name: "创建 S3 桶" }).click()
  await expect(page.getByText("manual-archive · 已启用")).toBeVisible()
  await page.getByLabel("凭据名称").fill("归档读取")
  await page.getByRole("combobox", { name: "授权桶" }).click()
  await page.getByRole("option", { name: "my-archive" }).click()
  await page.getByRole("button", { name: "签发 S3 凭据" }).click()
  await expect(page.getByLabel("Secret Access Key（仅显示一次）")).toHaveValue("fixture-secret-3")
  const rotate = page.getByRole("button", { name: "轮转 S3 凭据" })
  await expect(rotate).toBeEnabled()
  await expect(page.getByRole("button", { name: "签发 S3 凭据" })).toHaveCount(0)
  await rotate.click()
  await expect(page.getByLabel("Secret Access Key（仅显示一次）")).toHaveValue("fixture-secret-4")
  await expect(page.getByText("TESTACCESSKEY3 · 已撤销")).toBeVisible()
  await expect(page.getByText("TESTACCESSKEY4 · 可用")).toBeVisible()
  await page.getByRole("button", { name: "隐藏凭据" }).click()
  await expect(page.getByLabel("Secret Access Key（仅显示一次）")).toHaveCount(0)
  await page.getByRole("button", { name: "撤销 归档读取" }).click()
  await expect(page.getByText("TESTACCESSKEY4 · 已撤销")).toBeVisible()
})

test("shows S3 object keys in the private file library", async ({ page }) => {
  await page.route("**/api/**", (route) => {
    const path = new URL(route.request().url()).pathname
    const data = path === "/api/user/status"
      ? { id: 3, username: "member", role: 3 }
      : path === "/api/files"
        ? {
          files: [{ id: 21, filename: "报告.pdf", s3_bucket: "my-archive", s3_key: "目录/报告.pdf", mime_type: "application/pdf", file_size: 5, created_at: "2026-12-08T00:00:00Z" }],
          total: 1, page: 1, total_pages: 1,
        }
        : {}
    return route.fulfill({ json: { code: 200, data } })
  })
  await page.goto("/files")
  const row = page.getByRole("row").filter({ hasText: "目录/报告.pdf" })
  await expect(row).toContainText("S3 · my-archive")
  await expect(row.getByRole("link", { name: "下载" })).toHaveAttribute("href", "/api/files/21/download")
  await expect(row.getByRole("button", { name: "分享" })).toBeVisible()
})
