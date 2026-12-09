# OSS Gateway Web

`web/` 使用 Bun、React、TanStack Start 和 shadcn/ui。页面使用 Go API 的 HttpOnly 会话 Cookie。上传支持拖放、粘贴入队、URL 导入和传输进度。图库支持文件夹与标签、预览、批量整理、复制链接和删除。工作台可选浅色、深色或跟随系统。

## 本地开发

先从仓库根目录启动 PostgreSQL 和 Go API。

```sh
make infra-up
APP_URL=http://127.0.0.1:14327 make api-dev
```

在 `web/` 执行以下命令，然后打开 `http://127.0.0.1:14327`。

```sh
bun install --frozen-lockfile
bun run dev
```

Vite 默认将 `/api` 和 `/uploads` 转发到 `http://127.0.0.1:18473`。可通过 `API_ORIGIN` 指定另一台 API 服务，并将 Go 的 `APP_URL` 设置为浏览器访问的 Web 地址。

## 运行构建产物

```sh
bun run build
API_ORIGIN=http://127.0.0.1:18473 bun run start
```

Bun 提供 TanStack Start 页面和静态资源，并向 Go 转发 `/api` 和 `/uploads`。可用 `HOST` 和 `PORT` 设置监听地址和端口，默认 `127.0.0.1:14327`。部署时使用站点的 HTTPS 地址作为 Go 的 `APP_URL`，让浏览器接受安全会话 Cookie 并启用 Clipboard API。

Go 的 `APP_URLS` 支持逗号分隔的完整站点来源，各地址需使用相同协议，首项用于外部登录回调和绝对链接。单站点用 `APP_URL` 即可。代理与部署配置见根目录的 [.env.example](../.env.example)。

API 信任 Bun 转发的来源和客户端 IP 时，将 Bun 的直连地址加入 Go 的 `TRUSTED_PROXIES`。若还在 Bun 上游终止 TLS，为 Bun 设置 `WEB_TRUSTED_PROXY` 为该边缘代理的直连 IP。边缘代理须覆盖 `X-Forwarded-Host`、`X-Forwarded-Proto` 和 `X-Forwarded-For`，其中 `X-Forwarded-For` 传递单一客户端 IP。

## 验证

```sh
bun run typecheck
bunx playwright install chromium
bun run test:e2e
```

默认浏览器测试使用模拟 API。要验证真实 API，启动构建后的 Web，使用测试账号运行同一套用例。可选的 `WEB_E2E_IMAGE_URL` 需指向一张公开可下载的测试图片。

```sh
WEB_E2E_BASE_URL=http://127.0.0.1:14327 \
  WEB_E2E_USERNAME="<测试账号>" \
  WEB_E2E_PASSWORD="<测试密码>" \
  bun run test:e2e
```
