# 对象港 · OSS Gateway

<img src="docs/assets/object-harbor-logo.svg" alt="对象港 · 泊位立方体" width="112">

对象港是自托管对象存储网关，提供独立的 S3 兼容端点、私有文件库和兼容 OneImg 的图床 API。后端使用 Go、Ent 和 PostgreSQL，管理界面使用 TanStack Start 与 shadcn/ui。

## 功能

- **S3 网关**支持路径式寻址、SigV4、对象列表、读写、范围下载、批量删除和分片上传。逻辑桶可使用站点默认存储源或显式选择存储源。每个桶首次签发凭据后通过轮转换发密钥，轮转成功时旧密钥失效。
- **私有文件库**支持按账号授权、配置 MIME 类型及上传大小、限时分享和撤销。S3 上传的对象可在同一账号的文件库下载或分享。
- **图床**支持本地图片上传、图片网址导入、R2 直传、图库整理和公开随机图。可接入 PicGo，Typora 可通过 PicGo 上传。
- **存储管理**支持本地、S3 兼容存储、Cloudflare R2、WebDAV、FTP 和 Telegram，并提供定时健康检查。S3 逻辑桶可绑定本地、S3 或 R2 存储源。
- **账号和运营**提供用户权限、配额、仪表盘、登录会话管理，以及 OIDC 和 CAS 登录。

## 客户端与 API

- AWS CLI、rclone、AWS SDK、PicGo 和 Typora 的连接与配置示例。[客户端接入](docs/contracts/object-harbor-clients.md)
- HTTP 和 S3 接口定义可导入 Apifox 或其他 OpenAPI 工具。[HTTP OpenAPI](docs/contracts/object-harbor-http.openapi.yaml) · [S3 OpenAPI](docs/contracts/object-harbor-s3.openapi.yaml)
- OneImg 旧客户端的路由、认证和响应兼容性。[OneImg API 契约基线](docs/contracts/oneimg-b8e7b39.md)

## Docker 部署

### 免克隆安装

在 Linux 主机准备 Docker、Docker Compose v2、Bash、curl、OpenSSL 和 `flock`。安装器从 GHCR 拉取与所选发布版本对应的镜像。[GitHub Release](https://github.com/aurosk-star/oss-gateway/releases)

```bash
bash <(curl -fsSL https://github.com/aurosk-star/oss-gateway/releases/download/v0.1.1/deploy.sh)
```

Web 默认监听 `127.0.0.1:14327`。启动后使用 `admin` 和安装目录 `release.env` 中的 `DEFAULT_ADMIN_PASSWORD` 登录。安装目录默认为 `${XDG_DATA_HOME:-$HOME/.local/share}/oss-gateway`，也可用 `--dir` 指定。需要 S3 时加 `--s3`。通过反向代理部署时，首次安装前设置 `APP_URL` 为用户实际访问的 HTTP(S) 源。

在终端运行安装器会先选择中文或 English，再确认目录、Web 和 S3 设置。按回车接受默认值，最后输入 `y` 才开始部署。再次安装会沿用已有的站点配置和密钥。可用 `--lang zh` 或 `--lang en` 跳过语言选择。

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

需要 Go 1.24.5+、Docker Compose 和 Bun 1.3+。使用 Docker 启动 PostgreSQL，再运行 API。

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
