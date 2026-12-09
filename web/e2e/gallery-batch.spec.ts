import { expect, test, type Page } from "@playwright/test"

const pictures = [
  { id: 11, filename: "album [one].png", url: "/uploads/album(1).png" },
  { id: 12, filename: "second.png", url: "https://images.example/second.png" },
  { id: 13, filename: "next.png", url: "/uploads/next.png" },
].map((picture) => ({
  ...picture,
  thumbnail: "/uploads/thumb.png",
  file_size: 128,
  width: 16,
  height: 16,
  created_at: "2026-01-01T00:00:00Z",
}))

async function mockGallery(page: Page, demo = false) {
  const unavailable = new Set<number>()
  const batches: number[][] = []
  await page.route("**/api/**", async (route) => {
    const { pathname, searchParams } = new URL(route.request().url())
    const reply = (data: unknown, status = 200) => route.fulfill({ status, json: { code: status, message: "ok", data } })
    switch (pathname) {
      case "/api/user/status":
        return reply({ id: 4, username: "gallery-user", role: 3, permissions: [] })
      case "/api/settings/login":
        return reply({ demo_read_only: demo })
      case "/api/folders":
        return reply({ folders: [], total: 0, unfiled_count: pictures.length })
      case "/api/tags":
        return reply({ total: 0, list: [] })
      case "/api/images": {
        expect(searchParams.get("scope")).toBe("mine")
        const page = Number(searchParams.get("page") ?? 1)
        const search = searchParams.get("search") ?? ""
        const images = pictures.filter((picture) => !unavailable.has(picture.id) && picture.filename.includes(search))
        const visible = search ? images : images.filter(({ id }) => page === 1 ? id !== 13 : id === 13)
        return reply({ images: visible, total: images.length, page, limit: 20, total_pages: search ? 1 : 2 })
      }
      case "/api/images/batch-delete": {
        expect(route.request().method()).toBe("POST")
        const { ids } = route.request().postDataJSON() as { ids: number[] }
        batches.push(ids)
        for (const id of ids) unavailable.add(id)
        const firstAttempt = batches.length === 1
        const deleted = firstAttempt ? [11] : [12]
        const failed = firstAttempt ? [{ id: 12, message: "删除失败，请重试" }] : []
        return reply({ requested: ids.length, deleted, failed, deleted_count: deleted.length, failed_count: failed.length })
      }
      default:
        return reply(null, 404)
    }
  })
  return batches
}

test("copies selected original links and Markdown, then clears selection when changing page or search", async ({ page, context }) => {
  await mockGallery(page)
  await context.grantPermissions(["clipboard-read", "clipboard-write"])
  await page.goto("/gallery")
  await page.getByRole("checkbox", { name: "选择 album [one].png" }).check()
  await expect(page.getByRole("checkbox", { name: "全选本页" })).toHaveAttribute("aria-checked", "mixed")
  await page.getByRole("checkbox", { name: "全选本页" }).click()
  await expect(page.getByText("已选 2 张图片")).toBeVisible()
  const origin = new URL(page.url()).origin
  const copy = page.getByRole("button", { name: "复制所选" })
  await copy.click()
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(
    `${origin}/uploads/album(1).png\nhttps://images.example/second.png`,
  )
  await page.getByRole("combobox", { name: "复制格式" }).click()
  await page.getByRole("option", { name: "Markdown" }).click()
  await copy.click()
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(
    `![album \\[one\\].png](<${origin}/uploads/album(1).png>)\n![second.png](https://images.example/second.png)`,
  )

  await page.getByRole("button", { name: "下一页" }).click()
  await expect(page.getByRole("checkbox", { name: "选择 next.png" })).not.toBeChecked()
  await page.getByRole("checkbox", { name: "选择 next.png" }).check()
  await page.getByRole("searchbox").fill("second")
  await page.getByRole("button", { name: "搜索", exact: true }).click()
  await expect(page.getByRole("checkbox", { name: "选择 second.png" })).not.toBeChecked()
  await expect(copy).toBeDisabled()
})

