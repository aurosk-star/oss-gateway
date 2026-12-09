import { expect, test } from "@playwright/test"

test("uploads a private file and manages its expiring share", async ({ page }) => {
  let uploaded = false
  let shared = false
  const file = { id: 1, filename: "说明.pdf", mime_type: "application/pdf", file_size: 100, bucket_id: 1, created_at: "2026-12-08T00:00:00Z" }
  const share = { id: 1, expires_at: "2026-12-09T00:00:00Z", url: "/api/file-shares?token=test" }
  await page.route("**/api/**", (route) => {
    const { pathname } = new URL(route.request().url())
    const method = route.request().method()
    let data: unknown = null
    if (pathname === "/api/user/status") data = { id: 1, role: 1, username: "admin" }
    if (pathname === "/api/uploadConfig") data = { max_upload_files: 10, max_file_size: 1024 }
    if (pathname === "/api/files/config") data = { can_upload: true, max_file_size: 1024, allowed_types: ["application/pdf"], buckets: [{ id: 1, name: "本地" }], default_bucket: 1 }
    if (pathname === "/api/files") {
      if (method === "POST") {
        expect(route.request().postDataBuffer()?.includes(Buffer.from("bucket_id"))).toBe(true)
        uploaded = true
        data = file
      } else data = { files: uploaded ? [file] : [], total: Number(uploaded), page: 1, total_pages: Number(uploaded) }
    }
    if (pathname === "/api/files/1/shares") {
      if (method === "POST") {
        expect(route.request().postDataJSON()).toEqual({ expires_in: 86400 })
        shared = true
        data = share
      } else data = shared ? [share] : []
    }
    if (pathname === "/api/files/1/shares/1" && method === "DELETE") shared = false
    if (pathname === "/api/files/1" && method === "DELETE") uploaded = false
    return route.fulfill({ json: { code: 200, data } })
  })
  await page.goto("/files")
  await expect(page.getByRole("heading", { name: "文件库", exact: true })).toBeVisible()
  await expect(page.getByLabel("选择文件")).toHaveCount(0)
  await page.getByRole("link", { name: "上传文件", exact: true }).click()
  await expect(page.getByRole("tab", { name: "私有文件", exact: true })).toHaveAttribute("aria-selected", "true")
  const panel = page.getByRole("tabpanel", { name: "私有文件" })
  await panel.getByLabel("选择文件").setInputFiles({ name: file.filename, mimeType: file.mime_type, buffer: Buffer.from("%PDF-1.7") })
  await page.getByRole("button", { name: "上传文件", exact: true }).click()
  await expect(panel.getByRole("status")).toHaveText("已上传 说明.pdf")
  await page.getByRole("link", { name: "查看文件库" }).click()
  const row = page.getByRole("row", { name: /说明.pdf/ })
  await expect(row.getByRole("link", { name: "下载" })).toHaveAttribute("href", "/api/files/1/download")
  await row.getByRole("button", { name: "分享" }).click()
  await page.getByRole("button", { name: "生成链接" }).click()
  await expect(page.getByLabel("分享链接")).toHaveValue(/\/api\/file-shares\?token=test$/)
  await page.getByRole("button", { name: "撤销" }).click()
  await expect(page.getByLabel("分享链接")).toHaveCount(0)
  await page.keyboard.press("Escape")
  await row.getByRole("button", { name: "删除" }).click()
  await page.getByRole("alertdialog").getByRole("button", { name: "删除", exact: true }).click()
  await expect(row).toHaveCount(0)
})

test("dashboard counts images and private files without exposing individual uploads", async ({ page }) => {
  let releaseCharts!: () => void
  const chartsReady = new Promise<void>((resolve) => { releaseCharts = resolve })
  await page.route(/\/dashboard-charts(?:-[^/]+)?\.(?:tsx|js)(?:\?.*)?$/, async (route) => {
    await chartsReady
    await route.continue()
  })
  await page.route("**/api/**", (route) => {
    const { pathname } = new URL(route.request().url())
    const data = pathname === "/api/user/status"
      ? { id: 2, role: 3, username: "viewer" }
      : pathname === "/api/stats/overview" ? {
        image_count: 1, file_count: 2, total_size: 300, today_uploads: 3, month_uploads: 3,
        recent_images: [{ id: 1, filename: "private-preview.png", url: "/uploads/example.png" }],
        upload_trend: [{ date: "2026-12-08", images: 1, files: 2 }],
        format_stats: [{ format: "application/pdf", count: 2, size: 200 }],
        size_distribution: [{ range: "< 100KB", count: 3 }, { range: "100KB - 500KB", count: 0 }],
      } : {}
    return route.fulfill({ json: { code: 200, data } })
  })
  await page.goto("/dashboard", { waitUntil: "domcontentloaded" })
  await expect(page.getByRole("heading", { name: "上传趋势" })).toBeVisible()
  await expect(page.getByRole("heading", { name: "OSS 网关总览" })).toBeVisible()
  await expect(page.getByText("对象总数", { exact: true })).toBeVisible()
  await expect(page.getByText("1 张图片 · 2 个私有文件", { exact: true })).toBeVisible()
  await expect(page.getByText("300 B", { exact: true })).toBeVisible()
  await expect(page.getByText("application/pdf", { exact: true })).toBeVisible()
  const distribution = page.getByRole("region", { name: "大小分布" })
  await expect(distribution.getByText("正在加载图表", { exact: true })).toBeVisible()
  releaseCharts()
  const sizeChart = distribution.getByRole("application")
  await expect(sizeChart.getByText("< 100KB", { exact: true })).toBeVisible()
  await expect(sizeChart.getByText("100KB - 500KB", { exact: true })).toBeVisible()
  await expect(sizeChart.getByText("3 个", { exact: true })).toBeVisible()
  await expect(sizeChart.getByText("0 个", { exact: true })).toBeVisible()
  await expect(page.getByText("最近上传", { exact: true })).toHaveCount(0)
  await expect(page.getByText("private-preview.png")).toHaveCount(0)
  await expect(page.locator('img[src^="/uploads/"]')).toHaveCount(0)
})
