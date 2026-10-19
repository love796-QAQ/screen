# 安装与打包整体验收（2026-10-20，R3）

结论：本次审查确认的累计缺陷已修复，并从同一份冻结源码重新生成 ISO 和 PXE 制品。下表所列检查及真实虚拟机安装验收通过。本结论限定于已验证范围，不代表所有物理设备和故障条件均无问题。

制品及证据目录：`../deploy-artifacts/screen-images-20261019-audit-r3/`（本地输出，不纳入 Git）。Downloads、现用 ServaRoot、管理平台和物理网关均未在本轮替换或部署。本次仓库提交收录源码修复、测试及说明；后续补充的构建操作文档不改变 R3 的运行时代码或镜像。

## 固定输入和制品

- 冻结源码指纹（78 个文件，统一 LF 后计算）：`eb16a143a86fdad9442f840cdd20109ae86b47e56c0c4add901aea8432818c36`。
- ISO：`screen-kiosk-offline-installer-amd64-20261019-audit-r3.iso`，1133051904 字节，SHA256 `0e7d3a6959c055a892830770d0919ff9f4678fad141956e26b9c526199d7b55a`。
- PXE：`screen-kiosk-pxe-amd64-20261019-audit-r3.tar.gz`，917644660 字节，SHA256 `0615a4a29f886a49fd2ecf1966f8c48bd729735cbe4673410263524a45ec9643`。
- 流程：编译 Agent/terminal-control → live-build → 最终 ISO 封装和校验 → 从该最终 ISO 生成 PXE。未更换签名启动链，网络启动入口为 Microsoft 信任的 shim，再加载 Debian 签名 GRUB。
- `source.tar`、`source-manifest.json`、`audit-source.patch` 保留完整输入和源码差异；构建日志及工具版本随制品保存。构建依赖镜像源随时间更新，不承诺逐字节可重复构建。

## 累计修复

1. 安装脚本换行、可执行权限、解释器及服务 ExecStart 校验覆盖最终压缩镜像内的实际文件，避免只检查工作目录。构建预检同时验证两个 Linux amd64 ELF 程序。
2. 安装前检查镜像、工具和输入；已有系统检查明确区分“未安装”和“检查失败”。只接受完整的 `kiosk.force=1` 参数，失败停止且不自动重试写盘。
3. 安装完成后清理安装器及所有启动链接，明确卸载 `live-boot-initramfs-tools` 并重建 initramfs。该遗漏在本轮实际安装检查中发现，候选制品被拒绝并重新生成、重新验收。
4. URL 统一验证 HTTP(S)、主机和端口；空地址仍合法，显示未配置页面及网络设置二维码。
5. ISO 输出和校验文件成对发布，PXE 在临时目录完成后发布；异常保留或恢复旧制品。拒绝危险目录、符号链接、空服务和不匹配的源码/ISO。
6. 最终 ISO 与 PXE 的内核/initrd 及 26 项应用、配置、二进制同源检查；避免旧 ISO 混入新源码。镜像不携带机器身份、SSH 主机密钥和 Agent 身份。

## 验收矩阵

| 范围 | 结果与证据 |
| --- | --- |
| 安装安全、发布回滚、运行时和输入校验 | 53 项测试通过，`installer-tests.log` |
| 热点维护回归 | 19 项通过，`maintenance-tests.log`；属于逻辑测试 |
| Agent 镜像阶段 | 6 项通过，`image-tests.log` |
| 网页交互回归 | 7 项 Chromium 测试通过，`browser-tests.log` |
| Go 组件 | Agent、terminal-control 包测试通过，`go-tests.log` |
| systemd 单元 | 5 个单元校验通过，`systemd-verify.log` |
| 最终镜像内容、无预置身份、同源性 | `content-verification.json` 通过 |
| PXE 压缩包内容 | 7 个成员逐项比对通过，`archive-verification.json` |
| 当前源码与冻结输入、交付文件哈希 | `file-verification.json` 通过 |
| ISO 实际安装和硬盘启动 | Secure Boot 开启；4 个业务服务 active、无失败单元、网页 HTTP 200 |
| PXE 实际安装和硬盘启动 | 经 shim/GRUB 下载并安装；同上检查通过 |
| 默认保护已有系统 | 从 ISO 再启动跳过安装；磁盘标记及三类设备身份保持一致 |
| 显式强制重装 | 经 PXE 带 `kiosk.force=1` 覆盖测试盘；旧标记消失，机器/SSH/Agent 身份全部重新生成 |
| 首次使用界面 | 未配置页正常；实际截图二维码解析为 `http://10.0.2.15/#page=network` |
| 本地设置 | 实际 Ctrl+Alt+S 打开设置中心，已截图核对 |
| 启动安静参数与安装后清理 | 实际内核参数含 quiet/status 关闭设置；无安装器、无 live initramfs 脚本 |

虚拟机使用 QEMU/KVM、q35/SMM、Microsoft 预置密钥 OVMF，客机读取 SecureBoot 变量为 1。安装使用 4GB 内存，硬盘启动使用 2GB。只连接独立的 16GB 测试镜像，无物理磁盘。安装与强制重装均完成自动重启；安装后的服务、身份和清理结果由客机内部检查，证据在 `boot-evidence/*installed*.json` 和 `identity-verification.json`。

失败候选和测试启动顺序错误的诊断保留为 rejected/before/fixture 名称，不作为最终通过证据。最终测试虚拟机和临时 HTTP 服务已停止。

## 保持原约定与验证边界

- 保持自动选择首个非可移动磁盘策略；不是交互式多磁盘安装器，也不承诺扫描全部磁盘迁移已有系统。
- 保持隐藏、零等待 GRUB 菜单。强制重装通过明确内核参数启用，不承诺隐藏菜单中可方便手选第二项。
- 保持原账户及登录策略；报告和证据不输出密码。
- 物理网卡 Wi-Fi/热点兼容性、实际局域网 Serva/TUN 路由、不同厂商固件、断电和硬件损坏未在本轮覆盖。安静参数已核实，物理固件和下载工具自身画面不受这些参数控制。
- 当前 Downloads 仍是此前 R2；本次 R3 位于项目制品目录，未自动覆盖现用文件。

本次采用固定输入、最终制品内容验证、异常分支测试和实际安装后的检查，避免把“脚本语法通过”当成“安装成功”。后续交付应以该完整验收范围为基线，修改最终制品后重新验证受影响环节。

## 追加复核（同日）
再次逐项阅读构建入口、手动封装、最终 ISO 校验、PXE 同源验证、目录及 ISO 发布回滚、安装入口、安装后清理和镜像暂存脚本，未确认新的明确缺陷。重新运行 53 项安装相关测试通过；重新核对当前源码与冻结清单一致、两份交付文件 SHA256 正确。未改产品源码、未重新打包、未替换 Downloads。追加测试日志为 additional-installer-tests.log。
