import { expect, test } from "@playwright/test"

test("persists an explicit theme and follows the system when requested", async ({ page }) => {
  await page.emulateMedia({ colorScheme: "light" })
  await page.route("**/api/**", (route) => {
    const pathname = new URL(route.request().url()).pathname
    const data = pathname === "/api/user/status"
      ? { id: 2, role: 3, username: "viewer" }
      : pathname === "/api/uploadConfig" ? { max_file_size: 1024, max_upload_files: 2 } : { verify_method: "none" }
    return route.fulfill({ json: { code: 200, data } })
  })
  await page.goto("/")
  const root = page.locator("html")
  const appearance = page.getByRole("button", { name: "外观", exact: true })

  await expect(root).not.toHaveClass(/\bdark\b/)
  await appearance.click()
  await page.getByRole("menuitemradio", { name: "深色" }).click()
  await expect(root).toHaveClass(/\bdark\b/)
  await page.reload()
  await expect(root).toHaveClass(/\bdark\b/)

  await appearance.click()
  await page.getByRole("menuitemradio", { name: "跟随系统" }).click()
  await expect(root).not.toHaveClass(/\bdark\b/)
  await page.emulateMedia({ colorScheme: "dark" })
  await expect(root).toHaveClass(/\bdark\b/)
})
