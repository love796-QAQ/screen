# 安装交付要求回查（2026-10-19）

回查来源：本项目对话《解决高位设备安装问题》的原始记录及两个后续记录，原静默修改提交 `3ef1feb`、发布校验提交 `7ce93ae`，以及本轮终端配置需求。下列文件位置用于后续打包验收，不以设备上残留的旧版本作为源码基线。

| 已确认要求 | 当前实现与本次处理 |
| --- | --- |
| ISO 沿用最终封装流程 | `iso-build/build.sh → manual-package.sh → verify-iso.sh`；不能改名交付 live-build 中间 ISO。 |
| 网络安装也必须支持 Secure Boot | 保留原签名 shim → 签名网络 GRUB → 内核链；Serva Boot File 为 `shimx64.efi`。已纠正直接启动 GRUB 的错误建议与配置。 |
| ISO/PXE 来自同一最终 ISO | 本次修正版先生成最终 ISO，再运行 `pxe-build/build-pxe.sh`。 |
| 保持自动安装、原密码和 root SSH 方式 | 不增加确认步骤，不调整已安装系统的登录策略；安装器检测已有系统后跳过安装。Live 环境的自动登录故障不能据此认定已安装系统登录策略发生变化。 |
| 隐藏安装环境普通跑码，保留安装进度和失败信息 | 最终 ISO GRUB 与 PXE GRUB/iPXE 保留 quiet、loglevel=0、systemd.show_status=0 等原参数；安装器输出必要进度。 |
| 已安装系统启动静默、隐藏 GRUB 倒计时 | `assets/kiosk-install` 写入 `99-screen-kiosk.cfg`；`GRUB_TIMEOUT=0`、`GRUB_TIMEOUT_STYLE=hidden` 与原静默参数仍在。 |
| 重启不显示广播、关闭普通服务输出 | 安装器使用 `systemctl --no-wall reboot`；大屏服务保留 `StandardOutput=null`、`StandardError=journal`。固件自身输出和 initramfs 网络下载进度不属于已承诺完全隐藏的内容。 |
| 保留缓存与日志限制 | Chromium 256MB/64MB；安装器写入 journald 大小限制并清理 APT 索引。 |
| 设置界面及手机管理功能不能因重打包退回 | 构建基于 `162d341`，保留本地/网页网络设置、热点策略、远程控制和未配置二维码，不以老 ISO 的应用内容替代。物理无线行为的既有限制不因本次构建验证而解除。 |

## 本次实际缺陷

PXE 二次注入将 Windows CRLF 的无扩展名脚本 `auto-install` 覆盖进原本正常的 ISO 文件系统，首行为 `#!/bin/sh\r`，产生 `203/EXEC`。这是打包缺陷；此前关于内存不足的推测不是该错误的根因。还发现部分辅助脚本缺少执行位。

修复：ISO 最终封装和 PXE 最终注入后，统一检查并修正本项目 `/usr/local/bin`、`/usr/local/lib` 中带 shebang 的脚本；发布检查覆盖 CRLF、执行位、解释器和语法。加入复现 CRLF 与执行位故障的回归测试，并为无扩展名 assets 固定 Git LF 规则。

现场排障曾临时开启启动日志和 tty9 调试 shell。交付时必须恢复原静默配置并删除调试 shell 参数。运行验证结果及制品哈希应随修正版保存，不能用结构校验代替实际启动验证。
