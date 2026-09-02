# v4 网络启动安装

PXE 必须使用 `manual-package.sh` 生成的同版本最终 ISO，禁止使用或重命名 `live-image-amd64.hybrid.iso`。

本目录把 `screen-kiosk-offline-installer-amd64-20260824-v3.iso` 拆成 PXE/iPXE 可用文件。Windows 只需提供 DHCP/ProxyDHCP、TFTP 和 HTTP；大屏从 BIOS 的 `UEFI Network/PXE IPv4` 启动后，会加载 Debian 安装环境，并将 squashfs 写入本地硬盘。

## 在 Debian 构建机上准备文件

```sh
sudo ./build-pxe.sh /path/to/screen-kiosk-offline-installer-amd64-20260824-v3.iso https://example.com/public-screen ./pxe-root
```

生成目录中的 `boot.ipxe`、`vmlinuz`、`initrd` 和 `filesystem.squashfs` 需放到 Windows PXE 软件的 TFTP/HTTP 根目录。`boot.ipxe` 会自动使用 DHCP 返回的 PXE 服务器地址，不需要手工填写 IP；网址参数已写入启动脚本。

## Windows 端

使用 Serva（推荐 ProxyDHCP）或 Tiny PXE Server：TFTP 指向 `pxe-root`，HTTP 也指向同一目录；UEFI 客户端的启动文件选择 iPXE EFI（`ipxe.efi`），并让它执行 `boot.ipxe`。

这是破坏性安装：安装器会清空第一块非移动内置硬盘。请先用 VMware 新建空白虚拟硬盘测试。

发布前用 `sha256sum -c SHA256SUMS` 校验 `filesystem.squashfs`、`vmlinuz` 和 `initrd`，并确认 `screen-kiosk-url.txt` 与 ISO 根目录文件一致。TFTP/HTTP 根目录必须包含生成的启动文件；修复启动静默或安装器逻辑时，必须从同一最终 ISO 重新生成整套 PXE，不能只替换单个文件。
