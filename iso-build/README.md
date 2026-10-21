# 大屏离线安装 ISO

完整、按顺序执行的当前操作入口：[构建与发布手册](../docs/BUILD-AND-RELEASE.md)。包含 Go 依赖、从干净仓库构建命令、历史故障及发布验收要求，优先以该手册为准。

本工程使用 Debian `live-build` 制作 x86_64 UEFI 离线安装 ISO。

ISO 启动后进入安装器：

1. 等待存储设备就绪并检查已有安装；未发现本系统时，在控制台提示 **10 秒后自动开始安装**，无需操作；
2. 自动读取 ISO 内置的大屏网址（`screen-kiosk-url.txt`）；
3. 自动识别第一块非移动内置硬盘（排除安装 U 盘本身）并清空；
4. 系统直接从 ISO 内置的 squashfs 解压到硬盘，并安装 UEFI 引导（Secure Boot 兼容）；
5. 安装完成后提示拔出 U 盘，15 秒后自动重启。

**防重装循环**：若检测到硬盘上已安装本系统（标记文件 `/var/lib/screen-kiosk/kiosk-url`），安装器不会自动重装，提示 15 秒后自动重启；需要使用 `kiosk.force=1` 明确强制重装。

安装时会在目标系统内清理安装器残留（卸载 `parted`、`squashfs-tools`、`rsync`、`live-boot`、`live-config`，删除安装器脚本与服务），已装系统只保留大屏、网络管理与硬件兼容所需组件。硬盘引导使用 shim + Debian 签名 grub（`grub-install --uefi-secure-boot`），Secure Boot 开启时可直接启动。

已装系统默认 DHCP 联网；需要静态 IP 或 Wi-Fi 时，装好后在屏上按 `Ctrl+Alt+S` 配置。若 ISO 内网址无效或未发现内置硬盘，安装器会停在错误提示界面等待人工处理。

系统时区固定为 `Asia/Shanghai`，硬件时钟按 UTC 保存；`systemd-timesyncd` 使用 `ntp.aliyun.com` 校时。镜像默认 `/etc/hosts` 含 IPv4/IPv6 localhost 映射，安装时会按目标系统主机名更新 `127.0.1.1` 项并保留自定义地址。

安装期间不会从网络下载任何软件。网络连接配置会复制到安装后的系统。

## 构建

在 Debian 13 x86_64 构建机执行：

```sh
sudo apt-get install -y live-build xorriso debootstrap isolinux syslinux-common shim-signed grub-efi-amd64-signed dosfstools mtools python3
sudo ./build.sh
```

ISO 的 UEFI 引导使用 shim + Debian 签名 grub，开启 Secure Boot 的机器可直接启动（无需 MOK 登记）。`--uefi-secure-boot` 已写入 `build.sh`；`manual-package.sh` 会优先复用 live-build 产物中的 EFI 文件，其次使用系统的 `shim-signed` / `grub-efi-amd64-signed` 包。

`live-image-amd64.hybrid.iso` 是 live-build 的中间产物；构建机需要联网仅用于首次下载 Debian 软件包；最终 ISO 和安装过程不需要联网。

## 硬盘规则

安装器寻找 `TYPE=disk` 且 `RM=0` 的第一块磁盘，并排除能从启动介质识别出的所在磁盘。多盘时显示数量和选中的目标，不弹出选择对话框。此规则不等同于识别物理连接总线；安装会删除目标盘的全部分区与数据。

## 可复刻构建与发布检查

构建机必须是联网 Debian 13 x86_64，建议工作盘至少有 30 GB 可用空间。安装依赖：

```sh
sudo apt-get update
sudo apt-get install -y live-build xorriso debootstrap isolinux syslinux-common shim-signed grub-efi-amd64-signed dosfstools mtools squashfs-tools python3 p7zip-full
```

严格按顺序执行（v5）：

```sh
sh ../agent/build.sh
sudo ./build.sh
sudo ./manual-package.sh
```

Agent 会随 ISO 和 PXE 文件系统一起安装。镜像仅包含空地址模板，机器身份在安装后的首次启动生成；现场在网络设置中填写服务端地址即可。`agent/stage-image.sh` 会拒绝把已配对机器的身份或真实地址装入通用镜像。二进制在脚本行尾转换之后复制，避免 Windows 行尾处理损坏 ELF 文件。

`live-image-amd64.hybrid.iso` 只是中间产物，不能直接改名交付；最终交付是 `screen-kiosk-offline-installer-amd64.iso` 及 `.sha256`。ISO 内必须存在 `boot/grub/grub.cfg`、`EFI/BOOT/grub.cfg`、`live/vmlinuz`、`live/initrd.img`、`live/filesystem.squashfs` 和根目录 `screen-kiosk-url.txt`。ISO 与 PXE 必须由同一版本最终 ISO 生成。

`manual-package.sh` 在临时位置完成封装并运行 `verify-iso.sh`，通过后再替换最终 ISO/校验文件；发布失败会恢复旧文件。只有显示 `ISO_RELEASE_CHECK=PASS` 的 ISO 才允许发布或复制到 U 盘；校验包括 SHA-256、关键文件、UEFI El Torito、MBR/GPT，以及最终 squashfs 内的必需脚本、解释器、服务、二进制、时钟/时区和 hosts 默认配置。结构和静态校验不能替代开启 Secure Boot 的启动安装验收。复制到另一台机器后可再次执行：

```sh
./verify-iso.sh /path/to/screen-kiosk-offline-installer-amd64.iso
```
