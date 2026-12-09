import { expect, test } from "@playwright/test"

test("selects image and file MIME types, including existing custom types", async ({ page }) => {
  const settings: Record<string, string> = {
    allowed_types: "image/jpeg,image/png",
    file_upload_allowed_types: "application/pdf,video/*,application/x-custom",
  }
  const updates: Record<string, string | number>[] = []
  const initialSize = 1024
  const dataSettings = { ...settings, file_upload_max_size: initialSize }
  await page.route("**/api/**", (route) => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    if (path === "/api/settings/update") {
      const { changes: update } = request.postDataJSON() as { changes: Record<string, string | number> }
      updates.push(update)
      Object.assign(dataSettings, update)
    }
    const data = path === "/api/user/status" ? { id: 1, username: "admin", role: 1, permissions: ["setting:list", "setting:upload"] }
      : path === "/api/settings/get" ? dataSettings : {}
    return route.fulfill({ json: { code: 200, data, writable_fields: Object.keys(dataSettings) } })
  })

  await page.goto("/settings?section=upload")
  const images = page.getByRole("region", { name: "上传与图片" })
  const imageSelect = images.getByRole("combobox", { name: "允许的图片类型" })
  await expect(page.getByRole("listbox")).toBeHidden()
  await imageSelect.press("Enter")
  const imageOptions = page.getByRole("listbox")
  await expect(imageOptions).toHaveAttribute("aria-multiselectable", "true")
  await expect(imageOptions.getByRole("option", { name: "JPEG", selected: true })).toBeVisible()
  await imageOptions.getByRole("option", { name: "PNG" }).click()
  await imageOptions.getByRole("option", { name: "WebP" }).press("Space")
  await expect(imageOptions.getByRole("option", { name: "WebP", selected: true })).toBeVisible()
  await page.keyboard.press("Escape")
  await images.getByRole("button", { name: "保存设置" }).click()
  await expect.poll(() => updates[0]).toEqual({ allowed_types: "image/jpeg,image/webp" })
  await page.reload()
  await imageSelect.click()
  await expect(imageOptions.getByRole("option", { name: "WebP", selected: true })).toBeVisible()
  await expect(imageOptions.getByRole("option", { name: "PNG", selected: false })).toBeVisible()
  await page.keyboard.press("Escape")

  await page.getByRole("navigation", { name: "主导航" }).getByRole("link", { name: "文件库" }).click()
  const files = page.getByRole("region", { name: "文件库" })
  const size = files.getByRole("spinbutton", { name: "单个文件大小上限（字节）" })
  const fileSelect = files.getByRole("combobox", { name: "允许的文件类型" })
  const fileOptions = page.getByRole("listbox")
  await fileSelect.click()
  await expect(fileOptions.getByRole("option", { name: "application/x-custom", selected: true })).toBeVisible()
  const zip = fileOptions.getByRole("option", { name: "ZIP", exact: true, selected: true })
  await fileOptions.getByRole("option", { name: "ZIP", exact: true }).click()
  await expect(zip).toBeVisible()
  const markdown = fileOptions.getByRole("option", { name: "Markdown (.md)", exact: true })
  await markdown.click()
  await expect(markdown).toHaveAttribute("aria-selected", "true")
  await page.keyboard.press("Escape")
  await size.fill("2048")
  await files.getByRole("button", { name: "保存设置" }).click()
  await expect.poll(() => updates[1]?.file_upload_max_size).toEqual(2048)
  expect(String(updates[1].file_upload_allowed_types).split(",").sort()).toEqual(["application/pdf", "application/x-custom", "application/zip", "text/markdown", "video/*"])
  await fileSelect.click()
  const all = fileOptions.getByRole("option", { name: "所有文件类型" })
  await all.click()
  const gzip = fileOptions.getByRole("option", { name: "GZIP", exact: true })
  await expect(gzip).toBeDisabled()
  await expect(gzip).toHaveAttribute("aria-selected", "true")
  await all.click()
  await expect(gzip).toHaveAttribute("aria-selected", "false")
  await expect(zip).toBeVisible()
  await all.click()
  await page.keyboard.press("Escape")
  await files.getByRole("button", { name: "保存设置" }).click()
  await expect.poll(() => updates[2]).toEqual({ file_upload_allowed_types: "*" })
  await page.reload()
  await expect(size).toHaveValue("2048")
  await expect(fileSelect).toContainText("所有文件类型")
  await fileSelect.click()
  await expect(all).toHaveAttribute("aria-selected", "true")
})
