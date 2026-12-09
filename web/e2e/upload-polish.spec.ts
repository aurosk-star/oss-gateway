import { expect, test, type Page } from "@playwright/test"

async function openUpload(page: Page) {
  await page.route("**/api/user/status", (route) => route.fulfill({
    json: { code: 200, data: { id: 2, username: "upload-user" } },
  }))
  await page.route("**/api/uploadConfig", (route) => route.fulfill({
    json: { code: 200, data: { max_upload_files: 2, max_file_size: 4096, allowed_types: ["image/png"] } },
  }))
  await page.goto("/")
  await expect(page.getByRole("heading", { name: "上传", exact: true })).toBeVisible()
  await expect(page.getByRole("button", { name: "选择图片" })).toBeEnabled()
}

function pasteImage(page: Page, filename: string, bytes = 8, target = "body") {
  return page.locator(target).evaluate((element, { filename, bytes }) => {
    const data = new DataTransfer()
    data.items.add(new File([new Uint8Array(bytes)], filename, { type: "image/png" }))
    const event = new ClipboardEvent("paste", { bubbles: true, cancelable: true, clipboardData: data })
    return element.dispatchEvent(event)
  }, { filename, bytes })
}

test("pasted images join the existing queue under the file limits", async ({ page }) => {
  let requests = 0
  await page.route("**/api/upload/images", (route) => {
    requests++
    return route.abort()
  })
  await openUpload(page)
  await page.getByLabel("选择图片").setInputFiles({ name: "selected.png", mimeType: "image/png", buffer: Buffer.alloc(8) })

  const editable = "[contenteditable=true]"
  await page.evaluate(() => {
    const element = document.createElement("div")
    element.contentEditable = "true"
    document.body.append(element)
  })
  expect(await pasteImage(page, "editable.png", 8, editable)).toBe(true)
  await expect(page.getByText("editable.png", { exact: true })).toHaveCount(0)

  await pasteImage(page, "oversized.png", 4097)
  await expect(page.getByText(/oversized\.png 超过单文件上限/)).toBeVisible()
  await pasteImage(page, "pasted.png")
  await expect(page.getByRole("button", { name: "移除 pasted.png" })).toBeVisible()
  await pasteImage(page, "overflow.png")
  await expect(page.getByText("每批最多上传 2 张图片。")).toBeVisible()
  await expect(page.getByText("overflow.png", { exact: true })).toHaveCount(0)

  await page.getByRole("tab", { name: "图片网址" }).click()
  expect(await pasteImage(page, "url-mode.png")).toBe(true)
  await page.getByRole("tab", { name: "本地图片" }).click()
  await expect(page.getByRole("button", { name: "移除 pasted.png" })).toBeVisible()
  await expect(page.getByText("url-mode.png", { exact: true })).toHaveCount(0)
  expect(requests).toBe(0)
})

test("multipart reports transfer progress before processing and keeps failed files", async ({ page }) => {
  let finishResponse = () => {}
  const responseReady = new Promise<void>((resolve) => { finishResponse = resolve })
  await page.route("**/api/upload/images", async (route) => {
    expect(route.request().postData()).toContain('name="images[]"; filename="first.png"')
    expect(route.request().postData()).toContain('name="images[]"; filename="second.png"')
    await responseReady
    await route.fulfill({ json: { code: 200, data: {
      files: [
        { filename: "first.png", success: true },
        { filename: "second.png", success: false, message: "图片格式无效" },
      ],
      count: 1,
      failed_count: 1,
    } } })
  })
  await page.addInitScript(() => {
    const send = XMLHttpRequest.prototype.send
    XMLHttpRequest.prototype.send = function (body) {
      if (!(body instanceof FormData) || !body.has("images[]")) {
        send.call(this, body)
        return
      }
      // Hold the browser request until the test observes a partial transfer.
      this.upload.dispatchEvent(new ProgressEvent("progress", { lengthComputable: true, loaded: 25, total: 100 }))
      window.addEventListener("test:upload-continue", () => {
        send.call(this, body)
        // The intercepted response does not release the browser's upload event.
        this.upload.dispatchEvent(new ProgressEvent("load"))
      }, { once: true })
    }
  })
  await openUpload(page)
  await page.getByLabel("选择图片").setInputFiles(["first.png", "second.png"].map((name) => ({
    name, mimeType: "image/png", buffer: Buffer.alloc(8),
  })))

  try {
    await page.getByRole("button", { name: "开始上传" }).click()
    await expect(page.getByRole("progressbar", { name: "文件上传进度" })).toHaveAttribute("aria-valuenow", "25")
    await page.evaluate(() => window.dispatchEvent(new Event("test:upload-continue")))
    await expect(page.getByText("文件已传输，正在处理图片")).toBeVisible()
    await expect(page.getByText(/已上传 1 张图片/)).toHaveCount(0)
  } finally {
    finishResponse()
  }
  await expect(page.getByText("已上传 1 张图片，1 项失败")).toBeVisible()
  await expect(page.getByText("文件已传输，正在处理图片")).toHaveCount(0)
  await expect(page.getByRole("button", { name: "移除 first.png" })).toHaveCount(0)
  await expect(page.getByRole("button", { name: "移除 second.png" })).toBeVisible()
})
