# PostgreSQL 迁移和运行指标

API 启动时运行内嵌的顺序 SQL 迁移。PostgreSQL 事务与 advisory lock 串行执行迁移，`oss_gateway_migrations` 按文件记录 SHA-256 和应用时间。发布后保留已有迁移文件，后续变更追加新文件。来自 `438edb5` 的完整 Ent 数据库可登记基线后执行增量迁移，既有分片和文件密文保留原读取路径。

## 升级与恢复

停止所有写入实例，在同一时间边界备份 PostgreSQL、本地存储卷、远端对象以及 `CONFIG_SECRET`。在独立数据库先演练恢复并执行迁移。

```bash
pg_dump --format=custom --file=object-harbor.dump "$DATABASE_URL"
pg_restore --exit-on-error --dbname="$RESTORE_DATABASE_URL" object-harbor.dump
DATABASE_URL="$RESTORE_DATABASE_URL" ./oss-gateway-api --migrate-only
psql "$RESTORE_DATABASE_URL" -c 'SELECT name, applied_at FROM oss_gateway_migrations ORDER BY name'
```

本地启动需要原部署使用的 `CONFIG_SECRET`。恢复存储卷和远端对象后，从文件库及 S3 验证已有对象、分享链接和未完成分片，再开放写入。需要回退时，使用升级前的数据库及存储快照，并启动与快照匹配的 API 镜像。

Telegram 私有对象的密文文档保存在配置的聊天中，其顺序和消息引用保存在 PostgreSQL 的 `private_files.storage_parts`。恢复时需要同一组文档、可读取文档的原机器人、原 `CONFIG_SECRET` 和与文档一致的数据库备份。

## Prometheus

在发布环境设置 `METRICS_TOKEN`，让采集器从 API 容器的 `/metrics` 路径抓取，携带 Bearer 令牌。默认关闭该路由。Compose 同一网络内可使用 `api:18473` 作为目标。

- `oss_gateway_http_request_duration_seconds` 按 API 或 S3 监听、HTTP 方法和状态记录。使用 `_count` 聚合请求量与失败。
- `oss_gateway_http_transferred_bytes_total` 计入服务实际读取的请求体和写出的响应体。
- `oss_gateway_worker_duration_seconds` 按后台工作与执行结果记录扫尾任务和轮询。轮询计数包含无任务的调用。
- `oss_gateway_database_connections`、`oss_gateway_database_connection_waits_total` 和 `oss_gateway_database_connection_wait_seconds_total` 采集 Go 数据库连接池状态。
- `oss_gateway_queue_items` 统计副本、直传、私有文件清理和分片暂存清理队列。`oss_gateway_queue_query_success` 为 0 时，本次抓取未取得队列深度。
