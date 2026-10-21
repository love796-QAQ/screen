# 设置功能部署记录：2026-10-21

部署当前工作副本已实现的网络、网页、本地菜单、时间及维护功能；不包含尚处方案阶段的在线升级功能。版本号保持管理端 1.0.2、网关 v1.1.1。本次未提交源码，制品对应 HEAD `280eafa450068cb3eeb3d27df040f02fd933e976` 加工作副本改动，不能只从该提交复现本次二进制。

## 管理端

- 主机：91.213.189.202，应用端口 18080。
- 当前镜像：`remote-ops-server:settings-20261021T082757Z`，同时标记为原 Compose 使用的 `remote-ops-server:latest`。
- 镜像 ID：`sha256:d387bb0b66269a0f21f1c60c3449e2b90327e753c211530afd03e6e7a8b66347`。
- Server SHA-256：`7edf580abe3b4f02668bdce303a58faf5dcf6059c929e3643a3ed4b2e2a8123f`。
- 备份：`/var/backups/remote-ops-settings-20261021T082757Z`，包含原 Compose 与数据库 dump。
- 回滚镜像：`remote-ops-server:pre-settings-20261021T082757Z`。
- 仅替换 Server 二进制层，保留线上 Web 资产、Compose、数据库和 Redis；未变更数据库结构。
- 验证：容器运行且重启计数为 0，healthz 的应用、PostgreSQL、Redis 均通过。

回滚时在 `/opt/remote-ops` 将回滚镜像重新标记为 `remote-ops-server:latest`，然后执行原有 Compose 的 Server 重建命令；此次无需恢复数据库。

## 网关

- 主机：192.168.1.86。SSH 密钥变化已由用户确认设备身份，本次部署固定核对确认后的 ED25519 公钥。
- 最终备份：`/var/backups/screen-settings-20261021T083103Z`。
- 首次保守回退备份：`/var/backups/screen-settings-20261021T082911Z`。该次新服务启动正常，但验收脚本错误依赖镜像中不存在的 curl，触发回退。改用 Python 标准库校验后重新部署成功，没有额外安装 curl。
- 安装并校验 Agent、terminal-control、本地 GTK、维护脚本、未配置页及对时 Polkit 规则；未变化的组件同样核对摘要。
- 终端控制二进制 SHA-256：`8497c0bd29a85914b084a5b05829243995b50286a9161362e4f30aecdd233d8d`。
- 本地 GTK SHA-256：`2dd951db4e1f7588fdfd978265dd026a1c75b7cecf439a254217380999be2711`。
- 维护脚本 SHA-256：`c185e5dee1774adccbd20af738ee59e4066f5303f60cf06a08fcec1a15a0f277`。
- Wi-Fi 仍连接 zyxkj_5G，地址为 192.168.1.86/24，热点按策略保持关闭。
- 大屏启动网址、平台配置、Agent 密钥及设备身份摘要保持一致；大屏主进程 PID 603 未变化。
- NTP 已启用且已同步，使用 ntp.aliyun.com；时区为 Asia/Shanghai。
- 网关管理端地址原本为空，本次保留。因此 Agent 服务运行正常，但尚未连接或绑定管理平台，需要后续配置和绑定。

验证包括：四个核心服务 active；信息、网络、已保存 Wi-Fi、热点、事务状态、时间、Agent 和远程桌面状态 API 正常；1440px 与 390px 实际网页无脚本错误、无横向溢出，选项卡、弹窗和手动网络入口正常；以 screen 用户运行本地菜单扫描代码，获得 8 个网络且只有 1 个活动标记。未试连其他 Wi-Fi、修改 IP、切换热点或重启整机。

回滚时按备份中的原路径恢复相应程序和规则，重启 screen-terminal-control、screen-maintenance；Agent 二进制未变化，不需要为本次改动重启大屏。

本地部署证据位于 `deploy-artifacts/settings-deploy-20261021/`，含源码快照与清单、制品、摘要、镜像构建日志、部署记录、接口结果及实际界面截图；这些生成物不纳入源码 Git。本次没有生成 ISO 或 PXE。


## 后续：应用在线更新功能

同日追加部署到管理端 91.213.189.202 与网关 192.168.1.86：管理员上传并发布签名包；本地和网页设备维护提供检查、下载、安装、取消下载及状态；已绑定且在线的网关可通过现有权限通道远程检查、下发升级。未绑定设备可从配置的管理端公开只读发布接口检查，不因此获得远程控制授权。

当前没有发布任何升级包，也没有执行真实应用升级。86 的管理端地址保持原状为空；已验证检查请求通过 screen 用户及 Polkit 启动 root oneshot，并明确返回“尚未配置管理端地址”。已验证公共来源无发布时返回无更新、本地 HTTP 不能调用远程 start、桌面和手机更新页面无横向溢出。

管理端回滚备份：`/var/backups/remote-ops-updates-20261021T092145Z`（原镜像、Compose、数据库）；网关初始完整备份：`/var/backups/screen-online-updates-20261021T092533Z`，最终界面修订备份：`/var/backups/screen-online-updates-20261021T092818Z`。未改变网关管理地址、设备身份、网络与大屏网址，未生成 ISO/PXE。

验证包含 Agent Go 全套、管理端更新和终端转发定向测试、浏览器20项、本地窗口25项加系统更新4项、签名/恶意包/断点续传及沙箱安装回滚恢复测试。真实设备升级、硬断电和实际 systemd 启动恢复尚未破坏性实测。签名构建及首次信任根安装参见 `agent/UPDATES.md`，服务端发布接口参见 `docs/online-updates-server.md`。
