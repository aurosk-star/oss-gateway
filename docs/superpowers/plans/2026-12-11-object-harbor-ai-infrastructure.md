# 对象港面向 AI 客户端的文件服务实施计划

> 实现时使用 `subagent-driven-development` 或 `executing-plans` 技能，按下列复选框跟踪进度。

**目标** 让 Codex、Claude Code、自建 Agent 和 CI 等客户端通过稳定的服务契约，在获授权的对象港存储桶中查找、读取和保存产物。典型流程是由一个客户端写入报告，另一个获授权的客户端按对象键读取报告。用户也可以授权生成临时下载链接。

**架构** 对象港是服务端，负责对象操作、授权、配额和持久化。首版将现有路径式 S3 端点作为可直接调用的服务接口，其他 SDK 也可以接入。CLI 和本机 stdio MCP 服务在客户端侧运行，共用 `internal/ai/harbor` 适配层，并使用桶级凭据调用同一个对象港实例。Skill 指导 AI 客户端选择工具和执行工作流。服务端托管的远程 MCP 单独实施。

**技术栈** 现有 AWS SDK for Go v2、Cobra、官方 Go MCP SDK、JSON Schema、Markdown 和 PostgreSQL 集成测试。P0 使用现有 Go 1.24.5 基线。P1 采用 Go 1.26.12，包含依赖扫描识别出的标准库修复。

## 服务契约与交付顺序

| 层 | 负责事项 |
| --- | --- |
| 对象港服务端 | 列出对象、查询元信息、保存、按范围读取和下载。校验 SigV4、桶权限、对象大小和账号配额。按照写入条件原子发布新对象，维护访问凭据的有效期和吊销状态。 |
| SDK 与 CLI | SDK 可直接调用服务。CLI 给终端和 CI 提供诊断、文件传输和 JSON 输出，并在得到用户授权后签发预签名 GET 链接。服务端在访问链接时验证签名和权限。 |
| 本机 MCP | 将对象操作暴露为 AI 客户端可发现的工具。负责限制返回模型的文本大小，以及工具可以读写的本机目录。 |
| Skill | 指导 AI 客户端归档、复用和分享产物，约定对象键、异常处理和结果回报。 |

1. **P0 · 服务契约与直连验收。** 完成任务 1，先用标准 S3 客户端验证对象港服务。
2. **P1 · 客户端接入与端到端验收。** 依次完成任务 2 至 6。CLI 和 MCP 工具可用后，按实际接口编写 Skill 和安装配置。
3. **P2 · 团队远程接入。** 为远程 AI 客户端提供服务端托管的 MCP 入口，先完成独立身份、授权和审计设计。

## 全局约束

- 沿用 S3 路径式端点、`us-east-1`、桶权限、凭据轮转、配额记账和分片语义。
- 管理员通过现有界面创建专用桶并签发有期限的 S3 凭据。只读流程使用读权限，产物归档使用读写权限。两个客户端可用同一把凭据验收互通。独立身份和单独吊销在 P2 验收。
- CLI 凭据通过环境变量或 `0600` 的用户配置文件传入。交互配置隐藏密钥输入。日志、诊断和错误响应隐藏密钥、授权头和预签名链接。
- CLI 和 MCP 的默认上传均使用条件写入。CLI 覆盖和生成链接要求显式参数，MCP 上传仅创建新对象，首版工具范围见任务 4。S3 写权限本身允许覆盖。持有凭据直接调用 S3 的客户端须自行附带写入条件。
- 对象硬上限为 128 MiB，实际上传继续受站点大小和 MIME 策略、账号配额、存储源容量约束。文本内容最多读取 256 KiB，MCP 单次工具结果序列化后最多 512 KiB。
- 拒绝路径穿越、非普通文件、不支持的文本编码、非法对象键及无界读取。
- 首版 AI 客户端通过 HTTPS 访问部署的 S3 端点。本地开发允许显式配置 loopback HTTP。MCP 通过客户端本机 stdio 运行。
- 保留工作区中已有的未提交改动。每个实现任务先编写失败测试，通过验证后单独提交。

