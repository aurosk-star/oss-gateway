# 对象港 AI 文件服务

对象港通过路径式 S3 提供产物存储。客户端使用实例的 S3 HTTPS 地址、`us-east-1` 和桶级 SigV4 凭据。管理员在对象港创建专用桶并签发有期限的读写或只读凭据。服务端对每次请求检查权限和凭据状态。轮转会撤销同桶旧凭据及其预签名链接。多个客户端共享一把凭据时，轮转须同步更新各客户端。[S3 客户端接入](object-harbor-clients.md)

| 操作 | 服务行为 |
| --- | --- |
| 列表 | `ListObjectsV2` 支持前缀、页大小和续页令牌。 |
| 读文件 | `HeadObject` 获取元信息，`GetObject` 支持单段 Range。 |
| 保存 | 单次 PUT 或分片完成时传 `If-None-Match: *` 实现仅创建。键已存在时返回 `412 PreconditionFailed`。 |
| 分片 | 写权限允许创建、上传、完成和取消分片。取消分片与删除已发布对象使用不同的权限。重试已完成的请求沿用上传 ID 和原完成参数。 |
| 分享 | SDK 可签发预签名 GET。链接绑定对象键，覆盖后可能读取该键的新内容。 |
| 错误 | `AccessDenied` 和 `InvalidAccessKeyId` 表示访问失败，`QuotaExceeded` 表示容量或配额不足。 |

单对象硬上限 128 MiB，站点大小和 MIME 策略、账号配额与存储源容量也会限制上传。文本读取和 MCP 输出上限由客户端适配层执行。[S3 接口契约](object-harbor-s3.openapi.yaml)

建议使用 `ai-artifacts/<project>/<run-id>/<filename>` 保存产物，例如 `ai-artifacts/release/run-42/report.md`。写入后记录对象键、字节数和 ETag，后续客户端可用同一桶权限读取。

CLI 和本机 stdio MCP 可以使用同一份桶配置。CLI 可用于终端与 CI，MCP 面向 AI 客户端提供列表、元信息、有界文本读取及可选文件传输。[CLI 与 MCP 契约](object-harbor-cli.md) · [产物工作流 Skill](../../skills/object-harbor/SKILL.md)
