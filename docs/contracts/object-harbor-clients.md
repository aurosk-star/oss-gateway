# 对象港客户端接入

## S3

通过 `S3_LISTEN_ADDR` 启用独立监听。本机使用 `http://127.0.0.1:19000`。生产环境可将独立域名的 HTTPS 请求转发到这个端口。反向代理保留客户端的 `Host`、原始请求路径和查询串，供 SigV4 校验。

1. 在「站点设置 → API 与随机图 → S3 访问」建逻辑桶。可直接使用建桶时的站点默认存储源，也可选择已授权的本地、S3、R2、WebDAV、FTP 或 Telegram 存储源。建桶时确定的存储位置会随桶保留。持有存储管理权限的委托账号也可从「存储管理」进入。
2. 用具备 `setting:api` 权限的同一账号为逻辑桶签发首把凭据。之后通过「轮转 S3 凭据」生成新密钥，轮转成功时会撤销该桶的全部旧密钥。保存新密钥并更新客户端，Secret Access Key 只在签发或轮转时显示一次。
3. 客户端使用路径式寻址、区域 `us-east-1` 和 SigV4 请求头认证。上传对象会出现在同一账号的「文件库」。同键覆盖后，旧文件的分享链接失效。

### AWS CLI v2

```bash
aws configure --profile object-harbor
aws configure set s3.addressing_style path --profile object-harbor
aws --profile object-harbor --region us-east-1 --endpoint-url http://127.0.0.1:19000 s3 ls
```

配置时使用对象港签发的凭据。用 `aws s3 cp` 或 `aws s3 sync` 时保留上面的 profile、区域和端点参数。AWS SDK for Go v2 使用 `BaseEndpoint`、`UsePathStyle: true`、`Region: "us-east-1"` 和对象港凭据。

### rclone

```ini
[object-harbor]
type = s3
provider = Other
access_key_id = <Access Key ID>
secret_access_key = <Secret Access Key>
endpoint = http://127.0.0.1:19000
region = us-east-1
force_path_style = true
no_check_bucket = true
```

按实际桶名更换 `archive`，例如运行 `rclone lsf object-harbor:archive` 或 `rclone copy ./source object-harbor:archive/backup`。

### 对象操作

单对象和分片上传共用站点的文件大小、MIME 策略与账号配额。当前最大对象 128 MiB。默认分片流程校验各分片的请求体摘要，显式协商的分片校验模式返回 `NotImplemented`。

