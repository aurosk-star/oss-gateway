# OneImg 新版 API 契约基线

上游 OneImg 的路由注册源码是本文件的 API 兼容参考。本表按公开的 OneImg 接口契约和对象港当前实现逐项记录兼容差异。

阶段 6 复核至上游 `6d4a085`，这 79 条路由的注册文件未变。WebDAV、前端和发布差异以本仓库当前实现、部署说明和客户端矩阵为准。

- 共 79 条显式 API，其中 11 条在本地基线注册，另外 4 条在备份注册，其余 64 条在起点待接入。阶段 3 的本地图片、图库、文件夹和标签接口已在重写分支接入。
- 普通受保护路由允许浏览器会话，权限码或角色门叠加在会话认证上。受限凭据只允许表内列出的 scope，Service 仍需核对资源归属、桶权限和额度。匿名登出使用可选会话。R2 直传只允许符合条件的登录用户。
- 表内阶段对应对象港实现的交付验收。每条在所属阶段验证方法、状态码、请求字段、响应包络和授权。涉及副作用的接口还验证数据库或存储结果。用户列表的身份字段与管理权限在阶段 2 对齐，配额和存储摘要在阶段 4 验收。

[上游路由](https://github.com/onexru/oneimg/blob/b8e7b39/backend/routes/routes.go) · [认证与 scope](https://github.com/onexru/oneimg/blob/b8e7b39/backend/middlewares/AuthMiddleware.go)

## 已识别的兼容差异

| 契约 | 上游与当前实现的差异 | 验证方式 |
|---|---|---|
| 密码、访客与状态 | 上游密码登录只通过 HttpOnly `oneimg-session` 交付会话凭据，JSON 包含 `data.user`。访客通过 `action=guest` 进入，以独立 Cookie 恢复稳定身份，并返回 `guest_recovered` 等字段。本地登录曾在 JSON 返回 Token，且基线访客登录依赖旧指纹。状态接口需补齐新版别名、权限和认证方式。 | HTTP 契约与两次浏览器登录，检查 Cookie、恢复行为、登录响应和状态字段。 |
| 登出与 Token | 上游只注册 `POST /api/logout`。本地额外注册 GET。上游接受 Bearer 和 `oneimg_token=`，按 scope、有效期与撤销状态判定。本地基线状态接口仅处理旧头。 | POST 登出和凭据撤销走集成测试。GET 登出按旧写入方法列为待确认兼容项。保留上游两种请求头，验证 401、403 和授权后的实际资源访问。 |
| 凭据旧别名 | 上游 README 和 scope 白名单列有 `POST /api/images/upload`，当前路由源码只有 `/api/upload`、`/api/upload/images` 和 `/api/images/url` 等。 | 基线按路由源码记录别名为 404。有调用记录时再单独确认兼容承诺。 |
| OIDC/CAS | 四条备份路由均已接到新入口。目标为 302 返回上游 `/login` 查询参数、签名流程 Cookie、单次 state 和新会话。删除绑定账号时需解绑并保留禁用身份，同时撤销会话和凭据。 | 模拟 IdP 覆盖启动、成功、错误、重复回调和删除，真实 IdP 联调单列。 |
| 验证与响应 | 登录设置需公开 `verify_method`、`turnstile_site_key` 及外部认证可用状态。Turnstile 配置异常时登录和注册携带 `verify_fallback`。标准包络是 `code/message/data`，接口专有错误和字段按实际处理器验收。 | 验证成功、缺少参数、认证失败、验证服务回退与旧客户端解析。 |
| 图片上传与删除 | 上传接口包含单文件、批量和 URL 入口，保留上传字段、成功地址、逐项失败原因与配额结果。批量删除接收 `ids` 并返回 `deleted`、`failed` 和计数。 | 契约测试覆盖单项成功、部分失败、全部失败、拒绝访问，集成测试校验实际对象、元数据和用量。 |
| R2 直传 | 上游的任务接口含临时上传 URL、`error_code` 与 `retryable`。重写拟同时应用账号配额和桶容量。 | 验证任务各状态、对象过期、取消和补偿，包含普通上传与直传竞争同一账号额度。 |

## 图片公开交付

阶段 3 验证本地原图与缩略图 URL、GET/HEAD、有效 Range 的 206 和无效 Range 的 416。已知图片的其他方法返回 405 和 `Allow: GET, HEAD`。删除中返回 410，缺失 `/uploads/...` 路径返回 404 JSON 且无 SPA 回退。检查媒体类型、缓存头和下载行为。本地加密图片在交付时解密。阶段 4 增加远端副本切换、本地回退、水印与符合条件的 R2 CDN 交付。

### 阶段 4 R2 直传与 CDN

关闭多存储同步时，普通上传支持选择有权限的远端桶。开启同步时，普通上传发布到本地，并按授权排入远端副本任务。`/api/uploadConfig` 返回主桶、同步目标和可直传的 R2 桶。普通远端上传在写入前预留桶容量，图片记录按逻辑大小结算账号用量，副本按实际存储字节结算桶用量。

在 Cloudflare R2 测试桶上配置允许 Web 站点 Origin 和 `PUT` 的 CORS 规则，并允许签名请求所需的请求头。对临时键前缀 `direct/` 单独配置对象生命周期，例如写入 1 天后过期。对象存储可能在应用完成取消或超时清理后才收到已经开始的 PUT。生命周期规则负责回收这些迟到对象，已发布的图片键位于 `uploads/direct/`。

用 Chromium 确认浏览器直接向 R2 发出签名 PUT，确认后通过稳定链接读取原图和缩略图。配置公开 CDN 或签名代理后，分别检查 GET、HEAD、Range、禁用桶切回可用副本，以及加密、防盗链或动态水印时由应用交付。MinIO 已通过签名 PUT、发布、Range 和删除验证，真实 Cloudflare R2 与 CDN 自定义域仍待联调。Telegram 若在创建消息后、返回的消息 ID 落库前中断，后台无法按对象键找回该消息。普通远端上传会保留上传记录和容量预留，需结合日志中的上传 ID 和目标聊天核对。

[上游代理](https://github.com/onexru/oneimg/blob/b8e7b39/backend/controllers/images/Proxy.go) · [上游图片响应](https://github.com/onexru/oneimg/blob/b8e7b39/backend/controllers/images/ImageServe.go)

## 基线复测

分别从 `0899543` 和 `4925854` 解包源码，使用两套独立临时 PostgreSQL 数据库运行 `make test` 和 `make test-integration`，两个版本均通过。两版本的源码快照和临时测试库已清理。真实 OIDC/CAS 提供方尚未联调。

## 阶段 5 兼容行为

- 统计使用 PostgreSQL。所有时段、格式、大小分布和最近上传都应用同一账号范围，排除正在删除的图片。管理员可查看全站统计。版本查询需要管理员或 `setting:list`，仅 `check=1` 触发缓存的上游查询。
- 公开随机图默认关闭。开启后按用户和标签范围筛选，标签 ID `0` 表示无标签图片。JSON 地址使用主站 Origin，图片模式沿用公开图片交付、缓存和防盗链策略。
- `APP_URLS` 可配置多个完全匹配的 Origin，包含协议和端口。各来源使用相同协议，首项用于外部认证发起、回调和绝对链接。显式信任的反向代理可提供转发来源，浏览器跨来源写入返回 403。无 Origin 的 API 客户端仍走授权检查。
- `DEMO_MODE=true` 允许浏览、密码或游客登录、登出和验证。禁止注册、站点及数据修改和可能创建账号的外部登录。
- 设置查询返回 `writable_fields`。默认及游客存储只可指向已启用的桶，仍被引用的桶无法删除。

## 79 条 API

| 方法 | 路径 | 上游权限门 | API Token scope | 重写入口 | 验收阶段 |
| --- | --- | --- | --- | --- | --- |
| POST | `/api/login` | `public` | — | 重写已接入 | 2 |
| POST | `/api/register` | `public` | — | 重写已接入 | 2 |
| POST | `/api/logout` | `optional-session` | — | 重写已接入 | 2 |
| GET | `/api/settings/login` | `public` | — | 重写已接入 | 2 |
| GET | `/api/settings/seo` | `public` | — | 重写已接入 | 2 |
| POST | `/api/verify/cappow/challenge` | `public` | — | 重写已接入 | 2 |
| POST | `/api/verify/cappow/redeem` | `public` | — | 重写已接入 | 2 |
| GET | `/api/images/random` | `public` | — | 重写已接入 | 5 |
| GET | `/api/auth/oidc/login` | `public` | — | 重写已接入 | 2 |
| GET | `/api/auth/oidc/callback` | `public` | — | 重写已接入 | 2 |
| GET | `/api/auth/cas/login` | `public` | — | 重写已接入 | 2 |
| GET | `/api/auth/cas/callback` | `public` | — | 重写已接入 | 2 |
| GET | `/api/user/status` | `session` | image:read | 重写已接入 | 2 |
| GET | `/api/uploadConfig` | `session` | image:read | 重写已接入 | 3 |
| GET | `/api/system/version` | `session` | — | 重写已接入 | 5 |
| GET | `/api/stats/dashboard` | `session` | — | 重写已接入 | 5 |
| GET | `/api/stats/images` | `session` | — | 重写已接入 | 5 |
| GET | `/api/folders` | `session` | — | 重写已接入 | 3 |
| POST | `/api/folders` | `session` | — | 重写已接入 | 3 |
| PUT | `/api/folders/:id` | `session` | — | 重写已接入 | 3 |
| DELETE | `/api/folders/:id` | `session` | — | 重写已接入 | 3 |
| PUT | `/api/images/folder` | `session` | — | 重写已接入 | 3 |
| GET | `/api/tags` | `session` | image:read | 重写已接入 | 3 |
| GET | `/api/buckets/list` | `session` | image:read | 重写已接入 | 3 |
| POST | `/api/upload` | `session` | upload:write | 重写已接入 | 3 |
| POST | `/api/upload/images` | `session` | upload:write | 重写已接入 | 3 |
| POST | `/api/uploads/direct` | `direct` | — | 重写已接入 | 4 |
| GET | `/api/uploads/direct` | `direct` | — | 重写已接入 | 4 |
| GET | `/api/uploads/direct/:id` | `direct` | — | 重写已接入 | 4 |
| POST | `/api/uploads/direct/:id/sign` | `direct` | — | 重写已接入 | 4 |
| POST | `/api/uploads/direct/:id/complete` | `direct` | — | 重写已接入 | 4 |
| POST | `/api/uploads/direct/:id/fallback` | `direct` | — | 重写已接入 | 4 |
| POST | `/api/uploads/direct/:id/retry` | `direct` | — | 重写已接入 | 4 |
| DELETE | `/api/uploads/direct/:id` | `direct` | — | 重写已接入 | 4 |
| DELETE | `/api/images/:id` | `session` | image:delete | 重写已接入 | 3 |
| POST | `/api/images/batch-delete` | `session` | image:delete | 重写已接入 | 3 |
| GET | `/api/images` | `session` | image:read | 重写已接入 | 3 |
| GET | `/api/admin/images` | `admin` | — | 重写已接入 | 3 |
| GET | `/api/images/:id` | `session` | image:read | 重写已接入 | 3 |
| POST | `/api/images/tag` | `session` | — | 重写已接入 | 3 |
| DELETE | `/api/images/tag` | `session` | — | 重写已接入 | 3 |
| DELETE | `/api/images/tags` | `session` | — | 重写已接入 | 3 |
| POST | `/api/images/tags` | `session` | — | 重写已接入 | 3 |
| PUT | `/api/images/access-source` | `session` | — | 重写已接入 | 4 |
| PUT | `/api/images/:id/access-source` | `session` | — | 重写已接入 | 4 |
| POST | `/api/images/url` | `session` | upload:write | 重写已接入 | 3 |
| POST | `/api/tags` | `tag:create` | — | 重写已接入 | 3 |
| PUT | `/api/tags/:id` | `tag:update` | — | 重写已接入 | 3 |
| DELETE | `/api/tags/:id` | `tag:delete` | — | 重写已接入 | 3 |
| GET | `/api/buckets` | `storage:create 或 storage:update 或 storage:delete` | — | 重写已接入 | 4 |
| POST | `/api/buckets` | `storage:create` | — | 重写已接入 | 4 |
| POST | `/api/buckets/test` | `storage:create 或 storage:update` | — | 重写已接入 | 4 |
| POST | `/api/buckets/update/:id` | `storage:update` | — | 重写已接入 | 4 |
| PUT | `/api/buckets/:id/enabled` | `storage:update` | — | 重写已接入 | 4 |
| DELETE | `/api/buckets/:id` | `storage:delete` | — | 重写已接入 | 4 |
| DELETE | `/api/account/sessions/:id` | `session` | — | 重写已接入 | 2 |
| POST | `/api/account/change` | `session` | — | 重写已接入 | 2 |
| GET | `/api/account/sessions` | `session` | — | 重写已接入 | 2 |
| GET | `/api/account/login-history` | `session` | — | 重写已接入 | 2 |
| POST | `/api/account/sessions/revoke` | `session` | — | 重写已接入 | 2 |
| POST | `/api/sessions/clear` | `setting:security` | — | 重写已接入 | 2 |
| GET | `/api/users` | `admin` | — | 重写已接入 | 2 |
| GET | `/api/admin/access-policy` | `admin` | — | 重写已接入 | 2 |
| GET | `/api/admin/storage-assignments` | `admin` | — | 重写已接入 | 4 |
| PUT | `/api/admin/storage-assignments/:role` | `admin` | — | 重写已接入 | 4 |
| POST | `/api/users/Add` | `user:create` | — | 重写已接入 | 2 |
| DELETE | `/api/users/:id` | `user:delete` | — | 重写已接入 | 2 |
| POST | `/api/users/updateRole` | `user:role:update` | — | 重写已接入 | 2 |
| POST | `/api/users/resetPassword/:id` | `user:password:reset` | — | 重写已接入 | 2 |
| POST | `/api/users/updatePermission/:id` | `user:permission:update` | — | 重写已接入 | 2 |
| POST | `/api/users/quota/:id` | `setting:*` | — | 重写已接入 | 2 |
| GET | `/api/settings/get` | `setting:list` | — | 重写已接入 | 2 |
| POST | `/api/settings/get` | `setting:list` | — | 重写已接入 | 2 |
| POST | `/api/settings/regenerate` | `setting:api` | — | 重写已接入 | 2 |
| POST | `/api/settings/api-credential/expiry` | `setting:api` | — | 重写已接入 | 2 |
| POST | `/api/settings/renew_session` | `session` | — | 重写已接入 | 2 |
| POST | `/api/settings/update` | `controller-policy` | — | 重写已接入 | 2 |
| GET | `/api/settings/randomGraph` | `setting:api` | — | 重写已接入 | 5 |
| POST | `/api/settings/randomGraph` | `setting:api` | — | 重写已接入 | 5 |
