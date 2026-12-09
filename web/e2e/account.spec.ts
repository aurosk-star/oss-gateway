import { expect, test } from "@playwright/test"

test("requires matching new passwords and allows a username-only change", async ({ page }) => {
  const user = { id: 3, username: "member", role: 3 }
  const changes: unknown[] = []
  let signedIn = true
  await page.route("**/api/**", (route) => {
    const path = new URL(route.request().url()).pathname
    const reply = (data: unknown, status = 200) => route.fulfill({ status, json: { code: status, message: "ok", data } })
    switch (path) {
      case "/api/user/status": return signedIn ? reply(user) : reply(null, 401)
      case "/api/settings/login": return reply({ verify_method: "none" })
      case "/api/account/sessions":
      case "/api/account/login-history": return reply([])
      case "/api/account/change":
        changes.push(route.request().postDataJSON())
        signedIn = false
        return reply(null)
      default: return reply(null, 404)
    }
  })

  await page.goto("/account")
  await page.getByLabel("当前密码", { exact: true }).fill("old-password")
  await page.getByLabel("新密码", { exact: true }).fill("new-password")
  await page.getByLabel("确认新密码", { exact: true }).fill("wrong-password")
  const save = page.getByRole("button", { name: "保存并重新登录" })
  await save.click()
  await expect(page.getByText("两次输入的新密码不一致。")).toBeVisible()
  expect(changes).toHaveLength(0)

  await page.getByLabel("新密码", { exact: true }).clear()
  await page.getByLabel("确认新密码", { exact: true }).clear()
  const username = page.getByLabel("新用户名", { exact: true })
  await username.fill("xx")
  await save.click()
  await expect(page.getByText("用户名须为 3–50 个字符。")).toBeVisible()
  expect(changes).toHaveLength(0)
  await username.fill(" new-member ")
  await save.click()
  await expect(page).toHaveURL(/\/login$/)
  expect(changes).toEqual([{ current_password: "old-password", new_username: "new-member" }])
})

test("shows ten sessions per page and refreshes remaining validity", async ({ page }) => {
  const now = Date.now()
  await page.clock.setFixedTime(now)
  let rows = Array.from({ length: 12 }, (_, index) => ({
    id: "session-" + index,
    created_at: new Date(now - index * 60_000).toISOString(),
    expires_at: new Date(now + (index === 10 ? 30 : 120) * 60_000 + 10_000).toISOString(),
    current: index === 0,
  }))
  let sessionRequests = 0
  let revokedSession: string | undefined
  await page.route("**/api/**", (route) => {
    const path = new URL(route.request().url()).pathname
    const reply = (data: unknown, status = 200) => route.fulfill({ status, json: { code: status, message: "ok", data } })
    switch (path) {
      case "/api/user/status": return reply({ id: 1, username: "admin", role: 1 })
      case "/api/settings/login": return reply({ verify_method: "none" })
      case "/api/account/login-history": return reply([])
      case "/api/account/sessions":
        sessionRequests++
        return reply(rows)
      default:
        if (path.startsWith("/api/account/sessions/") && route.request().method() === "DELETE") {
          revokedSession = path.split("/").pop()
          rows = rows.filter((row) => row.id !== revokedSession)
          return reply(null)
        }
        return reply(null, 404)
    }
  })

  await page.goto("/account")
  const sessions = page.getByRole("list", { name: "当前页登录会话" })
  await expect(sessions.getByRole("listitem")).toHaveCount(10)
  await expect(sessions.getByText("剩余 2 小时")).toHaveCount(10)
  await page.getByRole("button", { name: "下一页" }).click()
  await expect(sessions.getByRole("listitem")).toHaveCount(2)
  await expect(sessions.getByText("剩余 30 分钟")).toBeVisible()
  await sessions.getByRole("button", { name: "撤销会话", exact: true }).first().click()
  await expect(sessions.getByRole("listitem")).toHaveCount(1)
  expect(revokedSession).toBe("session-10")

  const requestsBeforeRefresh = sessionRequests
  rows = rows.slice(0, 9)
  await page.getByRole("button", { name: "刷新会话" }).click()
  await expect(sessions.getByRole("listitem")).toHaveCount(9)
  await expect(page.getByRole("navigation", { name: "会话分页" })).toHaveCount(0)
  expect(sessionRequests).toBeGreaterThan(requestsBeforeRefresh)
})

test("shows login history in a table with ten records per page", async ({ page }) => {
  const rows = Array.from({ length: 12 }, (_, index) => ({
    created_at: new Date(Date.UTC(2026, 11, 8, 12, 0) - index * 60_000).toISOString(),
    method: index < 10 ? "password" : index === 10 ? "oidc" : "cas",
  }))
  await page.route("**/api/**", (route) => {
    const path = new URL(route.request().url()).pathname
    const reply = (data: unknown, status = 200) => route.fulfill({ status, json: { code: status, message: "ok", data } })
    switch (path) {
      case "/api/user/status": return reply({ id: 3, username: "member", role: 3 })
      case "/api/settings/login": return reply({ verify_method: "none" })
      case "/api/account/sessions": return reply([])
      case "/api/account/login-history": return reply(rows)
      default: return reply(null, 404)
    }
  })

  await page.goto("/account")
  const table = page.getByRole("table", { name: "登录历史" })
  const pagination = page.getByRole("navigation", { name: "登录历史分页" })
  const previous = pagination.getByRole("button", { name: "上一页" })
  const next = pagination.getByRole("button", { name: "下一页" })
  await expect(table.getByRole("columnheader", { name: "登录时间" })).toBeVisible()
  await expect(table.getByRole("columnheader", { name: "登录方式" })).toBeVisible()
  await expect(table.getByRole("cell", { name: "密码", exact: true })).toHaveCount(10)
  await expect(pagination).toContainText("第 1–10 条，共 12 条")
  await expect(previous).toBeDisabled()

  await next.click()
  await expect(table.getByRole("row")).toHaveCount(3)
  await expect(table.getByRole("cell", { name: "OIDC", exact: true })).toBeVisible()
  await expect(table.getByRole("cell", { name: "CAS", exact: true })).toBeVisible()
  await expect(pagination).toContainText("第 11–12 条，共 12 条")
  await expect(next).toBeDisabled()

  await previous.click()
  await expect(table.getByRole("cell", { name: "密码", exact: true })).toHaveCount(10)
})