## 任务 1 · 文件服务契约和产物工作流

新建 `docs/contracts/object-harbor-ai.md` 和 `internal/app/ai_service_integration_test.go`。本任务定义客户端可直接依赖的 S3 服务行为。

- [x] 对照现有 S3 契约及实际监听端点，记录列表分页、对象元信息、条件写入、分片完成、范围读取、预签名下载，以及权限和配额失败的行为。区分服务端强制的对象上限和适配层强制的文本输出上限。[S3 接口契约](../../contracts/object-harbor-s3.openapi.yaml)
- [x] 用独立 PostgreSQL、临时存储和对象港 S3 HTTP 监听运行 `TestAIServiceContract`。用 AWS SDK for Go v2 验证分页、HEAD、Range、额度、跨桶拒绝和只读拒绝。分别用两次并发条件 PUT 和两个并发分片完成请求争抢同一对象键。每组应有一个成功，另一个收到 `412 PreconditionFailed`，并检查最终对象内容与获胜方一致。验证无对象删除权限的读写凭据可取消自己桶里的分片任务。
- [x] 服务测试同时校验轮转后旧凭据及其预签名链接失效。只读和读写测试使用不同的测试桶。记录分片重试、取消和额度释放结果。对实际发现的服务契约缺口先补失败回归，再修复服务端。
- [x] 在独立测试环境设置 `DATABASE_URL` 和 `CONFIG_SECRET`，运行 `go test -tags=integration ./internal/app -run '^TestAIServiceContract$' -count=1 -v`。记录通过的直连证据，然后进入任务 2。

## 任务 2 · 客户端共享 Go 适配层与安全配置

新建 `internal/ai/harbor/config.go`、`internal/ai/harbor/limits.go`、`internal/ai/harbor/client.go` 和 `internal/ai/harbor/client_test.go`。依赖确有需要时修改 `go.mod`。

客户端提供 `LoadConfig(env []string, homeDir string) (Config, error)`、`NewClient(Config) (*Client, error)`，以及 `Client` 的 `List`、`Stat`、`ReadText`、`PutFile`、`GetFile`、`PresignGet` 方法。

- [x] 为配置缺失、凭据文件权限过宽、非法对象键、无效限制值和有效期超出 1 秒至 7 天编写失败测试。
- [x] 运行 `go test ./internal/ai/harbor -run 'TestLoadConfig|TestValidate' -count=1`，确认实现前失败。
- [x] 配置值按命令行参数、环境变量、配置文件的顺序取值。`OBJECT_HARBOR_CONFIG` 指定配置文件，默认使用 `~/.config/objectharbor/config.json`。保存凭据时使用 `0600`。
- [x] 使用现有 AWS SDK，设置 `BaseEndpoint`、`UsePathStyle: true`、区域和静态凭据。仅创建写入在单次 PUT 或分片完成请求中使用 `If-None-Match: *`，由服务端原子检查。超过 16 MiB 的文件使用分片上传。
- [x] 验证 AWS SDK 的分片校验头与对象港兼容。失败或取消时尽力中止已知的上传 ID。分片完成的响应丢失时先用原上传 ID 和相同参数重试。结果仍无法确认时返回状态未知，不发起覆盖写入。
- [x] 区分输入错误、鉴权错误、对象冲突、配额不足、网络失败和本地 I/O 错误。配额响应即使为 HTTP 403，也按 S3 错误码识别。目录列表限制单页结果并返回续页令牌。
- [x] 运行 `go test ./internal/ai/harbor -count=1` 和 `go vet ./internal/ai/harbor`。

## 任务 3 · `objectharbor` CLI

新建 `cmd/objectharbor/main.go`、`internal/ai/cli/root.go`、`internal/ai/cli/configure.go`、`internal/ai/cli/objects.go`、`internal/ai/cli/output.go`、`internal/ai/cli/cli_test.go` 和 `docs/contracts/object-harbor-cli.md`，修改 `Makefile`。

