# ISO / PXE 构建与发布操作手册

此文件是当前构建入口。历史 `v5` 文件名、旧 release 记录和仓库中已有的 `pxe-root` 是历史材料，不能当成当前源码构建产物。管理端是独立 Go 服务，不包含在网关安装镜像内；网关镜像包含 Agent、terminal-control、本地设置和热点维护组件。

显示模式在图形会话启动、浏览器运行前按 `3840×2160 → 2560×1440 → 1920×1080 → 1280×720` 选择设备声明支持的最高档，再选择该档最高刷新率，忽略推荐标记。不主动选择 4096×2160 或交错模式；无匹配模式或设置失败时保持当前模式，不强造显示器未声明支持的模式。每个已连接输出独立选择。此后加入的显示策略不在此前 R3 制品中，需重新打包才能随镜像交付。

Chromium 使用 `--force-device-scale-factor`：活动主输出为 3840×2160 时取 2（200%），1080p 和其他分辨率均取 1（100%）。没有活动输出或查询失败也取 1。每次浏览器启动前重新查询当前模式；`screen-display-mode --scale` 只查询、不改变输出。此缩放策略及下述热点语法修复晚于最初的 1.1.0 制品，需要重新打包后才包含在 ISO/PXE 中。

## 1. 环境和输入

使用联网 Debian 13 amd64（可使用 WSL2），root/sudo 权限，建议至少 4GB 内存、30GB 可用磁盘。解压、校验和压缩期间实际占用更多空间，应先运行 `df -h` 和 `free -h`。工作目录放 Linux 文件系统，不在 Windows 挂载盘直接运行 live-build。保留 `iso-build/cache`，其余生成目录由构建脚本重建。

```sh
sudo apt-get update
sudo apt-get install -y git golang-go live-build debootstrap xorriso isolinux syslinux-common \
  shim-signed grub-efi-amd64-signed grub-efi-amd64-bin dosfstools mtools squashfs-tools python3 nftables util-linux
go version
```

Go 必须满足 `agent/go.mod`（Agent 当前要求 Go 1.27.4；`server-go/go.mod` 为 Go 1.23）。Go 1.21+ 默认 `GOTOOLCHAIN=auto`，构建机自带的 `golang-go` 版本较旧时会自动下载所需工具链，因此 Go 工具链下载和 Go 模块下载都需要网络；完全离线构建须预先准备对应工具链和模块缓存。构建时只需要源码、依赖包和网络，不需要旧 ISO、offline-kit 或本机缓存。建议从刚提交的 commit 创建干净 checkout，记录 `git rev-parse HEAD`。

## 2. 从仓库根目录构建

以下命令须逐步成功后继续，不能忽略退出码。不要同时在同一 checkout 执行多次构建。

```sh
git status --short
sh agent/build.sh
(cd agent && go test ./cmd/agent ./cmd/terminal-control)
# 留空是合法设置：安装后展示带网络设置二维码的未配置页。
printf '\n' > iso-build/screen-kiosk-url.txt
# 若需预配置，改为 printf '%s\n' 'https://your.example/screen' > iso-build/screen-kiosk-url.txt
sudo sh iso-build/build.sh
sudo sh iso-build/manual-package.sh
sudo sh iso-build/verify-iso.sh iso-build/screen-kiosk-offline-installer-amd64.iso
sudo sh pxe-build/build-pxe.sh \
  iso-build/screen-kiosk-offline-installer-amd64.iso '' /var/tmp/screen-pxe-release
(cd /var/tmp/screen-pxe-release && sha256sum -c SHA256SUMS)
tar -C /var/tmp -czf screen-kiosk-pxe-amd64.tar.gz screen-pxe-release
sha256sum iso-build/screen-kiosk-offline-installer-amd64.iso screen-kiosk-pxe-amd64.tar.gz
```

PXE 第二个参数应与期望的预配置网址一致；空参数表示未配置。PXE 的 `kiosk.url=` 参数来自生成的启动配置，不是客户端下载 HTTP 根目录的 txt 文件。自建 GRUB 配置时也必须同步该参数。以上输出目录位于仓库外，避免将制品、缓存和凭据混入源码。

最终 ISO 是 `iso-build/screen-kiosk-offline-installer-amd64.iso`，同时交付其 `.sha256`。`live-image-amd64.hybrid.iso` 只是中间产物，禁止重命名交付。最终 ISO 必须出现 `ISO_RELEASE_CHECK=PASS`；PXE 必须从这一最终 ISO 提取，当前源码/二进制与 ISO 不一致会被拒绝。发布函数先完成临时构建再替换旧文件，失败恢复旧版本；这不是断电事务保证，正式替换前仍需备份。

若 sudo 未保留环境变量，使用 `sudo env CANTEEN_AGENT_BINARY=... SCREEN_TERMINAL_CONTROL_BINARY=... sh ...` 显式传入覆盖项。默认构建无需这些变量。不要把 STAGE/ROOTFS/OUT 自定义成输入目录或互相重叠的目录。

## 3. 新建 UEFI Secure Boot PXE 服务

