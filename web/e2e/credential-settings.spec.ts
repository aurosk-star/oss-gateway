import { expect, test } from "@playwright/test"

test("selects an API credential expiry for updating and replacing a credential", async ({ page }) => {
  const submitted: { path: string; expiry: string }[] = []
  await page.route("**/api/**", (route) => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    const reply = (data: unknown) => route.fulfill({ json: { code: 200, data } })
    switch (path) {
      case "/api/user/status":
        return reply({ id: 1, username: "admin", role: 1, isSuperAdmin: true })
      case "/api/settings/get":
        return reply({ api_enable: true, api_token_configured: true })
      case "/api/settings/randomGraph":
        return reply({ random_graph: { user_ids: [], tag_ids: [] }, user_ids: [], tag_ids: [] })
      case "/api/settings/api-credential/expiry":
      case "/api/settings/regenerate":
        submitted.push({ path, expiry: request.postDataJSON().expiry })
        return reply(path.endsWith("/regenerate") ? { api_token: "test-credential" } : {})
      default:
        return reply({})
    }
  })

  await page.goto("/settings?section=api")
  const expiry = page.getByRole("combobox", { name: "有效期", exact: true })
  await expect(expiry).toContainText("30 天")
  await expiry.press("Enter")
  await page.getByRole("option", { name: "90 天", exact: true }).click()
  await page.getByRole("button", { name: "仅更新有效期" }).click()
  await expect(page.getByText("凭据设置已更新。")).toBeVisible()
  expect(submitted).toEqual([{ path: "/api/settings/api-credential/expiry", expiry: "90d" }])

  await expiry.click()
  await page.getByRole("option", { name: "永久有效", exact: true }).click()
  await page.getByRole("button", { name: "签发新凭据", exact: true }).click()
  const confirmation = page.getByRole("alertdialog", { name: "签发新凭据" })
  await expect(confirmation).toBeVisible()
  expect(submitted).toHaveLength(1)
  await confirmation.getByRole("button", { name: "确认签发" }).click()
  await expect(page.getByLabel("新凭据，仅显示一次")).toHaveValue("test-credential")
  expect(submitted[1]).toEqual({ path: "/api/settings/regenerate", expiry: "permanent" })
})
