# v5 网络启动安装

完整操作入口：[构建与发布手册](../docs/BUILD-AND-RELEASE.md)，包括新建服务器所需的签名网络引导链及 GRUB 配置。下文 v5 文件名为历史命名示例，交付必须使用当前源码构建的最终 ISO。

PXE 必须使用 `manual-package.sh` 生成的同版本最终 ISO，禁止使用或重命名 `live-image-amd64.hybrid.iso`。

构建时会比对 ISO 内的应用、配置、二进制和版本信息与当前源码；不一致时必须先重建最终 ISO。输出先在临时目录完成，成功后替换，构建失败保留上一份输出。SHA256SUMS 覆盖系统文件、版本、网址及启动脚本。

本目录把 `screen-kiosk-offline-installer-amd64-v5.iso` 拆成 PXE/iPXE 可用文件。Windows 只需提供 DHCP/ProxyDHCP、TFTP 和 HTTP；大屏从 BIOS 的 `UEFI Network/PXE IPv4` 启动后，会加载 Debian 安装环境，并将 squashfs 写入本地硬盘。

## 在 Debian 构建机上准备文件

```sh
sudo ./build-pxe.sh /path/to/screen-kiosk-offline-installer-amd64-v5.iso '' ./pxe-root
```

第二个参数留空时，首次启动显示本地配置提示页；也可传入 http(s) 地址预配置大屏。

生成目录中的 `boot.ipxe`、`grub.cfg`、`vmlinuz`、`initrd` 和 `filesystem.squashfs` 需放到 Windows PXE 软件的 TFTP/HTTP 根目录。`boot.ipxe` 和 `grub.cfg` 都会使用本次构建的服务器地址与网址参数，不需要手工改 IP；UEFI Secure Boot 链路下的 `grub/grub.cfg` 直接使用生成的 `grub.cfg`。

## Windows 端

使用 Serva（推荐 ProxyDHCP）或 Tiny PXE Server：TFTP 和 HTTP 指向同一目录。启用 UEFI Secure Boot 时，启动文件必须选择 `shimx64.efi`，由它加载同目录的 Debian 签名网络版 `grubx64.efi`，再读取 `grub/grub.cfg`。不能直接启动 GRUB，也不能用未签名的 `ipxe.efi` 替代这条已验证的签名链。更新安装内容时保留现有签名 EFI 文件和 GRUB 模块目录。

`build-pxe.sh` 输出安装内容，不自动提供上述签名网络引导文件；新建服务器必须另行部署完整签名链。既有 ServaRoot 更新前应完整备份。

这是破坏性安装：安装器会清空第一块非移动内置硬盘。请先用 VMware 新建空白虚拟硬盘测试。

发布前用 `sha256sum -c SHA256SUMS` 校验 `filesystem.squashfs`、`vmlinuz` 和 `initrd`，并确认 `screen-kiosk-url.txt` 与 ISO 根目录文件一致。TFTP/HTTP 根目录必须包含生成的启动文件；修复启动静默或安装器逻辑时，必须从同一最终 ISO 重新生成整套 PXE，不能只替换单个文件。

ISO 和 PXE 在最后一次注入脚本之后均执行 `verify-runtime.py`，将脚本转换为 LF、补齐执行权限，并检查解释器与 shell/Python 语法。只检查文件存在或哈希一致不能证明脚本可以执行。正式启动配置保留静默参数；临时排障开启的日志和 `systemd.debug_shell=1` 不得作为正式默认配置。