PXE 构建输出 8 个内容文件（含按本次版本和网址生成的 `grub.cfg`），不包含固件引导链。`boot.ipxe` 是 iPXE 启动配置，`grub.cfg` 可直接复制为 TFTP/HTTP 根目录及 `grub/` 下的 GRUB 配置（已使用 `${net_default_server}` 与本次 `kiosk.url=`），不能代替以下 Secure Boot 链。已有 ServaRoot 升级应先完整备份，再替换本次生成的内容，保留已验证的签名文件和模块。

首次准备 TFTP/HTTP 公共根目录时，在 Debian 构建机获取配套的签名文件和模块：

```sh
sudo install -m 0644 /usr/lib/shim/shimx64.efi.signed /var/tmp/screen-pxe-release/shimx64.efi
sudo install -m 0644 /usr/lib/grub/x86_64-efi-signed/grubnetx64.efi.signed /var/tmp/screen-pxe-release/grubx64.efi
sudo mkdir -p /var/tmp/screen-pxe-release/grub
sudo cp -a /usr/lib/grub/x86_64-efi /var/tmp/screen-pxe-release/grub/
```

这里必须使用签名的 **grubnetx64**，重命名为 `grubx64.efi` 供 shim 加载，不能拿 ISO 的磁盘版 GRUB 替代。shim、GRUB、模块来自同一套构建机软件包。`build-pxe.sh` 已将本次 `kiosk.url=` 和版本写入输出目录的 `grub.cfg`（使用 `${net_default_server}`，不写死服务器 IP），把它复制为 `grub/grub.cfg` 并在根目录放同一份以兼容不同前缀即可。自建配置时参考以下形式（需与本次构建的 `screen-kiosk-url.txt` 一致）：

```grub
set timeout=0
set timeout_style=hidden
set default=0
menuentry 'Screen Kiosk Installer' {
    net_bootp
    insmod http
    linux (http,192.168.2.117)/vmlinuz boot=live components quiet loglevel=0 systemd.show_status=0 rd.systemd.show_status=0 udev.log_priority=3 vt.global_cursor_default=0 fetch=http://192.168.2.117/filesystem.squashfs kiosk.url=
    initrd (http,192.168.2.117)/initrd
}
```

替换示例服务器 IP、HTTP 端口及路径；TFTP/HTTP 指向同一目录，UEFI DHCP/ProxyDHCP 启动文件设为 **shimx64.efi**，next-server 为物理局域网地址。不要直接设 grubx64.efi，不要替换为未签名 ipxe.efi。新增这些文件后要重新生成整个部署包的外层校验清单，原 SHA256SUMS 仅覆盖 8 个构建输出文件。

Serva 绑定物理网卡地址；TUN/虚拟网卡、Windows 防火墙和 DHCP 冲突会影响发现，不能因为启动失败就修改镜像。先根据日志确定卡在 DHCP、TFTP、GRUB、HTTP 下载还是系统安装。

## 4. 历史故障及禁止回退的约束

| 曾出现的问题 | 后续必须检查 |
| --- | --- |
| 固件直接执行 GRUB 报 Access Denied | Secure Boot 网络入口必须 shim → 签名网络 GRUB → 签名 Debian 内核；文件存在或签名列表不是完整启动验证 |
| auto-install 报 No such file / 203/EXEC | Windows CRLF 会污染 shebang；在最终 squashfs 内检查 LF、权限、解释器与服务 ExecStart，而非只看源码 |
| 热点服务运行但 AP 没启动，提示网络操作失败 | nft 规则的嵌套块必须用合法换行/分隔符；不能只断言规则字符串包含 drop。执行真实 `nft -c` 解析测试（隔离网络命名空间需要 nftables、util-linux 和权限），并在有无线硬件时验证 AP、DHCP、双向转发隔离 |
| 自动登录 user 认证失败 | 不依赖 live 默认用户自动登录运行安装器；由 systemd 启动 auto-install |
| live-boot-initramfs-tools 残留 | 已安装系统必须 purge 该后端并重建 initramfs，检查 `lsinitramfs` 不再含 scripts/live |
| 旧安装器服务链接留在 multi-user.target | 清理两个 target 的安装器链接及程序，实际硬盘启动不能再运行安装器 |
| 源码改了但镜像仍旧、ISO/PXE 混版 | 重新编译两组件、最终 ISO 封装校验、从同一最终 ISO 生成整套 PXE；禁止只补单个脚本 |
| 静默启动设置丢失 | ISO、网络 GRUB、硬盘 GRUB 都检查 quiet/status 参数；排障 debug_shell 不得进入正式配置 |
| 旧制品被失败构建破坏 | 验证临时构建和回滚；备份当前部署目录，再发布及校验 |
| 已有系统检查错误被当成空盘 | 检查失败应停止；只接受完整 kiosk.force=1，不接受 kiosk.force=10 等近似参数 |
| 镜像带入真实设备身份 | 不得从运行中的设备 rootfs 封装；检查 machine-id、SSH hostkeys、Agent ID、热点凭据及绑定地址 |
| 下载完成后黑屏就被认定 Serva 故障 | 下载后是 live 启动/安装阶段；通过控制台或 SSH 查看 journal、安装日志和内存，先定位证据 |

