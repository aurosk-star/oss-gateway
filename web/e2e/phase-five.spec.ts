import { expect, test } from "@playwright/test"

test("registers, checks dashboard statistics, saves settings and revokes a session", async ({ page }) => {
  let signedIn = false
  let settings = { start_register: true, seo_title: "OSS Gateway" }
  let sessions = [
    { id: "current", created_at: "2026-12-08T01:00:00Z", expires_at: "2026-12-09T01:00:00Z", current: true },
    { id: "older", created_at: "2026-12-08T00:00:00Z", expires_at: "2026-12-09T00:00:00Z", current: false },
  ]
  const admin = { id: 1, username: "admin", role: 1, isSuperAdmin: true }
  let registration: unknown
  await page.route("**/api/**", async (route) => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    const reply = (data: unknown, status = 200) => route.fulfill({ status, json: { code: status, message: "ok", data } })
    switch (path) {
      case "/api/user/status": return signedIn ? reply(admin) : reply(null, 401)
      case "/api/settings/login": return reply({ verify_method: "none", start_register: settings.start_register })
      case "/api/register":
        registration = request.postDataJSON()
        return reply({ id: 2 })
      case "/api/login":
        signedIn = true
        return reply({ user: admin })
      case "/api/uploadConfig": return reply({ max_upload_files: 10, max_file_size: 1024 })
      case "/api/stats/overview": return reply({
        image_count: 12, file_count: 2, total_size: 2048, today_uploads: 3, month_uploads: 7,
        upload_trend: [{ date: "2026-12-08", images: 2, files: 1, formats: { "image/png": 2, "application/pdf": 1 } }],
        format_stats: [{ format: "image/png", count: 12, size: 2048 }],
        size_distribution: [{ range: "< 100KB", count: 12 }],
      })
      case "/api/stats/uploads": return reply([{ date: "2026-12", images: 5, files: 2, formats: { "image/webp": 5, "application/zip": 2 } }])
      case "/api/system/version": return reply({ current_version: "test-build" })
      case "/api/settings/get": return route.fulfill({ json: { code: 200, data: settings, writable_fields: ["start_register"] } })
      case "/api/settings/randomGraph": return reply({ random_graph: { user_ids: [], tag_ids: [] }, user_ids: [], tag_ids: [] })
      case "/api/settings/update":
        expect(request.postDataJSON()).toEqual({ changes: { start_register: false } })
        settings = { ...settings, start_register: false }
        return reply(null)
      case "/api/account/sessions": return reply(sessions)
      case "/api/account/login-history": return reply([{ method: "password", created_at: "2026-12-08T01:00:00Z" }])
      case "/api/account/sessions/older":
        expect(request.method()).toBe("DELETE")
        sessions = sessions.filter((session) => session.current)
        return reply(null)
      default: return reply(null, 404)
    }
  })

  await page.goto("/login")
  await page.getByRole("link", { name: "创建账户" }).click()
  await expect(page).toHaveURL(/\/register$/)
  await page.getByLabel("用户名").fill("phase-five-user")
  await page.getByLabel("密码", { exact: true }).fill("test-password")
  await page.getByRole("button", { name: "注册", exact: true }).click()
  await expect(page.getByText("注册成功，请登录。")).toBeVisible()
  expect(registration).toEqual({ username: "phase-five-user", password: "test-password" })

  await page.getByLabel("用户名").fill("admin")
  await page.getByLabel("密码", { exact: true }).fill("test-password")
  await page.getByRole("button", { name: "登录", exact: true }).click()
  await page.getByRole("link", { name: "仪表盘" }).click()
  const formatTrend = page.getByRole("region", { name: "对象格式趋势" })
  await expect(formatTrend.getByText("image/png", { exact: true })).toBeVisible()
  await expect(formatTrend.getByText("application/pdf", { exact: true })).toBeVisible()
  await page.getByRole("combobox", { name: "统计时段" }).click()
  await page.getByRole("option", { name: "按月" }).click()
  await expect(page.getByRole("region", { name: "上传趋势" }).getByRole("application").getByText("2026-12", { exact: true })).toBeVisible()
  await expect(formatTrend.getByText("application/zip", { exact: true })).toBeVisible()
  await expect(formatTrend.getByText("application/pdf", { exact: true })).toHaveCount(0)
  await expect(page.getByText("当前版本 test-build")).toBeVisible()

  const navigation = page.getByRole("navigation", { name: "主导航" })
  await navigation.getByRole("button", { name: "设置", exact: true }).press("Enter")
  await navigation.getByRole("link", { name: "访问与登录", exact: true }).click()
  const registrationSetting = page.getByRole("combobox", { name: "开放注册", exact: true })
  await registrationSetting.press("Enter")
  await expect(page.getByRole("option", { name: "启用", exact: true })).toBeFocused()
  await page.keyboard.press("ArrowDown")
  await page.keyboard.press("Enter")
  const siteSettings = navigation.getByRole("link", { name: "站点信息", exact: true })
  await siteSettings.click()
  await expect(page).toHaveURL(/\/settings\?section=site$/)
  await expect(siteSettings).toHaveAttribute("aria-current", "page")
  await expect(page.getByRole("region", { name: "站点信息" })).toContainText("OSS Gateway")
  await expect(registrationSetting).toBeHidden()
  await page.goBack()
  await expect(registrationSetting.locator("[data-slot=select-value]")).toHaveText("关闭")
  await page.getByRole("button", { name: "保存设置" }).click()
  await expect(page.getByText("已保存。")).toBeVisible()
  await siteSettings.click()
  await page.reload()
  await expect(page.getByRole("region", { name: "站点信息" })).toBeVisible()
  await expect(siteSettings).toHaveAttribute("aria-current", "page")

  await page.getByRole("link", { name: "账户", exact: true }).click()
  await expect(page.getByRole("heading", { name: "登录历史" })).toBeVisible()
  await page.getByRole("button", { name: "撤销所有会话" }).click()
  const confirmation = page.getByRole("alertdialog", { name: "撤销所有会话" })
  await expect(confirmation).toBeVisible()
  await confirmation.getByRole("button", { name: "取消" }).click()
  await expect(confirmation).toBeHidden()
  await page.getByRole("button", { name: "撤销会话", exact: true }).click()
  await expect(page.getByText("会话已撤销。")).toBeVisible()
  await expect(page.getByText("其他会话", { exact: true })).toHaveCount(0)
})
