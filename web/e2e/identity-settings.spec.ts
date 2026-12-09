import { expect, test } from "@playwright/test"

test("OIDC and CAS settings save independently and retain the other form's draft", async ({ page }) => {
  const settings = {
    oidc_enable: false,
    oidc_display_name: "OIDC 登录",
    oidc_client_secret_configured: true,
    cas_enable: false,
    cas_display_name: "CAS 登录",
  }
  const updates: unknown[] = []
  await page.route("**/api/**", (route) => {
    switch (new URL(route.request().url()).pathname) {
      case "/api/user/status":
        return route.fulfill({ json: { code: 200, data: { id: 1, username: "admin", role: 1, isSuperAdmin: true } } })
      case "/api/settings/get":
        return route.fulfill({ json: {
          code: 200,
          data: settings,
          writable_fields: ["oidc_enable", "oidc_display_name", "oidc_client_secret", "cas_enable", "cas_display_name"],
        } })
      case "/api/settings/randomGraph":
        return route.fulfill({ json: { code: 200, data: {
          random_graph: { user_ids: [], tag_ids: [] }, user_ids: [], tag_ids: [],
        } } })
      case "/api/settings/update": {
        const { changes } = route.request().postDataJSON()
        updates.push(changes)
        Object.assign(settings, changes)
        return route.fulfill({ json: { code: 200, data: null } })
      }
      default:
        return route.fulfill({ json: { code: 200, data: {} } })
    }
  })

  await page.goto("/settings?section=identity")
  const section = page.getByRole("region", { name: "外部身份" })
  const oidc = section.getByRole("form", { name: "OIDC", exact: true })
  const cas = section.getByRole("form", { name: "CAS", exact: true })
  await expect(oidc.getByLabel("OIDC 客户端密钥")).toHaveAttribute("placeholder", "已配置，输入新密钥替换")
  await expect(cas.getByLabel("OIDC 客户端密钥")).toHaveCount(0)
  await expect(oidc.getByLabel("CAS 登录显示名称")).toHaveCount(0)

  const casName = cas.getByLabel("CAS 登录显示名称")
  await oidc.getByLabel("OIDC 登录显示名称").fill("公司账号")
  await casName.fill("校园账号")
  await oidc.getByRole("button", { name: "保存设置" }).click()
  await expect(oidc.getByRole("status")).toHaveText("已保存。")
  expect(updates).toEqual([{ oidc_display_name: "公司账号" }])
  await expect(casName).toHaveValue("校园账号")
  await cas.getByRole("button", { name: "保存设置" }).click()
  await expect(cas.getByRole("status")).toHaveText("已保存。")
  expect(updates).toEqual([{ oidc_display_name: "公司账号" }, { cas_display_name: "校园账号" }])
})