不得改变现有自动选首个 RM=0 磁盘的安装策略、隐藏零等待菜单或账户策略来“修复”无关问题。安装会擦盘，只在专用空盘/隔离虚拟机验收。默认启动保护已有 kiosk，明确 `kiosk.force=1` 才允许强制覆盖；隐藏菜单不保证可以方便手动选择第二项。

## 5. 发布验收与记录

运行 `python3 -m unittest discover -s iso-build/tests -p 'test_*.py'` 及 Agent 相关测试；图形测试需要其对应 GTK/Chromium 依赖，测试未运行须明确记录。结构检查通过后，还必须用开启 Secure Boot 的虚拟机实际完成 ISO/PXE 安装和硬盘启动。检查四项服务 active、无失败单元、网页可访问、未配置页二维码、本地设置快捷键、安装器清理、静默参数及设备身份首次生成。

QEMU 验收机另安装 `qemu-system-x86 ovmf`，检查 KVM 可用性，使用 Microsoft 密钥预置的 OVMF 变量模板和支持 Secure Boot 的固件；客机内读取 SecureBoot EFI 变量确认值为 1。仅设置固件文件、列出 EFI 签名或看到图形界面，都不等于已经验证安全启动。

验收虚拟磁盘也应放 Linux 文件系统。r2 首次使用 Windows DrvFS 上的测试盘时，安装在 initramfs 同步阶段失败；同一份 ISO 改用 Linux 测试盘后完整安装通过。该失败单独标记为拒绝结果，不得通过跳过 purge、重建 initramfs 或同步检查来制造通过。C 盘空间不足时优先回收本任务已结束的临时测试盘，确认无进程使用后再清理；保留源码、交付制品、备份和验收日志。

分别测试普通再次启动保留磁盘标记和身份、显式强制重装删除旧标记并重建身份。R3 的实际验收使用安装 4GB 内存、安装后 2GB；不把此结果表述为所有硬件或 2GB 安装过程都已验证。物理 Wi-Fi/热点、不同固件及局域网 PXE 另行实测。

归档源码 commit、是否存在未提交修改、构建工具/包版本、网址、内核版本、ISO/PXE SHA256、测试日志和虚拟机验收记录。Debian 镜像源和软件包随时间更新，本流程保证功能和配置复刻，不承诺未来 ISO 哈希与 R3 完全相同。

本轮验收详细结果见 [R3 验收报告](installer-release-acceptance-20261020.md)。本地 `deploy-artifacts` 是证据及制品输出目录，不纳入源码 Git；其不存在不影响重新构建。

后续网关1.1.1 ISO及管理平台1.0.2 Docker的构建、部署和验收见 [1.1.1发布记录](release-1.1.1-20261020.md)。该轮仅生成ISO，未生成PXE；不能把旧PXE或旧版本的验收记录标成1.1.1。

## 通过 GitHub Actions 打包和发布

在 Actions 手动运行 Terminal ISO and PXE，或在 Server Docker image 中勾选 `offline_bundle`，可以下载保留 7 天的 Artifact。

准备正式版本时，先提交对应源码和版本号，然后对该提交推送版本标签。

- 服务端用 `server-v<版本号>`，版本号见 `server-go/cmd/server/version.go`。工作流将带 Compose 配置和环境模板的版本镜像推送到 GHCR，并为当前主线版本更新 `latest`。在线安装和升级使用 `server-go/deploy-online.sh`。
- 终端用 `terminal-v<版本号>`，版本号见 `screen-version.txt`。草稿包含最终 ISO、从同一 ISO 提取的 PXE 包和 SHA-256 清单。

终端工作流会在构建和校验通过后创建 Release 草稿，并检查附件上传状态。按本手册完成实机启动和安装验收后，在 Releases 页面审核并发布对应草稿。若打包失败，可在原标签对应的 Actions 运行重试，已发布的 Release 不会被工作流覆盖。

### 终端 Release 升级附件

每次终端发版，在与 ISO 相同的标签检出目录下，使用本地签名的完整系统包和 Agent 独立包。最低版本按各自可支持的升级起点填写，至少验证下限设备，勿根据版本号猜测兼容性。私钥留在签名机。使用 Python 3 和 cryptography 执行

```sh
python .github/scripts/prepare-updates.py system.tar.gz agent.tar.gz release-updates
```

脚本核对签名、版本、文件摘要和两个包中的 Agent 一致性。将新目录中的四个文件手动上传至对应草稿，把 UPGRADE.md 的内容放入发布说明，核对 ISO 内置版本并验证升级后再公开。工作流只负责镜像及 PXE，附件不会自动下发到学校。

- 完整包按组件判断，最低版本包含在内，目标版本不包含在内。两类包均支持管理端下发。新版大屏 Web 设置可直接上传两类包，旧更新器只支持本地系统包。
- 如另发差分包，逐项列出允许的来源版本，设备还需校验文件基线。旧设备只能沿已验证的过渡版本升级，无路径时单独迁移。
