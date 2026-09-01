# 极简 Linux 大屏终端（x86 / Debian 12）

本套件把一台普通 x86 小主机部署为单用途大屏：启动后自动进入 Chromium 全屏展示指定网址；浏览器退出或崩溃会自动恢复。桌面不显示菜单、面板或屏保。

## 适用范围

- 设备：x86_64 小主机、迷你 PC 或旧电脑；建议 2 核 CPU、4 GB RAM、32 GB SSD。
- 系统：Debian 12（Bookworm）**最小安装**，安装时勾选 SSH server 和 standard system utilities，不选桌面环境。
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