交付 `configure`、`doctor`、`ls`、`stat`、`read-text`、`put`、`get`、`presign`，并为 `mcp serve` 保留命令入口。

- [x] 使用 `httptest.Server` 编写失败测试，覆盖 `0600` 配置、`doctor --json`、拒绝重复写入、`read-text` 拒绝二进制、有界读取、安全下载路径、有效期检查与纯 JSON 标准输出。
- [x] 运行 `go test ./internal/ai/cli -run TestCommand -count=1`，确认实现前失败。
- [x] 使用 Cobra 解析命令。向 stderr 输出进度，向 stdout 输出 JSON 结果。`put` 默认仅创建，覆盖须传入 `--overwrite`。
- [x] 实现 `configure` 和 `doctor`。`doctor` 输出端点、桶、区域和认证状态。
- [x] 记录 `OBJECT_HARBOR_ENDPOINT`、`OBJECT_HARBOR_BUCKET`、`OBJECT_HARBOR_REGION`、`OBJECT_HARBOR_ACCESS_KEY`、`OBJECT_HARBOR_SECRET_KEY`、`OBJECT_HARBOR_PROFILE` 和 `OBJECT_HARBOR_CONFIG`。退出码使用 `0` 成功、`2` 输入无效、`3` 鉴权或权限错误、`4` 远端操作错误、`5` 本地 I/O 错误。
- [x] `presign` 默认有效期五分钟，最多七天，要求明确授权。结果仅写入命令输出。说明链接授权访问指定对象键。对象被覆盖后，仍有效的链接可能读取新内容。凭据吊销或到期会让链接提前失效。
- [x] 在 `Makefile` 加入 `ai-cli`，运行 CLI 测试和 `go run ./cmd/objectharbor --help`。

## 任务 4 · 本地 MCP stdio 服务

新建 `internal/ai/mcp/server.go`、`internal/ai/mcp/tools.go` 和 `internal/ai/mcp/server_test.go`，修改 `cmd/objectharbor/main.go`、`go.mod`、`go.sum` 和 `Dockerfile`。

默认工具为 `harbor_list_objects`、`harbor_get_object_metadata`、`harbor_read_text`。用户可在启动命令中设置 `--artifact-dir <目录>`，启用 `harbor_upload_artifact` 与 `harbor_download_artifact`。生成分享链接和显式覆盖通过 CLI 进行。用户通过启动配置授予目录访问，工具调用只提交相对路径和对象键。

