<p align="center">
  <img src="docs/assets/object-harbor-logo.svg" alt="对象港 · OSS Gateway" width="128">
</p>

<h1 align="center">对象港 · OSS Gateway</h1>

<p align="center">自托管对象存储网关 · 私有文件库 · 图床</p>

<p align="center">
  <a href="https://github.com/aurosk-star/oss-gateway/releases"><img alt="最新发行版本" src="https://img.shields.io/github/v/release/aurosk-star/oss-gateway"></a>
  <a href="https://github.com/aurosk-star/oss-gateway/actions/workflows/verify.yaml"><img alt="CI" src="https://github.com/aurosk-star/oss-gateway/actions/workflows/verify.yaml/badge.svg?branch=main"></a>
  <a href="LICENSE"><img alt="Apache 2.0" src="https://img.shields.io/badge/license-Apache%202.0-blue"></a>
</p>

对象港（Object Harbor）是面向个人、团队和自托管服务的统一存储平台。通过独立的 S3 兼容端点连接应用和同步工具，通过浏览器管理私有文件、分享文档和整理图片，也可以将已有的 S3、Cloudflare R2 等存储服务接入同一管理界面。图床接口兼容 OneImg，支持 PicGo 等现有客户端。

[快速安装](#快速安装) · [核心功能](#核心功能) · [客户端与-api](#客户端与-api) · [Docker 部署](#docker-部署) · [本地开发](#本地开发)

## 快速安装

在已安装 Docker、Docker Compose v2、Bash、curl、OpenSSL 和 `flock` 的 Linux 主机执行以下命令。

```bash
bash <(curl -fsSL https://github.com/aurosk-star/oss-gateway/releases/download/v0.3.0/deploy.sh)
```

安装向导支持中文和 English，可设置安装目录、Web 访问地址和 S3 监听。部署完成后访问 `http://127.0.0.1:14327`（默认地址），使用管理员账号 `admin` 以及安装目录 `release.env` 中的 `DEFAULT_ADMIN_PASSWORD` 登录。发布镜像支持 Linux amd64 和 arm64。更多选项见 [Docker 部署](#docker-部署)。

## 核心功能

### S3 兼容对象存储

- **独立 S3 端点**支持 AWS Signature Version 4 请求签名、路径式寻址、逻辑桶隔离、对象前缀列表和分页查询。
- **对象读写**支持 PUT、GET、HEAD、单段 Range 下载、同键覆盖、单个和批量删除，以及同桶服务端复制。
- **分片上传**支持创建上传任务、上传或重传分片、列出分片、完成及取消上传。未完成的任务可在服务重启后继续，过期暂存数据由后台清理。
- **临时访问**支持 GET 和 HEAD 预签名链接，最长有效期为 7 天，并受桶状态及凭据吊销约束。
- **桶级凭据**独立签发 Access Key ID 和 Secret Access Key，可选择仅读取、读写或读写删除权限。轮转后旧密钥失效，新密钥只在签发或轮转时显示一次。
- **统一对象管理**通过 Web 界面创建逻辑桶并绑定底层存储源，同账号的 S3 对象会出现在私有文件库中，可直接下载和分享。

当前单对象（包含分片合并后的对象）大小上限为 128 MiB，默认文件上传限制为 64 MiB。上传受站点 MIME 策略、账号配额和存储容量限制。客户端须使用路径式寻址和 `us-east-1` 区域。当前兼容范围详见 [S3 API 契约](docs/contracts/object-harbor-s3.openapi.yaml) 和 [客户端接入](docs/contracts/object-harbor-clients.md)。

### 私有文件库

- 登录用户可以上传、查看、下载和删除自己的文件，支持由管理员授予文件上传权限。
- 允许配置文件 MIME 类型、单文件大小限制和用户配额，适用于文档、Markdown、归档和其他获准的文件类型。
- 为文件创建有效期为 1 分钟至 30 天的分享链接，接收者可通过链接下载文件。文件所有者可以提前撤销分享，删除文件时相应链接失效。
- 私有文件采用分段认证加密进行存储，上传和下载采用流式处理，并支持单段 HTTP Range 范围读取。
- 可在授权的本地、S3、R2、WebDAV、FTP 或 Telegram 存储源中选择文件保存位置。

### 图床与图片管理

- **上传方式**包括本地图片批量上传、通过公网图片 URL 导入和 Cloudflare R2 直传。R2 直传任务支持状态查询、取消、重试和回退上传。
- **图片处理**支持生成缩略图、图片压缩、转换 WebP，以及可配置文字、颜色、位置、字号和透明度的水印。
- **图库整理**支持文件夹、标签、名称搜索、筛选、查看原图、复制图片链接和批量操作。
- **图片分发**支持公开图片链接、随机图 API、按用户和标签限定随机图范围、Referer 防盗链，以及为支持的存储源配置公开访问地址。
- **多存储同步**支持图片上传后的副本复制、后台重试和访问源切换。
- **客户端兼容**提供 OneImg 兼容的单图及批量上传、URL 导入、图片查询和删除接口，支持从 PicGo、Typora 等工具上传图片。

### 多后端存储管理

存储源代表实际的数据保存位置，S3 逻辑桶代表对客户端开放的对象命名空间。多个逻辑桶可以绑定同一个存储源，创建时确定的绑定关系会被保留。

| 存储后端 | 图床 | 私有文件库 | S3 逻辑桶 |
| --- | :---: | :---: | :---: |
| 本地磁盘 | ✓ | ✓ | ✓ |
| S3 兼容服务（如 MinIO） | ✓ | ✓ | ✓ |
| Cloudflare R2 | ✓ | ✓ | ✓ |
| WebDAV | ✓ | ✓ | ✓ |
| FTP | ✓ | ✓ | ✓ |
| Telegram | ✓ | ✓ | ✓ |

WebDAV 和 FTP 的 S3 逻辑桶支持，以及 Telegram 的私有文件和 S3 支持，从 v0.2.0 起可用。Telegram 将私有文件和 S3 对象的密文分成不超过 16 MiB 的文档。超过平台的消息删除时限后，删除操作会撤销对象港的访问并释放配额，Telegram 可能保留密文。[Telegram Bot API](https://core.telegram.org/bots/api#deletemessage)

管理界面提供存储源新增、编辑、连接测试、启停、容量设置和使用量查看。管理员可以指定默认存储源、游客存储源以及按角色或账号分配可用存储源。后台定期检查存储连接，并展示健康状态和历史检查结果。

### 账号、权限与站点运营

- **账号管理**支持注册开关、游客访问、用户创建、角色和细粒度权限设置、账号配额及密码重置。
- **身份认证**支持本地账号、OIDC（OpenID Connect）及 CAS 单点登录，外部身份可按需自动创建账号。
- **会话管理**提供登录历史、当前活动会话列表、撤销指定会话或所有会话，以及修改密码。
- **访问控制**提供 API 凭据、CAP 或 Cloudflare Turnstile 人机验证、图床访问来源控制及存储源授权。
- **运营仪表盘**展示对象数量、存储用量、每日和每月上传量、上传趋势、文件格式和大小分布，并提供版本信息。
- **站点信息**支持修改标题、图标、站点描述、SEO 关键词及备案信息。

### 性能与运行可靠性

- Go 后端使用有界内存的私有文件与 S3 数据流，分片密文持久化到本地存储，PostgreSQL 管理对象元数据、分片状态与配额。
- 使用事务完成对象发布与容量记账，后台任务处理失败上传、过期分片和副本清理。
- 存储客户端连接复用、定期存储健康检查，支持应用健康检查与 Prometheus 指标采集。
- PostgreSQL 版本化迁移支持部署升级，Docker Compose 提供持久化数据卷和服务健康检查。

## 应用架构

```mermaid
flowchart LR
    Browser["浏览器 / PicGo / Typora"] --> Web["Web 与 HTTP API"]
    S3Client["AWS CLI / rclone / SDK"] --> S3["S3 兼容端点"]
    Web --> Service[Go 对象与存储服务]
    S3 --> Service
    Service --> DB[(PostgreSQL)]
    Service --> Local[本地磁盘]
    Service --> Remote["S3 / R2 / WebDAV / FTP / Telegram"]
```

后端采用 Go、Gin、Ent 和 PostgreSQL。Web 管理界面采用 React、TanStack Start、TanStack Query、shadcn/ui 和 Tailwind CSS，使用 Bun 构建与运行。

## 客户端与 API

| 客户端 | 使用场景 |
| --- | --- |
| AWS CLI / AWS SDK | 应用接入、对象上传下载与分片上传 |
| rclone | 目录同步、文件备份与对象迁移 |
| Cyberduck / WinSCP | 桌面文件传输，WinSCP 使用路径式寻址直连授权桶 |
| PicGo / Typora | 图片上传、生成外链与 Markdown 图片管理 |
| Apifox | 导入接口定义与 API 联调 |

### AWS CLI 快速接入

启用 S3 后，在「站点设置 → API 与随机图 → S3 访问」创建名为 `archive` 的逻辑桶并签发具有读写权限的凭据。将签发的 Access Key ID 和 Secret Access Key 填入 `aws configure`，然后执行以下命令。

```bash
aws configure --profile object-harbor
aws configure set s3.addressing_style path --profile object-harbor
aws --profile object-harbor --region us-east-1 --endpoint-url http://127.0.0.1:19000 s3 ls
aws --profile object-harbor --region us-east-1 --endpoint-url http://127.0.0.1:19000 s3 cp ./example.txt s3://archive/example.txt
```

将端点、桶名和本地文件路径替换为实际值。上传的对象可在同一账号的文件库中查看。

### PicGo 与 Typora

启用图床 API 并签发令牌后，在 PicGo 安装 `picgo-plugin-web-uploader`，将「自定义 Web 图床」设为默认图床。

| 配置项 | 示例 |
| --- | --- |
| API 地址 | `https://img.example.com/api/upload` |
| POST 参数名 | `file` |
| JSON 路径 | `data.files.0.absolute_url` |
| 自定义请求头 | `{"Authorization":"Bearer <令牌>"}` |

将示例域名替换为自己的站点地址。Typora 可在「偏好设置 → 图像」选择 PicGo 作为上传服务。

### 接入文档

- SDK、rclone、Cyberduck、WinSCP、PicGo 和 Typora 的连接示例及实际客户端验收矩阵。[客户端接入](docs/contracts/object-harbor-clients.md)
- HTTP 和 S3 接口定义可导入 Apifox 或其他 OpenAPI 工具。[HTTP OpenAPI](docs/contracts/object-harbor-http.openapi.yaml) · [S3 OpenAPI](docs/contracts/object-harbor-s3.openapi.yaml)
- OneImg 旧客户端的路由、认证和响应兼容性。[OneImg API 契约基线](docs/contracts/oneimg-b8e7b39.md)

### AI 客户端与 CI

对象港负责文件存储、桶权限和配额。AI 客户端可直接使用 S3 SDK，也可以运行 `objectharbor` CLI 或由客户端启动的本机 MCP 工具。先在对象港为产物创建桶并签发有期限的凭据，再运行以下命令保存和回读同一份报告。

```bash
objectharbor configure
objectharbor doctor --json
objectharbor put report.md ai-artifacts/release/run-42/report.md --json
objectharbor read-text ai-artifacts/release/run-42/report.md --json
```

从 [GitHub Releases](https://github.com/aurosk-star/oss-gateway/releases) 选择对应系统和架构的客户端，使用随包 SHA-256 校验。也可运行 `make ai-cli` 构建到 `bin/objectharbor`。将二进制加入 `PATH`。CI 可以直接注入桶凭据和端点的环境变量。

MCP 客户端可从 [配置示例](skills/object-harbor/examples/) 加载 `objectharbor mcp serve`。默认提供列表、元信息和有界文本读取。启动参数 `--artifact-dir` 开放指定本机目录内的归档与下载。将 [对象港 Skill](skills/object-harbor/SKILL.md) 所在目录放入客户端的 Skill 目录即可复用产物交接流程。[CLI 与 MCP 契约](docs/contracts/object-harbor-cli.md) · [AI 文件服务契约](docs/contracts/object-harbor-ai.md)

## Docker 部署

### 免克隆安装

使用上方的[快速安装命令](#快速安装)，安装器从 GHCR 拉取与所选发布版本对应的镜像。[GitHub Release](https://github.com/aurosk-star/oss-gateway/releases)

Web 默认监听 `127.0.0.1:14327`。启动后使用 `admin` 和安装目录 `release.env` 中的 `DEFAULT_ADMIN_PASSWORD` 登录。安装目录默认为 `${XDG_DATA_HOME:-$HOME/.local/share}/oss-gateway`，也可用 `--dir` 指定。需要 S3 时加 `--s3`。通过反向代理部署时，首次安装前设置 `APP_URL` 为用户实际访问的 HTTP(S) 源。

在终端运行安装器会先选择中文或 English，再确认目录、Web 和 S3 设置。按回车接受默认值，最后输入 `y` 才开始部署。再次安装会沿用已有的站点配置和密钥。可用 `--lang zh` 或 `--lang en` 跳过语言选择。

| 安装参数 | 用途 |
| --- | --- |
| `--dir <路径>` | 指定安装目录 |
| `--s3` | 启用独立 S3 监听 |
| `--lang zh` / `--lang en` | 选择中文或英文 |
| `--interactive` | 强制启用交互向导 |
| `--non-interactive` | 无人值守部署，使用参数、环境变量或已有配置 |
| `--no-pull` | 使用本机已有镜像 |

自动化安装可以先下载两个发布资产，在同一目录执行 `sha256sum -c deploy.sh.sha256`，再运行 `bash deploy.sh --non-interactive`。升级前备份 PostgreSQL、上传卷和 `release.env`，随后用新版本的安装器继续使用同一安装目录。

### 从源码部署

在项目根目录准备 `release.env`，设置 `POSTGRES_PASSWORD`、`CONFIG_SECRET`、`DEFAULT_ADMIN_PASSWORD` 和浏览器实际访问的 `APP_URL`。配置密钥至少 32 个字符，部署后须随数据一起备份。升级和恢复步骤见[部署运维说明](docs/deployment/database-and-metrics.md)。

```bash
docker compose --env-file release.env -f compose.release.yml up -d --build --wait
```

Web 默认监听 `127.0.0.1:14327`。启用 S3 时合用两份 Compose 配置。

```bash
docker compose --env-file release.env -f compose.release.yml -f compose.s3.yml up -d --build --wait
```

S3 使用独立监听，默认关闭。叠加配置后，S3 默认绑定宿主机的 `127.0.0.1:19000`。正式部署可通过独立 HTTPS 域名转发，代理须保留原始 Host、路径和查询串。客户端使用路径式寻址和区域 `us-east-1`。在「站点设置 → API 与随机图 → S3 访问」创建逻辑桶并签发凭据。[客户端接入](docs/contracts/object-harbor-clients.md)

### 数据与配置

- 发布版 Compose 使用 PostgreSQL 数据卷和本地上传卷。备份应包括数据库、本地上传文件、远端存储中的对象及原有 `CONFIG_SECRET`。
- API 启动时运行版本化 PostgreSQL 迁移。排定维护窗口后可以用 `docker compose --env-file release.env -f compose.release.yml run --rm api --migrate-only` 提前执行。旧版数据库的升级、备份与恢复步骤见部署文档。[数据库迁移与监控](docs/deployment/database-and-metrics.md)
- 设置 `METRICS_TOKEN` 后，采集器可通过 `Authorization: Bearer <令牌>` 从 API 服务的 `/metrics` 抓取 Prometheus 指标。Compose 内部 API 地址为 `http://api:18473/metrics`。
- 自托管存储使用私网地址时，可用 `STORAGE_PRIVATE_ENDPOINTS` 授权具体端点，例如 `10.20.30.40:9000` 或 `minio.internal:9000=10.20.30.41`。
- 图片网址导入和公网存储默认使用系统 DNS。可用 `IMAGE_IMPORT_DNS_TLS` 指定可信 DNS over TLS 解析器。
- OIDC 与 CAS 默认关闭，可在「站点设置 → 外部身份」配置。对应回调路径为 `/api/auth/oidc/callback` 和 `/api/auth/cas/callback`，应使用实际站点地址。

## 本地开发

需要 Go 1.26.12+、Docker Compose 和 Bun 1.3+。使用 Docker 启动 PostgreSQL，再运行 API。

```bash
cp .env.example .env
make infra-up
(
  set -a
  . ./.env
  set +a
  make api-dev
)
```

本地 API 默认使用 `http://localhost:18473`，健康检查路径为 `/healthz`。空库首次启动时创建管理员，本地默认账号密码为 `admin` / `123456`。本地启用 S3 时，在启动 API 前于 `.env` 设置 `S3_LISTEN_ADDR=127.0.0.1:19000`。

另开一个终端启动 Web 开发服务器。

```bash
cd web
bun install --frozen-lockfile
bun run dev
```

按示例配置打开 `http://localhost:14327`。如需使用 `http://127.0.0.1:14327`，请将 `.env` 中的 `APP_URL` 设为该地址后重启 API。[Web 开发说明](web/README.md)

```bash
go test ./...
make test-integration
```

## 致谢

感谢 **OneImg（初春图床）** 的原作者 **onexru** 和社区贡献者。对象港的重写参考了 OneImg 的功能与接口契约，兼容现有图床客户端。[OneImg 源仓库](https://github.com/onexru/oneimg) · [上游 API 文档](https://www.tr0.cn/oneimgapi/)

对象港原创代码使用 Apache License 2.0。水印渲染模块移植自 OneImg，继续按 OneImg 的 MIT 许可和版权声明分发。内嵌水印字体为 Noto Sans SC 的 Regular 子集，随附 SIL Open Font License 1.1。[Apache License 2.0](LICENSE) · [OneImg MIT 许可文本](LICENSES/ONEIMG-MIT.txt) · [字体许可](internal/adapter/media/watermark/OFL-Noto-Sans-SC.txt)
