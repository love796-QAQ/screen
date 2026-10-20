# 网关1.1.1 / 管理平台1.0.2 发布记录（2026-10-20）

本次按用户要求保持版本号，提交2Mbps调整、部署管理平台Docker，并只生成网关ISO；没有生成PXE、覆盖Downloads/ServaRoot、刻录U盘或升级物理网关。

## 冻结源码与制品

- 制品源码：`2716a21fd7af5d360e09e629b96614ba41e90fa6`，构建从该提交的 `git archive` 干净源码开始。后续发布记录提交不改变此制品的源码版本。
- 网关/Agent：`1.1.1`；管理平台：`1.0.2`。实时桌面最高等比1920×1080，RFB发送上限约2Mbps（250,000字节/秒，不含网络封装）；截图刷新规则和画质参数未改变。
- ISO：`deploy-artifacts/screen-images-1.1.1-20261020/screen-kiosk-offline-installer-amd64-1.1.1-20261020.iso`，1,138,622,464字节。
- ISO SHA256：`f20cd7c7b090f198647a4af6606c8ec813f35253330d21ef2fada06a1562b53a`。同目录有 `.sha256`、构建日志、内容比对及虚拟机证据。
- Docker包：`deploy-artifacts/platform-1.0.2-2716a21/remote-ops-server-1.0.2-docker.tar.gz`，6,079,600字节；SHA256 `8bd8451e4819252226d33ae853d9f1d2196eaa4d132382e0873c7824c9a9b128`。同目录有 `.sha256`、源码和构建上下文归档、部署记录及装载说明。
- 制品和原始日志位于本地ignored目录，不纳入Git。另见仓库根目录 `RELEASE-SHA256-1.1.1.txt`，旧版本的校验记录未重写。

## 管理平台部署

服务器：`91.213.189.202`。本机使用干净源码和仓库Dockerfile的静态编译参数构建Go程序；91上按原Dockerfile完整运行阶段构建Docker镜像，复制同一提交的完整web资源，不叠加旧应用镜像。

- 标签：`remote-ops-server:1.0.2`。
- 镜像OCI索引ID：`sha256:f224f4203ac375fd54bbd49a899ba9d642436a11763be8b198a4d79fb2454ad0`。
- 程序SHA256：`128b064004e7454a98874b9822bb8a6db9de268aef083224ea838594c1e9f109`。
- 回滚标签：`remote-ops-server:pre-1.0.2-20261020-122232`。
- 备份：`/var/backups/remote-ops-1.0.2-20261020-122232/`，包含原compose配置、部署前数据库备份及制品源码归档。
- 仅重建server容器，PostgreSQL/Redis容器保持原有运行；新容器非root运行，RestartCount=0，健康检查 `version=1.0.2`，`ok/postgres/redis` 均为true。
- 已验证导出Docker包的版本/提交标签、OCI索引以及所有blob哈希。管理端权限、固定WebSocket路径双向转发和版本定向测试通过；没有使用用户登录态完成公网远控全流程验收。

## ISO构建与内容审核

遵循 [构建手册](BUILD-AND-RELEASE.md) 的 `agent/build.sh → iso-build/build.sh → manual-package.sh → verify-iso.sh`，在WSL Debian的Linux文件系统构建，仅复用软件包缓存，不复用旧rootfs。预配置展示网址为空。

- 封装内嵌校验及最终独立校验均为 `ISO_RELEASE_CHECK=PASS`；`RUNTIME_SCRIPT_CHECK=PASS scripts=13`。
- 最终ISO内27份应用/配置与本次源码、编译产物一致；x11vnc及相关运行依赖实际存在。
- 无设备Agent身份、SSH主机密钥或运行状态；machine-id为空。维护热点密码为固定值，已有SSID生成逻辑保持。
- 保留静默、零等待隐藏菜单及自动安装策略；shim和签名GRUB字节与此前r2一致，未改安全启动链。
- 内核：`6.12.113+deb13-amd64`；live-build `1:20250505+deb13u1`，shim-signed `1.51~1+deb13u1+16.1-2~deb13u1`，签名GRUB `1+2.12+9+deb13u2`。其余工具版本及源码指纹保存在制品目录。
- 源码检查：安装器60项、维护组件22项（含实际nft语法检查）、镜像6项及Agent Go全包通过；本次没有将既有平台web_rewrite的历史失败描述为全仓库测试通过。

## 隔离虚拟机验收

只使用8GiB Linux文件系统稀疏测试盘，未连接物理磁盘。Microsoft密钥预置的OVMF、SMM及Secure Boot固件启用，4GiB内存安装，2GiB内存从硬盘运行。

- 同一最终ISO完成自动安装；安装后客机内读取SecureBoot变量确认值为1。
- screen-kiosk、screen-terminal-control、screen-maintenance、canteen-agent四服务均active，无失败单元。
- 网关v1.1.1、Agent1.1.1；展示网址及平台默认配置为空。安装器和live启动后端、initramfs中的live脚本已清理。
- 未配置页二维码、1920×1080/60Hz选择、100%缩放、Ctrl+Alt+S设置中心及网页HTTP200检查通过。
- 普通硬盘重启后，磁盘标记、machine-id、SSH主机公钥和Agent身份均保持。
- 再次从最终ISO默认启动时明确提示已安装系统并跳过安装；随后硬盘启动复验确认标记及上述三组身份hash仍保持。
- 同一最终ISO原GRUB第二项明确含 `kiosk.force=1`；没有编辑ISO或启动参数。该项完成强制重装后，以2GiB内存硬盘启动验证旧标记消失，machine-id、SSH主机公钥和Agent身份三组hash全部重新生成；SecureBoot=1、四服务active、无失败单元，安装器程序/服务及两个target链接均已清理，x11vnc实际可执行。主模型独立比对了普通重启、ISO保护和强制重装三组客机证据。验收QEMU已关停。

物理Wi-Fi/热点发射、DHCP、不同显示器及固件不属于本轮虚拟机证明范围；本轮未生成或验收网络启动制品。此前181的SSH握手失败，未应用固定热点密码，不能据本ISO生成推断其已升级。