- [x] 将 `go.mod` 和 API Docker 构建统一到 Go 1.26.12。以官方 Go MCP SDK `v1.9.1` 为候选，在锁定 SDK 及传递依赖前核验兼容性与已知安全通告。使用选定版本通过 Go、Ent 与 Docker 构建，再写入验收记录。[Go MCP SDK v1.4.1 安全修复及 Go 版本要求](https://github.com/modelcontextprotocol/go-sdk/releases/tag/v1.4.1)
- [x] 使用 SDK 客户端对 stdio 进行 `initialize`、`notifications/initialized`、`tools/list`、`tools/call` 测试。验证默认只注册三个读取工具，设置产物目录后才出现文件传输工具。
- [x] 运行 `go test ./internal/ai/mcp -run TestMCP -count=1`，确认实现前失败。
- [x] 文件参数只接受指定产物目录下的相对路径，由 `os.Root` 限制目录边界，避免检查与打开之间的竞态。上传只读普通文件，下载在产物目录内写入同目录临时文件，通过 `os.Root.Link` 原子发布且拒绝覆盖，失败清理临时文件。测试绝对路径、`..`、越界符号链接和目标已存在。
- [x] 文本读取按 UTF-8 字符边界截断，并返回 `truncated`。拒绝二进制和无效编码。按序列化结果校验 512 KiB 上限，将文件正文作为外部数据返回。日志写 stderr，stdout 留给 MCP 协议。
- [x] 运行 MCP 测试和 `tools/list` 的 stdio 冒烟验证。

## 任务 5 · 仓库 Skill

新建 `skills/object-harbor/SKILL.md`、三个脱敏示例和 `skills/object-harbor/skill_test.go`，更新 `README.md`。

- [x] 使用标准 Skill frontmatter 编写中文说明，包含适用场景、产物命名、读写流程和异常处理，约定对象键 `ai-artifacts/<project>/<run-id>/<filename>`。
- [x] 指导 Agent 先运行 `doctor`，按约定键名仅创建上传，通过 `read-text` 有界读取文本，通过 `get` 下载二进制，在覆盖或分享前取得确认。
- [x] 上传结果包含对象键、字节数、ETag 和运行标识。提示词、日志和工具输出均隐藏密钥。
- [x] 提供 `skills/object-harbor/examples/codex.toml`、`skills/object-harbor/examples/claude-code.json` 和 `skills/object-harbor/examples/mcp.json`。配置通过环境注入凭据。用示例命令启动发布二进制，通过 stdio 客户端验证初始化与工具名。
- [x] `TestSkill` 校验 frontmatter、示例解析和必要引用。通过独立 PostgreSQL 的端到端用例验收归档和回读。用含操作请求的测试报告确认正文按数据返回，并验证覆盖、分享开关及文件路径由工具约束。
- [x] 重新运行 Skill 测试和 `git diff --check`。

## 任务 6 · 端到端验收与 CI

新建 `internal/app/ai_integration_test.go`，复用 `.github/workflows/verify.yaml` 的 Go 作业和 PostgreSQL 服务。更新 `.github/workflows/build.yaml`、`README.md` 和 `docs/contracts/object-harbor-ai.md`。

- [x] 复用任务 1 的独立测试环境搭建方式，验证 CLI 上传报告、MCP 列出并读取同一份报告。两个客户端使用同一测试桶凭据。CLI 上传 32 MiB 分片产物，MCP 在显式启用的产物目录下载并比对内容。CLI 验证预签名 GET 字节一致。
- [x] 验证凭据轮转后旧凭据失效、只读凭据无法上传、二进制文本读取被拒绝、超限文本有截断标记、路径穿越被拒绝。
- [x] 在测试环境设定独立的 `DATABASE_URL` 和 `CONFIG_SECRET`，运行 `go test -tags=integration ./internal/app -run '^TestAIIntegration$' -count=1 -v`，确认全部通过。
- [x] 在 CI 使用临时测试凭据，运行 Ent 生成、Go 测试、Skill 校验、CLI 帮助、MCP 工具发现和独立 AI 集成测试。
- [x] 运行 `go generate ./ent` 并验证生成前后 Ent 工作区差异一致。运行 `go test ./...`、`go test -p 1 -tags=integration ./internal/...`、Skill 测试和 `git diff --check`。
- [x] 提供 Linux 和 macOS 的 amd64、arm64 客户端二进制及 SHA-256。发布工作流校验构建产物。README 提供客户端安装、S3 凭据配置、Skill 与 MCP 接入及端到端示例。
- [x] 在本机 Codex 和 Claude Code 宿主中验证配置解析。
- [x] 在已登录的 Codex 中验证模型发起的工具调用。
- [ ] 在可调用模型的 Claude Code 环境中验证模型发起的工具调用。
- [ ] 推送后核验 GitHub Actions 的实际运行结果和 GitHub Release 的五项客户端资产。

## 后续阶段 · 远程 MCP

面向云端 Agent 和团队部署服务端托管的 Streamable HTTP MCP，继续复用对象港的文件能力。单独设计数据库支持的 Agent 身份、Agent 级桶授权、OAuth 或等效认证、请求配额、审计事件和管理员控制。现有 S3 桶在轮转时会撤销该桶的旧凭据。共享同一桶的团队场景要先支持按 Agent 独立授权与撤销，再开放远程写入。

## 自审记录

- 已按现有代码核对单桶凭据轮转、条件写入、分片取消的权限判定和配额错误码。P0 的端到端连接和并发验收待实施时执行。
- 在临时模块中，Go 1.24.5 与 SDK `v1.4.0`、Go 1.25.0 与 SDK `v1.9.1` 均通过最小服务编译测试。安全修复从 `v1.4.1` 起要求 Go 1.25。项目级依赖核验及服务端回归列入 P1。
- 已明确 MCP 默认工具、文件目录边界、外发入口、发布产物及 CI 复用。审查范围为计划与现有代码契约。


## 本地验收记录

| 任务 | 验收证据 |
| --- | --- |
| 1 | PostgreSQL 17 与临时存储上通过 `TestAIServiceContract`（0.78 秒）。条件 PUT 和分片完成各只有一个获胜请求，另一请求返回 `412`。重复完成、Range、HEAD、分页、取消后释放分片预留配额、跨桶拒绝和旧凭据及链接撤销均通过。 |
| 2 | `go test ./internal/ai/harbor -count=1` 与 `go vet ./internal/ai/...` 通过。覆盖配置权限、输入限制、UTF-8、错误分类和分片重试。完成响应不确定时用同一上传 ID 重试一次，仍未确认则返回 `outcome_unknown`。 |
| 3 | `TestCommand`、`make ai-cli` 和命令帮助通过。覆盖 JSON 输出、重复写入、覆盖开关、二进制读取拒绝、仅创建下载与分享有效期。 |
| 4 | MCP SDK 锁定 `v1.9.1`。SDK 客户端验证默认三个工具及产物目录启用后的五个工具，覆盖路径边界、有界文本及目标冲突。Go 1.26.12 的 API Docker 镜像构建通过。安全扫描没有客户端可达的已知漏洞，显示一个未命中的标准库模块级通告 `GO-2026-7038`。S3 SDK 更新至 `v1.97.3`，EventStream 更新至 `v1.7.8`。 |
| 5 | `TestSkill` 与 Skill 校验器通过。用 Codex TOML、Claude Code JSON、通用 JSON 中的命令启动实际 CLI 二进制，分别通过 stdio 初始化和工具发现。本机 Codex 解析了命令、参数及环境转发字段，Claude Code 的连接诊断显示 Connected。由模型发起的工具调用仍待实测。 |
| 6 | `TestAIIntegration` 通过（1.78 秒）。CLI 归档与 MCP 回读、32 MiB 分片上传及 SHA-256 下载比对、预签名下载、只读拒绝和轮转撤销通过。全量 Go 测试和 `go test -count=1 -p 1 -tags=integration ./internal/...` 通过。Ent 生成前后现有差异的 SHA-256 一致。两个工作流通过 actionlint，Linux 和 macOS 的 amd64、arm64 客户端均已构建并通过校验。Linux amd64 已执行，另外三个目标完成交叉构建。 |

GitHub Actions 与 Release 上传需在获授权推送后核验。P2 的远程 MCP 与 Agent 独立身份需要单独设计。


## 2026-12-12 复测

- 当前工作区通过全量 Go 测试、AI 客户端竞态检测和独立 PostgreSQL 17 集成测试。单独复跑的 `TestAIServiceContract` 用时 0.53 秒，`TestAIIntegration` 用时 1.36 秒，包含 32 MiB 分片下载比对和凭据轮转。Ent 生成前后工作区差异一致，两个工作流通过 actionlint，四个平台客户端重新构建并通过 SHA-256 校验。
- 用临时 S3 桶和只读凭据运行已登录的 Codex。事件记录确认模型调用 `object_harbor.harbor_read_text` 成功，工具结果和最终回答均包含与测试文件逐字一致的随机内容。
- Claude Code 的启动事件显示 `object_harbor` 已连接。默认模型请求返回 `Not logged in`，尝试 Sonnet 和 Sonnet 4.6 时返回模型不可访问。Claude Code 模型调用待可用的登录会话和模型权限。GitHub Actions 与 Release 实跑待发布验证。

[远程 MCP 与 Agent 身份后续计划](2026-12-12-object-harbor-remote-mcp.md)
