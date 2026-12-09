import { expect, test } from "@playwright/test"

test("uses saved site information for the sidebar brand", async ({ page }) => {
  const site = { seo_title: "我的文件站", seo_icon: "/site-icon.png" }
  await page.route("**/api/**", async (route) => {
    const request = route.request()
    const reply = (data: unknown, metadata: object = {}) => route.fulfill({ json: { code: 200, data, ...metadata } })
    switch (new URL(request.url()).pathname) {
      case "/api/user/status":
        return reply({ id: 1, username: "admin", role: 1, isSuperAdmin: true })
      case "/api/settings/seo":
        return reply(site)
      case "/api/settings/get":
        return reply(site, { writable_fields: ["seo_title", "seo_icon"] })
      case "/api/settings/randomGraph":
        return reply({ random_graph: { user_ids: [], tag_ids: [] }, user_ids: [], tag_ids: [] })
      case "/api/settings/update":
        Object.assign(site, request.postDataJSON().changes)
        return reply(null)
      default:
        return reply({})
    }
  })
  await page.route("**/site-icon.png", (route) => route.fulfill({
    contentType: "image/png",
    body: Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aR8cAAAAASUVORK5CYII=", "base64"),
  }))
  await page.goto("/settings?section=site")
  const original = page.getByRole("link", { name: "我的文件站 首页" })
  await expect(original.locator("img")).toHaveAttribute("src", /\/site-icon\.png$/)
  const basic = page.getByRole("form", { name: "基本信息" })
  await basic.getByLabel("站点标题").fill("团队文件站")
  await basic.getByLabel("站点图标 URL").fill("")
  await basic.getByRole("button", { name: "保存设置" }).click()
  const updated = page.getByRole("link", { name: "团队文件站 首页" })
  await expect(updated).toBeVisible()
  await expect(updated.locator("[data-slot=avatar-fallback]")).toBeVisible()
})

test("admin sidebar collapses on desktop and closes after mobile navigation", async ({ page }) => {
  await page.route("**/api/**", async (route) => {
    const { pathname } = new URL(route.request().url())
    const reply = (data: unknown) => route.fulfill({ json: { code: 200, data } })
    switch (pathname) {
      case "/api/user/status":
        return reply({ id: 1, username: "admin", role: 1, isSuperAdmin: true })
      case "/api/settings/login":
        return reply({ verify_method: "none" })
      case "/api/settings/get":
        return reply({ start_register: true, seo_title: "OSS Gateway" })
      case "/api/settings/randomGraph":
        return reply({ random_graph: { user_ids: [], tag_ids: [] }, user_ids: [], tag_ids: [] })
      case "/api/uploadConfig":
        return reply({ max_upload_files: 10, max_file_size: 1024 })
      case "/api/images":
        return reply({ images: [], total: 0, page: 1, total_pages: 0 })
      default:
        return route.fulfill({ status: 404, json: { code: 404 } })
    }
  })

  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto("/")
  const trigger = page.getByRole("button", { name: "切换侧栏" })
  const navigation = page.getByRole("navigation", { name: "主导航" })
  await expect(navigation.getByRole("link", { name: "用户", exact: true })).toBeVisible()
  await expect(navigation.getByRole("link", { name: "上传", exact: true })).toHaveAttribute("aria-current", "page")
  await expect(navigation.locator("[data-active]")).toHaveCount(1)
  await expect(navigation.getByRole("link", { name: "上传", exact: true })).toHaveAttribute("data-active")
  await expect(trigger).toHaveAttribute("aria-expanded", "true")
  await trigger.click()
  await expect(trigger).toHaveAttribute("aria-expanded", "false")
  await expect(navigation.getByRole("link", { name: "图库", exact: true })).toBeVisible()

  await navigation.getByRole("button", { name: "设置", exact: true }).click()
  await expect(trigger).toHaveAttribute("aria-expanded", "true")
  await expect(navigation.getByRole("link", { name: "站点信息", exact: true })).toBeVisible()
  await navigation.getByRole("button", { name: "设置", exact: true }).click()
  await expect(navigation.getByRole("link", { name: "站点信息", exact: true })).toBeHidden()

  await page.setViewportSize({ width: 390, height: 844 })
  await expect(navigation).toBeHidden()
  await trigger.click()
  const drawer = page.getByRole("dialog", { name: "主导航" })
  await expect(drawer).toBeVisible()
  await drawer.getByRole("link", { name: "图库", exact: true }).click()
  await expect(page.getByRole("heading", { name: "图库", exact: true })).toBeVisible()
  await expect(drawer).toBeHidden()
  await expect(trigger).toHaveAttribute("aria-expanded", "false")

  await trigger.click()
  await drawer.getByRole("button", { name: "设置", exact: true }).click()
  await drawer.getByRole("link", { name: "站点信息", exact: true }).click()
  await expect(page.getByRole("region", { name: "站点信息" })).toBeVisible()
  await expect(drawer).toBeHidden()
})
