# v4 网络启动安装

本目录把 `screen-kiosk-offline-installer-amd64-20260824-v3.iso` 拆成 PXE/iPXE 可用文件。Windows 只需提供 DHCP/ProxyDHCP、TFTP 和 HTTP；大屏从 BIOS 的 `UEFI Network/PXE IPv4` 启动后，会加载 Debian 安装环境，并将 squashfs 写入本地硬盘。

## 在 Debian 构建机上准备文件

```sh
sudo ./build-pxe.sh /path/to/screen-kiosk-offline-installer-amd64-20260824-v3.iso https://example.com/public-screen ./pxe-root
```

生成目录中的 `boot.ipxe`、`vmlinuz`、`initrd` 和 `filesystem.squashfs` 需放到 Windows PXE 软件的 TFTP/HTTP 根目录。`boot.ipxe` 会自动使用 DHCP 返回的 PXE 服务器地址，不需要手工填写 IP；网址参数已写入启动脚本。

## Windows 端

使用 Serva（推荐 ProxyDHCP）或 Tiny PXE Server：TFTP 指向 `pxe-root`，HTTP 也指向同一目录；UEFI 客户端的启动文件选择 iPXE EFI（`ipxe.efi`），并让它执行 `boot.ipxe`。

这是破坏性安装：安装器会清空第一块非移动内置硬盘。请先用 VMware 新建空白虚拟硬盘测试。
