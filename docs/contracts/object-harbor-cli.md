# 对象港 CLI 与本机 MCP

`objectharbor` 使用路径式 S3 访问对象港。管理员创建专用桶并签发桶级凭据。归档使用读写权限，回读可用只读权限。S3 端点指向实际的对象存储监听地址，生产环境使用 HTTPS，本机开发允许 loopback HTTP。[文件服务契约](object-harbor-ai.md)

## 配置

命令行的 `--endpoint`、`--bucket`、`--region` 优先于环境变量，环境变量优先于配置文件。区域固定为 `us-east-1`。凭据通过交互输入、进程环境或权限为 `0600` 的文件配置。

| 环境变量 | 作用 |
| --- | --- |
| `OBJECT_HARBOR_ENDPOINT` | S3 HTTPS 端点 |
| `OBJECT_HARBOR_BUCKET` | 桶名 |
| `OBJECT_HARBOR_REGION` | S3 区域，默认 `us-east-1` |
| `OBJECT_HARBOR_ACCESS_KEY` | S3 Access Key |
| `OBJECT_HARBOR_SECRET_KEY` | S3 Secret Key |
| `OBJECT_HARBOR_PROFILE` | 配置名称，默认 `default` |
| `OBJECT_HARBOR_CONFIG` | 配置文件，默认 `~/.config/objectharbor/config.json` |

`objectharbor configure` 保存当前配置。交互终端补齐缺失的配置项并隐藏凭据输入。CI 可由密钥管理器向进程注入环境变量并直接执行文件命令。

## 命令

| 命令 | 行为 |
| --- | --- |
| `configure` | 保存当前配置 |
| `doctor` | 用桶列表请求验证认证及桶读取权限 |
| `ls --prefix PREFIX --limit 20` | 查询一页对象。使用结果的 `next_token` 作为下一次的 `--token` |
| `stat KEY` | 获取大小、ETag、MIME 和最后修改时间 |
| `read-text KEY --max-bytes 65536` | 读取有界 UTF-8 前缀，上限 256 KiB。JSON 返回 `truncated` |
| `put FILE KEY` | 仅创建。超过 16 MiB 使用分片。显式传入 `--overwrite` 才允许覆盖 |
| `get KEY FILE` | 下载到新文件，目标已存在时失败 |
| `presign KEY --allow-share` | 生成预签名下载链接。默认五分钟，`--expires` 支持 1 秒至 7 天 |
| `mcp serve` | 启动本机 stdio MCP。通过 `--artifact-dir` 授予目录内文件传输权限 |

`--json` 让文件命令向 stdout 输出一个 JSON 值。错误值包含 `error` 和 `message`。退出码 0 表示成功，2 表示输入或配置错误，3 表示鉴权或权限错误，4 表示远端操作失败，5 表示本地 I/O 错误。分片完成返回 `outcome_unknown` 时，先查询对象状态，再决定是否重试。预签名链接授权读取指定对象键。覆盖该键后，仍有效的链接可能读取新版本。凭据到期或被撤销时，链接会提前失效。

## MCP 工具

| 工具 | 参数 |
| --- | --- |
| `harbor_list_objects` | 可选 `prefix`、`limit`、`token` |
| `harbor_get_object_metadata` | `key` |
| `harbor_read_text` | `key`，可选 `max_bytes` |
| `harbor_upload_artifact` | `key`、`path`，仅创建对象 |
| `harbor_download_artifact` | `key`、`path`，仅创建本地文件 |

文件工具要求启动时配置 `--artifact-dir`，`path` 使用该目录内的相对路径。下载目标的父目录须已存在。文本工具遇到二进制或不支持的编码会返回错误。工具结果有 512 KiB 上限。预签名和显式覆盖由 CLI 提供。[Codex、Claude Code 和通用 stdio 示例](../../skills/object-harbor/examples/)
