import { expect, test } from "@playwright/test"

test("organizes a picture using folder and tag filters and retains the filter on reload", async ({ page }) => {
  let folders: { id: number; name: string; description: string; image_count: number }[] = []
  let folderID = 0
  let tagID = 0
  const tag = { id: 3, name: "素材" }
  const tags = [{ id: 0, name: "默认" }, tag]
  const image = {
    id: 8, filename: "cover.png", url: "/uploads/cover.png", thumbnail: "", width: 120, height: 80,
    file_size: 256, created_at: "2026-12-08T00:00:00Z",
  }
  await page.route("**/api/**", async (route) => {
    const request = route.request()
    const url = new URL(request.url())
    const reply = (data: unknown) => route.fulfill({ json: { code: 200, data } })
    switch (url.pathname) {
      case "/api/user/status": return reply({ id: 4, role: 3, permissions: ["tag:create"], username: "member" })
      case "/api/settings/login": return reply({ verify_method: "none" })
      case "/api/tags": {
        if (request.method() === "POST") {
          expect(request.postDataJSON()).toEqual({ name: "封面" })
          const created = { id: 4, name: "封面" }
          tags.push(created)
          return reply(created)
        }
        return reply({ total: tags.length, list: tags })
      }
      case "/api/folders": {
        if (request.method() === "POST") {
          const values = request.postDataJSON()
          expect(values).toEqual({ name: "项目", description: "封面素材" })
          const folder = { id: 5, ...values, image_count: 0 }
          folders = [folder]
          return reply(folder)
        }
        return reply({ folders, unfiled_count: folderID === 0 ? 1 : 0 })
      }
      case "/api/images/folder": {
        expect(request.method()).toBe("PUT")
        const destination = folderID === 0 ? 5 : 0
        expect(request.postDataJSON()).toEqual({ image_ids: [8], folder_id: destination })
        folderID = destination
        folders[0].image_count = destination === 5 ? 1 : 0
        return reply({ moved_count: 1 })
      }
      case "/api/images/tags":
        expect(request.method()).toBe("POST")
        expect(request.postDataJSON()).toEqual({ image_ids: [8], tag_id: 3 })
        tagID = 3
        return reply(null)
      case "/api/images": {
        const filtered = (url.searchParams.has("folder_id") && url.searchParams.get("folder_id") !== String(folderID))
          || (url.searchParams.has("tags") && url.searchParams.get("tags") !== String(tagID))
        return reply({ images: filtered ? [] : [{ ...image, folder_id: folderID, tags: tagID ? [tag] : [] }], total: filtered ? 0 : 1, total_pages: 1 })
      }
      default: return route.fulfill({ status: 404, json: { code: 404 } })
    }
  })

  await page.goto("/gallery")
  await page.getByRole("button", { name: "管理分类" }).click()
  const manager = page.getByRole("dialog", { name: "管理分类" })
  await manager.getByRole("button", { name: "新建文件夹" }).click()
  await manager.getByLabel("文件夹名称").fill("项目")
  await manager.getByLabel("说明").fill("封面素材")
  await manager.getByRole("button", { name: "保存文件夹" }).click()
  await expect(manager.getByRole("status")).toHaveText("已保存")
  await manager.getByRole("tab", { name: "标签" }).click()
  await manager.getByRole("button", { name: "新建标签" }).click()
  await manager.getByLabel("标签名称").fill("封面")
  await manager.getByRole("button", { name: "保存标签" }).click()
  await expect(manager.getByRole("list", { name: "标签列表" })).toContainText("封面")
  await expect(manager.getByRole("button", { name: "删除 封面" })).toHaveCount(0)
  await page.keyboard.press("Escape")
  await expect(manager).toBeHidden()

  await page.getByRole("button", { name: "预览 cover.png" }).click()
  await page.getByRole("button", { name: "整理图片" }).click()
  const editor = page.getByRole("dialog", { name: "整理图片" })
  await editor.getByRole("combobox", { name: "目标文件夹" }).click()
  await page.getByRole("option", { name: "项目" }).click()
  await editor.getByRole("button", { name: "移动图片" }).click()
  await expect(editor.getByRole("status")).toHaveText("图片已移动")
  await editor.getByRole("button", { name: "更新标签" }).click()
  await expect(editor.getByRole("status")).toHaveText("标签已更新")
  await editor.getByRole("button", { name: "完成" }).click()
  await page.getByRole("button", { name: "关闭", exact: true }).click()

  await page.getByRole("combobox", { name: "文件夹", exact: true }).click()
  await page.getByRole("option", { name: "项目", exact: true }).click()
  await page.getByRole("combobox", { name: "标签", exact: true }).click()
  await page.getByRole("option", { name: "素材", exact: true }).click()
  await page.reload()
  await expect(page).toHaveURL(/folder=5.*tag=3/)
  await expect(page.getByRole("button", { name: "预览 cover.png" })).toBeVisible()
  await page.getByRole("button", { name: "预览 cover.png" }).click()
  await page.getByRole("button", { name: "整理图片" }).click()
  await editor.getByRole("combobox", { name: "目标文件夹" }).click()
  await page.getByRole("option", { name: "未归档" }).click()
  await editor.getByRole("button", { name: "移动图片" }).click()
  await expect(editor).toBeHidden()
  await expect(page.getByText("没有匹配的图片")).toBeVisible()
  await expect(page.getByRole("status", { name: "" }).filter({ hasText: "图片已移动" })).toBeVisible()
})
