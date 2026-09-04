# 极简 Linux 大屏终端（x86 / Debian 13）

## v4 构建基线与状态

最终交付必须使用 `iso-build/build.sh` 后再运行 `iso-build/manual-package.sh`。`live-image-amd64.hybrid.iso` 只是中间产物，不能直接改名交付。`manual-package.sh` 会自动执行 `verify-iso.sh`；只有打印 `ISO_RELEASE_CHECK=PASS` 的最终 ISO 才可交付。ISO 与 PXE 必须从同一最终 ISO 生成；功能配置应一致，但 Debian 软件包变化会导致字节哈希不同。

已实现：统一设置菜单与 `Ctrl+Alt+S`、删除旧快捷键和“返回大屏”、GTK 主题、Chromium 256/64 MB 缓存、已安装系统启动静默、服务输出隐藏、自动安装与检测后 15 秒重启、安装器清理、APT/journald 限制，以及按约定保留 root 登录/密码/自动安装流程。

后续实现（当前 ISO/PXE 均未完成或不一致）：

1. **网络配置即时生效**：已连接网络时，在设置界面保存 IP、网关、DNS 等变更后，NetworkManager 当前连接不会自动重新激活；应在保存成功后安全地重连该连接，并提示会短暂断网。删除并重建旧连接只是当前的手动绕过方法，不是根因。
2. **ISO 安装器静默启动**：隐藏安装器 GRUB 菜单和 3 秒倒计时；隐藏安装器内核启动、以及安装完成重启阶段的 `OK`/内核/systemd 输出。
3. **PXE 启动一致性**：PXE `boot.ipxe` 与交付目录 `grub.cfg` 使用和 U 盘 ISO 相同的完整静默参数，并移除旧 v3 文本。
4. **安装器界面体验**：继续验证并统一安装进度/错误界面的中文字体、进度表述和视觉样式；正常时只显示清晰的阶段与百分比，失败时再显示诊断信息。

完整复刻步骤和发布检查见 [`iso-build/README.md`](iso-build/README.md) 与 [`pxe-build/README.md`](pxe-build/README.md)。

本套件把一台普通 x86 小主机部署为单用途大屏：启动后自动进入 Chromium 全屏展示指定网址；浏览器退出或崩溃会自动恢复。桌面不显示菜单、面板或屏保。

## 适用范围

- 设备：x86_64 小主机、迷你 PC 或旧电脑；建议 2 核 CPU、4 GB RAM、32 GB SSD。
- 系统：Debian 13（Trixie）**最小安装**，安装时勾选 SSH server 和 standard system utilities，不选桌面环境。
- 网络：优先有线 DHCP；Wi-Fi 可由管理员在终端执行 `nmtui` 配置。

## 部署前修改

编辑 `install-screen.sh` 顶部的两个变量：

```sh
SCREEN_URL='https://example.com/public-screen'
ADMIN_USER='screenadmin'
```

将网址替换成实际大屏地址。`ADMIN_USER` 是安装完成后用于维护的系统管理员账户；请先在 Debian 安装期间创建同名用户，或改为实际用户名。

## 安装

1. 将整个目录复制到目标 Debian 机器，例如 `/opt/screen-setup`。
2. 执行：

```sh
cd /opt/screen-setup
sudo bash install-screen.sh
```

3. 重启：`sudo reboot`。

首次重启后会自动登录专用的 `screen` 用户并全屏打开网页。

## 管理与恢复

- 有线/Wi-Fi 配网：按 `Ctrl+Alt+F2`，用管理员登录，执行 `sudo nmtui`；配置完成后按 `Ctrl+Alt+F1` 返回大屏。
- 修改网址：编辑 `/etc/screen-kiosk.conf` 中的 `SCREEN_URL`，然后 `sudo systemctl restart screen-kiosk`。
- 临时退出全屏浏览器：`Alt+F4`。服务会在约 3 秒后自动启动它；维护期间可先 `sudo systemctl stop screen-kiosk`。
- 恢复大屏：`sudo systemctl start screen-kiosk`。

## 安全与运行策略

浏览器以无管理员权限的 `screen` 用户运行，禁用首次运行提示、密码保存和下载提示；不保存浏览器会话。系统没有常规桌面菜单。仍应在路由器或防火墙侧限制该设备访问范围，并定期安装安全更新。

脚本不会改动磁盘分区、不会删除用户数据；它会安装必需软件并写入列出的 `/etc` 配置文件。
