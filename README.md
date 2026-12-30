# Screen 大屏终端与远程运维平台

前端联调请先查看 [Jim 的前端优化建议与验证进度](docs/frontend-feedback.md)。

当前七服务正式版请先阅读 [版本与验证记录](docs/release-management-1.0.9.md) 和 [完整部署快照与恢复](docs/screen110-full-snapshot.md)。下方旧版安装流程不包含全部组网组件。

终端安装后自动打开大屏网址。服务端提供集中运维，终端联网后可按需接入平台。

| 要部署的部分 | 部署方式 |
| --- | --- |
| 运维服务端 | 在 Linux 服务器上运行一键脚本，从 GHCR 拉取 Docker 镜像 |
| 大屏终端 | 在 x86_64 UEFI 设备上使用 ISO 安装，批量安装可使用 PXE |

## 部署运维服务端

准备一台能访问 GitHub、GHCR 和 Docker Hub 的 Linux x86_64 服务器，安装 Docker Engine、Docker Compose 插件（2.23.1 或更新版本）、Bash、OpenSSL 和 curl。

首次部署时，在一个长期保留的目录内执行：

```sh
mkdir -p ~/screen-server
cd ~/screen-server
curl -fLO https://raw.githubusercontent.com/love796-QAQ/screen/main/server-go/deploy-online.sh
bash deploy-online.sh --setup
```

此命令仅用于首次初始化。按[组网登记及升级说明](server-go/docs/headscale.md#远程升级顺序)配置独立 Headscale 和专用管理节点，再执行 `bash deploy-online.sh` 完成正式部署。已有部署先备份并检查组网，勿用初始化模式覆盖。

按提示输入并确认 `admin` 密码。脚本拉取镜像及其配套 Compose 和环境模板，自动生成数据库密码和 SSH 加密密钥并保存到本目录的 `.env`，然后启动服务端、PostgreSQL 和 Redis。

- **登录后台**：浏览器访问 `http://<服务器IP>:18080/admin`，账号为 `admin`。
- **检查服务**：在服务器上执行 `curl -f http://127.0.0.1:18080/healthz`。
- **升级**：回到原目录执行 `bash deploy-online.sh`。服务端会使用新镜像，继续使用原 `.env` 和数据卷。迁移或备份时，应把 `.env` 与数据库备份一起妥善保管。
- **安装指定版本**：将 `SCREEN_SERVER_IMAGE` 设为与部署脚本配套的已发布镜像，旧镜像请使用对应版本脚本。

## 安装大屏终端

到 [Releases](https://github.com/love796-QAQ/screen/releases) 选择 `terminal-v…` 版本，取出所需安装包和 `screen-terminal-SHA256SUMS` 校验文件。尚在验收的草稿由仓库维护者在 Releases 中查看。

**安装器会清空第一块非移动内置硬盘。启动安装前，请确认目标盘和备份。**

- **单台安装**：将 `screen-kiosk-offline-installer-amd64.iso` 写入启动 U 盘，在终端通过 UEFI 从 U 盘启动。按屏幕提示等待安装完成，拔出 U 盘，再从内置硬盘启动。
- **批量安装**：使用同一版本的 `screen-kiosk-pxe-amd64.tar.gz`。在部署端校验后解包，按 [PXE 部署说明](pxe-build/README.md) 配置 DHCP/ProxyDHCP、TFTP 和 HTTP，再让终端从 **UEFI Network/PXE IPv4** 启动。终端已经开启 Secure Boot 时，按说明使用签名网络引导链。

## 配置终端

在终端屏幕按 **`Ctrl+Alt+S`** 打开「设置中心」。

| 要配置的内容 | 操作路径 |
| --- | --- |
| 有线网络 | 「网络设置 → 有线网络参数」。默认使用 DHCP，也可配置静态 IP、网关和 DNS。 |
| 无线网络 | 「网络设置 → 连接 Wi‑Fi」。选择无线网络，输入密码并连接。 |
| 大屏网址 | 「大屏设置」。填写要全屏展示的完整网址，例如 `https://example.com/display`，保存后打开该页面。 |
| 运维平台地址 | 「设备维护 → 运维平台」。填写终端能访问的服务端地址，例如 `http://<服务器IP>:18080`，保存后等待连接。 |
| 终端版本和校时 | 「设备维护 → 系统信息」。查看版本、时区和同步状态，也可设置 NTP 服务器或立即尝试同步。 |

大屏网址留空时，终端显示本地配置引导页。手机和终端接入同一私有局域网后，可扫描引导页上的设置二维码。需要临时直连时，可在「网络设置 → 维护热点」查看连接信息，再从手机打开终端设置。

接入运维平台后，用管理员登录后台，在「网关」中找到该终端，按需要绑定到组织和部门，再确认在线状态。**大屏网址是要显示的页面，运维平台地址是终端上报状态和接受运维的服务地址。**

## 构建与发布

- **服务端**：服务端版本号在 `server-go/cmd/server/version.go`。推送对应的 `server-v…` 标签，GitHub Actions 会将版本镜像推送到 GHCR，并为当前主线版本更新 `latest`。
- **终端**：终端版本号在 `screen-version.txt`。推送对应的 `terminal-v…` 标签，GitHub Actions 会构建和校验 ISO，再从同一份 ISO 生成 PXE 包，最后上传到 Release 草稿。发布前补充签名系统升级包、Agent 独立升级包、适用版本说明及校验清单，通过实机验收后发布草稿。详见 [构建与发布手册](docs/BUILD-AND-RELEASE.md)。
