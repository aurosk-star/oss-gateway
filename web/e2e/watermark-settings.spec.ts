import { expect, test } from "@playwright/test"

test("saves watermark settings together without clearing an upload limit draft", async ({ page }) => {
  const settings = {
    default_storage: 1,
    save_webp: false,
    max_upload_files: 10,
    watermark_enable: false,
    watermark_text: "OSS Gateway",
    watermark_size: 10,
    watermark_color: "#000000",
    watermark_opac: 0.5,
    watermark_pos: "bottom-right",
  }
  const updates: unknown[] = []
  await page.route("**/api/**", (route) => {
    const request = route.request()
    switch (new URL(request.url()).pathname) {
      case "/api/user/status":
        return route.fulfill({ json: { code: 200, data: { id: 1, username: "admin", role: 1, permissions: ["setting:list", "setting:image"] } } })
      case "/api/settings/get":
        return route.fulfill({ json: {
          code: 200,
          data: settings,
          writable_fields: Object.keys(settings),
          setting_field_metadata: { watermark_size: { type: "integer", min: 1, max: 10 }, watermark_opac: { type: "number", min: 0, max: 1 } },
        } })
      case "/api/settings/update": {
        const { changes } = request.postDataJSON()
        updates.push(changes)
        Object.assign(settings, changes)
        return route.fulfill({ json: { code: 200, data: null } })
      }
      default:
        return route.fulfill({ json: { code: 200, data: {} } })
    }
  })
  await page.goto("/settings?section=upload")
  const section = page.getByRole("region", { name: "上传与图片" })
  const storage = section.getByRole("form", { name: "存储" })
  const processing = section.getByRole("form", { name: "图片处理" })
  const watermark = section.getByRole("form", { name: "图片水印" })
  const limits = section.getByRole("form", { name: "上传限制" })
  await expect(storage.getByRole("spinbutton", { name: "默认存储源 ID" })).toHaveValue("1")
  await expect(processing.getByRole("combobox", { name: "转换为 WebP" })).toBeVisible()
  const batchSize = limits.getByRole("spinbutton", { name: "单批文件数" })
  await batchSize.fill("15")

  const enabled = watermark.getByRole("combobox", { name: "启用默认图片水印" })
  await enabled.click()
  await page.getByRole("option", { name: "启用", exact: true }).click()
  await watermark.getByRole("textbox", { name: "水印文字" }).fill("图片来源")
  await watermark.getByRole("spinbutton", { name: /水印字号/ }).fill("6")
  await watermark.getByRole("textbox", { name: "水印颜色" }).fill("#e73c25")
  await watermark.getByRole("spinbutton", { name: /水印不透明度/ }).fill("0.75")
  await watermark.getByRole("combobox", { name: "水印位置" }).click()
  await page.getByRole("option", { name: "左上角" }).click()
  await watermark.getByRole("button", { name: "保存设置" }).click()
  await expect(watermark.getByRole("status")).toHaveText("已保存。")
  expect(updates).toEqual([{
    watermark_enable: true,
    watermark_text: "图片来源",
    watermark_size: 6,
    watermark_color: "#e73c25",
    watermark_opac: 0.75,
    watermark_pos: "top-left",
  }])
  await expect(batchSize).toHaveValue("15")
  await limits.getByRole("button", { name: "保存设置" }).click()
  await expect(limits.getByRole("status")).toHaveText("已保存。")
  expect(updates[1]).toEqual({ max_upload_files: 15 })
  await page.reload()
  await expect(enabled).toContainText("启用")
  await expect(watermark.getByRole("spinbutton", { name: /水印不透明度/ })).toHaveValue("0.75")
  await expect(batchSize).toHaveValue("15")
})