test("keeps per-image failures selected for retry after they leave the active gallery", async ({ page }) => {
  const batches = await mockGallery(page)
  await page.goto("/gallery")
  await page.getByRole("checkbox", { name: "全选本页" }).check()
  const openDelete = page.getByRole("button", { name: "批量删除", exact: true })
  const dialog = page.getByRole("alertdialog")
  await openDelete.click()
  await expect(dialog.getByText(/删除 2 张图片/)).toBeVisible()
  await dialog.getByRole("button", { name: "取消" }).click()
  expect(batches).toEqual([])
  await openDelete.click()
  await dialog.getByRole("button", { name: "确认删除" }).click()
  await expect(page.getByText("已删除 1 张图片，1 张失败。", { exact: true })).toBeVisible()
  await expect(page.getByText("second.png：删除失败，请重试", { exact: true })).toBeVisible()
  await expect(page.getByRole("checkbox", { name: "选择 second.png" })).toHaveCount(0)
  await expect(page.getByText("已选 1 张图片")).toBeVisible()
  await openDelete.click()
  await dialog.getByRole("button", { name: "确认删除" }).click()
  await expect(page.getByText("已删除 1 张图片。", { exact: true })).toBeVisible()
  expect(batches).toEqual([[11, 12], [12]])
})

test("read-only users can copy selected links manually when clipboard access is unavailable", async ({ page }) => {
  const batches = await mockGallery(page, true)
  await page.addInitScript(() => Object.defineProperty(navigator, "clipboard", { value: undefined }))
  await page.goto("/gallery")
  await expect(page.getByText("演示模式 · 仅可浏览与查询")).toBeVisible()
  await page.getByRole("checkbox", { name: "选择 second.png" }).check()
  await expect(page.getByRole("button", { name: "批量删除", exact: true })).toHaveCount(0)
  await expect(page.getByRole("button", { name: "删除 second.png", exact: true })).toHaveCount(0)
  await page.getByRole("button", { name: "复制所选" }).click()
  await expect(page.getByRole("dialog", { name: "手动复制" }).getByRole("textbox")).toHaveValue("https://images.example/second.png")
  expect(batches).toEqual([])
})

test("an administrator can switch the whole gallery's layout and assign a shared replica", async ({ page }) => {
  const source = (id: number, name: string, disabled = false) => ({
    bucket_id: id, bucket_name: name, bucket_disabled: disabled, status: "success",
  })
  const images = [
    { ...pictures[0], user_id: 6, bucket_id: 1, storage_statuses: [source(1, "本地存储"), source(2, "共有副本"), source(3, "单图副本"), source(4, "已停用", true)] },
    { ...pictures[1], user_id: 7, bucket_id: 1, storage_statuses: [source(1, "本地存储"), source(2, "共有副本"), source(4, "已停用")] },
  ]
  const requests: unknown[] = []
  await page.route("**/api/**", async (route) => {
    const { pathname, searchParams } = new URL(route.request().url())
    const reply = (data: unknown) => route.fulfill({ json: { code: 200, message: "ok", data } })
    switch (pathname) {
      case "/api/user/status":
        return reply({ id: 1, username: "admin", role: 1, isSuperAdmin: true })
      case "/api/settings/login":
        return reply({ demo_read_only: false })
      case "/api/folders":
        return reply({ folders: [] })
      case "/api/tags":
        return reply({ list: [] })
      case "/api/images":
        return reply({ images: [], total: 0, page: 1, total_pages: 0 })
      case "/api/admin/images":
        expect(searchParams.has("folder_id")).toBe(false)
        return reply({ images, total: 2, page: 1, total_pages: 1 })
      case "/api/images/access-source":
        expect(route.request().method()).toBe("PUT")
        requests.push(route.request().postDataJSON())
        return reply({})
      default:
        return route.fulfill({ status: 404 })
    }
  })
  await page.goto("/gallery")
  await page.getByLabel("图库范围").click()
  await page.getByRole("option", { name: "全站图库" }).click()
  await expect(page).toHaveURL(/scope=all/)
  await page.getByText("全选本页").click()
  await page.getByLabel("显示方式").click()
  await page.getByRole("option", { name: "瀑布流" }).click()
  await expect(page).toHaveURL(/view=masonry/)
  await expect(page.getByText("已选 2 张图片")).toBeVisible()
  await page.getByLabel("显示方式").click()
  await page.getByRole("option", { name: "列表" }).click()
  await expect(page).toHaveURL(/view=list/)
  await page.getByRole("button", { name: "批量切换访问源" }).click()
  const dialog = page.getByRole("dialog", { name: "批量切换访问源" })
  await dialog.getByLabel("目标存储源").click()
  await expect(page.getByRole("option")).toHaveCount(1)
  await page.getByRole("option", { name: "共有副本" }).click()
  await dialog.getByRole("button", { name: "确认切换" }).click()
  await expect(page.getByText("已切换 2 张图片的访问源。")).toBeVisible()
  expect(requests).toEqual([{ image_ids: [11, 12], bucket_id: 2 }])
})
