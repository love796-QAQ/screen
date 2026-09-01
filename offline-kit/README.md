# 本地离线封装包

`screen-kiosk-offline-kit.tar` 保存了已完成的离线根文件、内核和 UEFI 启动文件。

当前 Windows 尚未安装 WSL。安装 Debian WSL 后，在此目录执行：

```sh
sudo apt update && sudo apt install -y xorriso syslinux-common
tar -xf screen-kiosk-offline-kit.tar
chmod +x repack-url.sh
./repack-url.sh 'http://新的大屏地址/路径'
```

这只会替换 ISO 中的默认网址并重新封装，完全离线，不下载 Debian 软件包。