Telegram 使用已配置的机器人和聊天保存密文。对象港在发布时拆分密文文档，客户端可照常使用单次上传或 S3 分片。若 Telegram 因 48 小时限制拒绝删除消息，对象和分享仍会在对象港失效并释放配额，密文消息可能需要由聊天管理员清理。[Telegram Bot API](https://core.telegram.org/bots/api#deletemessage)

同桶的服务端复制需要同一凭据同时拥有读取和写入权限，可用 `aws s3api copy-object`。用 `aws s3 presign s3://<桶>/<对象> --expires-in 300` 生成 GET 链接。SDK 也可生成 HEAD 的预签名链接。预签名有效期最长七天，并受当前桶的启用状态和凭据吊销状态约束。虚拟主机式寻址、跨桶复制、分片复制、源对象条件复制与预签名写入仍未开放。

### WinSCP

使用 S3 协议与 HTTPS 端点，将 URL 样式设为 Path（脚本中为 `-rawsettings S3UrlStyle=1`），在连接地址中带上获授权的桶，例如 `s3://s3.example.com/archive/`。WinSCP 6.7.1 连接站点根目录时会发出 `GET /?max-keys=…`，该请求返回 `NotImplemented`。直接打开桶后可列表、上传、下载和删除。[WinSCP S3 配置](https://winscp.net/eng/docs/s3) · [脚本 URL 样式](https://winscp.net/eng/docs/rawsettings#s3urlstyle)

### Apifox 导入

在项目 `og` 中按原有分组导入仓库的 HTTP 与 S3 OpenAPI 文件。S3 复制通过现有对象 PUT 定义提供，预签名读取通过对象 GET 和 HEAD 定义提供。使用实际 S3 域名替换环境中的端点。[HTTP OpenAPI](object-harbor-http.openapi.yaml) · [S3 OpenAPI](object-harbor-s3.openapi.yaml)

## PicGo

在对象港的「站点设置 → API 与随机图」开启「启用 API 凭据」，保存后签发凭据并复制令牌。凭据带有 `upload:write`、`image:read` 与 `image:delete` 权限，受账号权限、上传限制和存储源策略约束。后台设置和账号管理使用浏览器登录会话。[OneImg API 契约](oneimg-b8e7b39.md)

在 PicGo 的插件设置安装 `picgo-plugin-web-uploader`，然后在图床设置选择「自定义 Web 图床」。以下配置中的 `https://img.example.com` 换成自己的站点地址。

| PicGo 配置项 | 填写内容 |
| --- | --- |
| API 地址 | `https://img.example.com/api/upload` |
| POST 参数名 | `file` |
| JSON 路径 | `data.files.0.absolute_url` |
| 自定义请求头 | `{"Authorization":"Bearer 替换为实际令牌"}` |
| 自定义 Body | 使用默认存储源时留空。若要指定已授权的存储源，可填 `{"bucket_id":2}` 并替换 ID。 |

把「自定义 Web 图床」设为默认。上传成功后，PicGo 从 `absolute_url` 读取完整图片链接。[PicGo 自定义 Web 图床插件](https://www.npmjs.com/package/picgo-plugin-web-uploader)

## Typora

先在 PicGo 确认可上传和复制图片链接。在 Typora 的「偏好设置 → 图像」选择 PicGo (app) 作为上传服务。Linux 也可选择「自定义命令」，用 PicGo Core 和同一插件上传，命令的最后几行标准输出按输入顺序各返回一个图片 URL。使用「Test Uploader」测试，再上传一张本地图像并核对 Markdown 中的链接。[Typora 图像上传](https://support.typora.io/Upload-Image/)

## 客户端验收矩阵

| 客户端 | 环境和已验证流程 |
| --- | --- |
| AWS CLI 2.43.4 | 本地与 MinIO 后端的 32 MiB 分片上传、下载、Range、覆盖和删除。本地发布镜像还通过同桶复制和预签名读取。 |
| AWS SDK for Go v2，S3 v1.92.1 | 本地分片、重传、重复完成、同桶复制和预签名 Range。MinIO 后端通过单对象上传、SHA-256 回读、跨段 Range 和删除。 |
| rclone 1.76.0 | 本地与 MinIO 后端均通过 32 MiB 分片往返和删除。 |
| Cyberduck CLI 9.6.0 (46406) | 本地发布镜像通过列表、上传和下载。连接配置使用路径式寻址，本地 HTTP 测试使用 S3 (HTTP) 配置。 |
| PicGo 3.2.2 与 web-uploader 1.1.1 | 实际插件与 PicGo HTTP 客户端通过 Bearer 认证、multipart 上传、JSON 路径提取和图片回读。 |
| WinSCP 6.7.1 | Wine 9.0 下运行 x64 便携版脚本。通过 HTTPS 和路径式寻址直连授权桶，列表、上传、下载字节比对和删除通过。根目录连接返回 501。原生 Windows GUI 未跑。 |
| Typora 1.14.9 | Linux 桌面版使用自定义命令调用 PicGo 3.2.2 和 web-uploader 1.1.1。Test Uploader 返回两个可用 URL，文档中的本地图像由菜单上传替换为远程链接，保存后回读成功。 |

## HTTP API

- 单张上传使用 `POST /api/upload` 与 multipart 字段 `file`。批量上传使用 `POST /api/upload/images` 与字段 `file[]`。发送 `Authorization: Bearer <令牌>`。
- 上传结果从 `data.files` 读取。先判断每项的 `success`，再取该项的 `absolute_url`。该字段基于主站点地址生成。已有 OneImg 客户端可继续从 `url` 读取原来的相对链接。
- URL 导入使用 `POST /api/images/url` 并发送 JSON。必填项为 `url`，可选 `tag_id` 和 `bucket_id` 均接受整数或十进制字符串。成功时从 `data.file.absolute_url` 取完整链接。

```json
{
  "url": "https://example.com/image.png",
  "tag_id": 1,
  "bucket_id": "2"
}
```

部署时将 `APP_URL` 设为客户端可以访问的站点 Origin。配置 `APP_URLS` 时使用其中第一个地址生成完整链接。经反向代理访问时，上传结果也使用主站点地址。
