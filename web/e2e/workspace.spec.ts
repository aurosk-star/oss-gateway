import { expect, test } from "@playwright/test"

const fixture = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABAQMAAAAl21bKAAAAA1BMVEUAAACnej3aAAAACklEQVQI12NgAAAAAgAB4iG8MwAAAABJRU5ErkJggg==",
  "base64",
)

test("signs in, uploads, previews, copies and deletes an image", async ({ page, context }) => {
  const real = !!process.env.WEB_E2E_USERNAME
  const username = process.env.WEB_E2E_USERNAME ?? "gallery-user"
  const password = process.env.WEB_E2E_PASSWORD ?? "gallery-password"
  const publicImageURL = real ? process.env.WEB_E2E_IMAGE_URL : "https://example.com/example.png"
  const filename = `gallery-${Date.now()}.png`
  const image = {
    id: 1,
    filename,
    url: "/uploads/gallery.png",
    thumbnail: "/uploads/gallery-thumb.png",
    file_size: fixture.length,
    width: 1,
    height: 1,
    created_at: new Date().toISOString(),
  }

  if (!real) {
    let signedIn = false
    let stored = false
    await page.route("**/api/**", async (route) => {
      const { pathname } = new URL(route.request().url())
      const reply = (data: unknown, status = 200) =>
        route.fulfill({ status, json: { code: status, message: "ok", data } })

      switch (pathname) {
        case "/api/user/status":
          return signedIn ? reply({ id: 2, username }) : reply(null, 401)
        case "/api/settings/login":
          return reply({ verify_method: "none" })
        case "/api/login":
          expect(route.request().postDataJSON()).toEqual({ username, password })
          signedIn = true
          return reply({ user: { id: 2, username } })
        case "/api/uploadConfig":
          return reply({ max_upload_files: 5, max_file_size: 4096, allowed_types: ["image/png"] })
        case "/api/upload/images":
          expect(route.request().postData()).toContain('name="images[]"')
          stored = true
          return reply({ files: [{ ...image, success: true }], count: 1, failed_count: 0 })
        case "/api/images/url":
          expect(route.request().postDataJSON()).toEqual({ url: publicImageURL })
          return reply({ file: { ...image, success: true }, sync_targets: 0 })
        case "/api/logout":
          signedIn = false
          return reply(null)
        case "/api/images":
          return reply({ images: stored ? [image] : [], total: Number(stored), page: 1, total_pages: Number(stored) })
        case "/api/images/1":
          if (route.request().method() === "DELETE") {
            stored = false
            return reply(null)
          }
          return reply(image)
        default:
          return reply(null, 404)
      }
    })
    await page.route("**/uploads/**", (route) => route.fulfill({ contentType: "image/png", body: fixture }))
  }

  await context.grantPermissions(["clipboard-read", "clipboard-write"])
  await page.goto("/")
  await expect(page).toHaveURL(/\/login/)
  await page.getByLabel("用户名").fill(username)
  await page.getByLabel("密码", { exact: true }).fill(password)
  await page.getByRole("button", { name: "登录", exact: true }).click()
  await expect(page.getByRole("heading", { name: "上传", exact: true })).toBeVisible()

  await page.getByLabel("选择图片").setInputFiles({ name: filename, mimeType: "image/png", buffer: fixture })
  const [upload] = await Promise.all([
    page.waitForResponse((response) => new URL(response.url()).pathname === "/api/upload/images"),
    page.getByRole("button", { name: "开始上传" }).click(),
  ])
  const { data } = await upload.json()
  const storedFilename: string = data.files[0].filename
  await expect(page.getByText("已上传 1 张图片")).toBeVisible()
  await page.getByRole("link", { name: "图库", exact: true }).click()
  await page.getByRole("searchbox").fill(storedFilename)
  await page.getByRole("button", { name: "搜索" }).click()

  await page.getByRole("button", { name: `预览 ${storedFilename}` }).click()
  const dialog = page.getByRole("dialog")
  const preview = dialog.getByRole("img", { name: storedFilename })
  await expect(preview).toBeVisible()
  await expect.poll(() => preview.evaluate((element: HTMLImageElement) => element.naturalWidth)).toBeGreaterThan(0)
  await dialog.getByRole("button", { name: "复制链接" }).click()
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toContain("/uploads/")
  if (real) {
    const url = await page.evaluate(() => navigator.clipboard.readText())
    const head = await context.request.head(url)
    expect(head.status()).toBe(200)
    expect(head.headers()["content-type"]).toMatch(/^image\//)
    const range = await context.request.get(url, { headers: { Range: "bytes=0-3" } })
    expect(range.status()).toBe(206)
    expect((await range.body()).length).toBe(4)
  }
  await dialog.getByRole("button", { name: "关闭" }).click()

  await page.getByRole("button", { name: `删除 ${storedFilename}` }).click()
  await page.getByRole("alertdialog").getByRole("button", { name: "确认删除" }).click()
  await expect(page.getByText("没有匹配的图片")).toBeVisible()

  if (publicImageURL) {
    await page.getByRole("link", { name: "上传", exact: true }).click()
    await page.getByRole("tab", { name: "图片网址" }).click()
    await page.getByRole("textbox", { name: "图片网址" }).fill(publicImageURL)
    const [imported] = await Promise.all([
      page.waitForResponse((response) => new URL(response.url()).pathname === "/api/images/url"),
      page.getByRole("button", { name: "导入图片" }).click(),
    ])
    await expect(page.getByText("已上传 1 张图片")).toBeVisible()
    if (real) {
      const { data } = await imported.json()
      const deleted = await context.request.delete(`/api/images/${data.file.id}`)
      expect(deleted.status()).toBe(200)
    }
  }

  await page.getByRole("button", { name: "退出登录" }).click()
  await expect(page).toHaveURL(/\/login/)
  await page.goto("/gallery")
  await expect(page).toHaveURL(/\/login/)
})
