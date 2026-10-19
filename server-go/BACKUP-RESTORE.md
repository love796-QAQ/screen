# 远程运维平台备份与恢复

在 Server 目录执行 `./backup.sh`，会在 `backups/` 下生成一个带时间戳的目录，包含 PostgreSQL 业务数据、Redis 快照、当前 Compose/Schema 以及完整性校验文件。

恢复前先停掉 Server 容器，并保留原 PostgreSQL 卷作为可回退副本。确认目标卷可被覆盖后执行：

```sh
docker compose -p remote-ops -f docker-compose.offline.yml stop server
POSTGRES=$(docker compose -p remote-ops -f docker-compose.offline.yml ps -q postgres)
cat /path/to/remote_ops.dump | docker exec -i "$POSTGRES" pg_restore -U remote_ops -d remote_ops --clean --if-exists
docker compose -p remote-ops -f docker-compose.offline.yml up -d
```

恢复后必须访问 `/healthz`，并在管理页确认已绑定网关重新在线。Redis 是缓存，通常不需要恢复。
