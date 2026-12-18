# 91 服务器完整部署快照与恢复

适用于 /opt/screen110 的七服务 Compose 部署。工具仅供专用 Linux 主机使用，需 root、Docker Compose v2、GNU tar、Python 3、flock 和足够磁盘空间。日常数据库备份继续使用 backup-screen110.sh。

## 创建与核验

将 scripts 下三个工具放到同一目录，在源机以 root 执行

```bash
bash snapshot-screen110.sh
python3 verify-screen110-snapshot.py /var/backups/screen110-full/screen110-full-YYYYMMDDTHHMMSSZ.tar.gz
```

每次创建独立压缩包和同名 .sha256 文件。快照含应用配置、密钥、证书、程序、网页、更新文件、运行镜像、PostgreSQL 逻辑备份、SQLite 在线备份、管理节点身份卷。Redis 使用空缓存启动，用户需重新登录。数据库之间没有统一事务时间点，业务写入繁忙时建议先安排维护窗口。卷在线打包可能遇到文件变动，失败时重新执行。成功后仅清理该目录中超过 14 天的完整快照及对应校验文件。原日常备份目录不受影响。

快照为明文，包含私钥和业务数据。限制访问权限，使用加密存储和安全传输。校验和用于检查损坏，无法证明来源真实性。

## 恢复到全新服务器

准备同架构 Linux、Docker Engine 和 Compose v2，确认域名、证书、网络入口及防火墙安排。保留源服务器，避免新旧组网控制面同时对外提供服务。恢复要求目标机没有 /opt/screen110、同名 Compose 项目或命名卷。工具会加载镜像并设置镜像标签，适用于专用新服务器。

通过安全通道传输压缩包、同名 .sha256 及三个工具到新机的受限目录。先核验，再执行恢复

```bash
python3 verify-screen110-snapshot.py /secure/path/screen110-full-YYYYMMDDTHHMMSSZ.tar.gz
sudo bash restore-screen110.sh /secure/path/screen110-full-YYYYMMDDTHHMMSSZ.tar.gz
cd /opt/screen110
docker compose -p screen110 ps
```

脚本先创建容器并恢复卷，再启动 PostgreSQL 导入数据库，随后启动其余服务。检查七个服务状态、管理端登录、设备连接与更新下载。正式切换入口前验证新机，避免相同组网身份同时在线。

失败时脚本保留隔离暂存目录及已创建的资源供排查。检查日志、容器和卷后由管理员确认清理范围。切勿在已有实例上执行恢复或直接运行全局清理命令。暂存目录含敏感数据，验收后安全清理。

## Windows 加密副本

在受信任的 Windows 用户会话执行 server-go/scripts/screen110-full.ps1，从 91 拉取最新完整快照，按块使用当前用户 DPAPI 加密，解密校验后保存到 Documents/Screen91-Backups。重复运行会校验已有同名副本。

仅校验时使用 -RestoreFile 指定 .blocks 文件。解密还原时再加 -OutputArchive 指向新的完整 .tar.gz 路径，脚本会同时写出 .sha256 文件。输出含明文密钥，只能写入受限目录。必须保留原 Windows 用户的 DPAPI 密钥及可用的用户配置文件。异机恢复前先验证解密，不要把加密文件单独当作可移植明文包。
