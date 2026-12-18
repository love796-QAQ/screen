# 91 新管理端备份与恢复

适用于 /opt/screen110 和 screen110_ts。旧平台使用独立数据，不要在旧平台目录执行。

## 备份

每日北京时间 03:15 由 screen110-backup.timer 运行 scripts/backup-screen110.sh，归档位于 /var/backups/screen110，保留约 7 天。手动执行 systemctl start screen110-backup.service，使用 journalctl -u screen110-backup.service 查看结果。检查归档的 sha256sum -c 校验文件。

归档包含管理数据库、Headscale SQLite 在线副本、节点状态、控制端及跳板密钥、TLS、部署配置和更新目录。数据库分别在线备份，重大迁移前应暂停写操作并补做一次备份。登录会话、容器镜像、程序和前端发布包需单独处理。备份含明文敏感材料，仅限 root 读取。整机灾备仍需加密异地副本及对应版本发布包。

## 恢复演练与正式切换

1. 先校验并在权限为 0700 的独立目录解包。使用隔离的 PostgreSQL 16 空库，通过 pg_restore -e 导入 management.dump，核对 schema_migrations、gateways、headscale_client_enrollments。对 headscale.sqlite 运行 PRAGMA integrity_check 并核对 nodes。
2. 正式恢复前保留故障现场的文件和卷。停写并停止新管理端及其组网组件，确保同一节点身份不同时上线。使用匹配版本的程序、页面和镜像。恢复部署配置和密钥，避免覆盖旧平台。
3. 使用已验证的独立数据库卷。将 headscale.sqlite 放到干净的 hsdata/db.sqlite，与备份内 hsdata 的配置和密钥配套。不可混入旧 WAL、SHM。将 state/node 放回管理节点专属卷的 node，恢复原有文件权限。
4. 先启动数据库、Redis、Headscale，再启动管理节点、管理端和入口服务。确认节点身份、授权及到期状态，逐条核对备份后撤销的授权和分享，确认前不开放公网分享。验证网关与策略后再恢复访问。Redis 会话重新登录。
