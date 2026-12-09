import { expect, test } from "@playwright/test"

test("shows scheduled storage check results and lets users inspect a failed interval", async ({ page }) => {
  await page.route("**/api/**", (route) => {
    const path = new URL(route.request().url()).pathname
    const data = path === "/api/user/status" ? { id: 1, username: "admin", role: 1, isSuperAdmin: true }
      : path === "/api/buckets/health" ? {
        interval_seconds: 300, slots: 60, window_start: "2026-12-08T08:05:00Z", window_end: "2026-12-08T13:00:00Z",
        buckets: [
          { id: 2, name: "对象存储", type: "s3", status: "failed", success_rate: 50, p50_ms: 240, checks: [
            { slot: "2026-12-08T12:55:00Z", checked_at: "2026-12-08T12:55:00Z", success: true, duration_ms: 240 },
            { slot: "2026-12-08T13:00:00Z", checked_at: "2026-12-08T13:00:01Z", success: false, duration_ms: 1020, message: "找不到存储桶" },
          ] },
          { id: 3, name: "离线备份", type: "webdav", status: "paused", success_rate: null, p50_ms: null, checks: [] },
        ],
      } : path === "/api/admin/storage-assignments" ? { roles: [], buckets: [], can_edit: false } : []
    return route.fulfill({ json: { code: 200, data } })
  })
  await page.goto("/storage")
  const monitor = page.getByRole("region", { name: "存储健康监控" })
  const failed = monitor.getByRole("row", { name: /对象存储/ })
  await expect(failed.getByText("异常", { exact: true })).toBeVisible()
  await expect(failed.getByText("50%", { exact: true })).toBeVisible()
  await expect(failed.getByText("240 ms", { exact: true })).toBeVisible()
  await expect(monitor.getByRole("row", { name: /离线备份/ }).getByText("已暂停")).toBeVisible()
  await failed.getByRole("button", { name: /检测失败/ }).click()
  await expect(page.getByRole("dialog")).toContainText("找不到存储桶")
})
