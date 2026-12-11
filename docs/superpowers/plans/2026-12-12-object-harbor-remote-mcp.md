# 对象港远程 MCP 与 Agent 身份后续计划

**目标**　让云端 Agent 使用独立身份在获授权的对象港桶中归档和回读产物。管理员可以撤销单个 Agent 的访问并追溯操作。

**架构**　沿用对象港的 S3 文件服务和客户端。服务端新增可选的 Streamable HTTP MCP 入口，按 Agent 和桶鉴权，复用对象服务、条件发布和配额。CLI 继续作为终端与 CI 客户端使用。本机 stdio 与远程 MCP 各自采用适合运行位置的工具范围。

**技术栈**　现有 Go、Ent、PostgreSQL 迁移、Go MCP SDK、HTTPS、OAuth 2.0 JWT 访问令牌、独立数据库集成测试。

## 任务 1 · 闭合客户端验收

- [ ] 核对 GitHub `Verify source` 与发行工作流。记录提交、运行链接、四个平台二进制、校验文件、安装器及双架构镜像。
- [ ] 在可调用模型的 Claude Code 会话加载 `skills/object-harbor/examples/claude-code.json`，使用独立实例和只读 S3 凭据，让模型调用 `harbor_read_text`。核对工具事件及随机报告内容。Codex 已通过相同验证，可作为回归对照。
- [ ] 用公开发行的 CLI 归档一份报告，通过本机 MCP 回读，再验证仅创建冲突和凭据轮转。将证据补入首版计划。[首版计划](2026-12-11-object-harbor-ai-infrastructure.md)

## 任务 2 · Agent 身份、桶授权与撤销

计划变更 `ent/schema/agent.go`、`ent/schema/agentbucketgrant.go`、`internal/platform/postgres/migrations/`，并增加 Agent 管理所需的仓储、服务和管理入口。

- [ ] 为 Agent 保存归属账号、名称、受信签发方、稳定主体和启用状态。令牌先校验签名、issuer、专用 audience、有效期，再用发行方与主体查找已登记的 Agent。服务端以数据库中的授权为准。
- [ ] 为每个 Agent 单独授予桶级读取和仅创建写入，支持可选的对象键前缀。管理操作按账号鉴权，禁止跨账号授权。撤销生效后，新请求立即拒绝。并发撤销与写入以最终发布事务中的授权判断为准。
- [ ] 先用独立 PostgreSQL 验证迁移可重跑、两个 Agent 共用同桶时可独立吊销、跨账号与越界前缀被拒绝。测试错误签发方、错误 audience、过期与未知主体。验证 S3 凭据轮转及既有 CLI 无回归。

## 任务 3 · Streamable HTTP MCP 只读入口

计划在 `internal/controller/` 下增加远程 MCP 入口，由 `internal/app/` 组装。更新 `docs/contracts/` 与部署文档。

- [ ] 配置显式启用入口、公开 HTTPS 地址及受信签发方。对 Streamable HTTP 的初始化、工具发现和每次工具调用检查凭据。限制请求体、并发数和会话生命周期，按 Origin 策略拒绝不受信的浏览器请求。
- [ ] 提供按桶和前缀授权的列表、元信息与有界 UTF-8 文本读取。沿用 256 KiB 文本上限和 512 KiB 工具结果上限。服务进程只访问对象港储存的数据。
- [ ] 用实际 MCP SDK 客户端测试初始化与工具调用，覆盖无令牌、撤销后的既有会话、越权对象、结果截断、分页和限流。用两个独立 Agent 演练归档交接的回读部分。

## 任务 4 · 可选写入、审计与发布

计划扩展对象服务的授权提交检查，在 `docs/deployment/` 记录启用、观测、撤销及回退方法。

- [ ] 用显式开关启用远程写入，仅允许从工具请求提交有界文本产物。服务端使用条件创建，沿用 128 MiB 对象硬上限以及更低的工具请求、站点 MIME、账号和存储配额限制。
- [ ] 为访问、拒绝、写入、授权变更和撤销记录 Agent ID、账号、桶、操作、结果、请求 ID 和时间。审计数据按账号隔离，记录中省去令牌、正文及签名链接。暴露按操作与结果汇总的请求量、延迟和限流计数。
- [ ] 验证两个 Agent 并发写入同键时仅一方成功，失败后账目及存储一致。验证撤销、限流、配额耗尽和服务重启。用独立 PostgreSQL 完成全量测试，并演练从现有版本升级、关闭远程入口及恢复备份。
- [ ] 在隔离部署验证从云端 MCP 客户端读取和写入同一桶，记录兼容矩阵与部署方式，再提交发布验收。

## 验收命令

```bash
go generate ./ent
git diff --exit-code -- ent
go test -count=1 ./...
go test -count=1 -p 1 -tags=integration ./internal/...
git diff --check
```

集成测试使用临时存储目录和独立 PostgreSQL。阶段 2、3、4 各自提交测试证据，远程写入验收以身份、权限和审计覆盖为前置条件。
