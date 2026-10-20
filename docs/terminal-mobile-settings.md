# 手机终端配置补全

## 功能

手机通过终端的局域网 IP 或平台设备详情中的“大屏设置”进入同一页面。导航保留“大屏设置、设备维护、网络设置、远程大屏”四项；文字输入、按键与画面操作统一放在“远程大屏”，不再提供独立的文字输入入口。原有大屏网址、缓存维护、Agent 地址和版本信息继续保留，新增：

平台规范入口为 `/api/v1/terminal-config/{gatewayID}/`，处于现有登录 Cookie 的 `/api/v1` 路径范围内。旧 `/terminal-config/` 链接以 308 跳转到新路径；登录 Cookie 的范围不扩大到其他代理网页。

- 网络接口的连接状态、IPv4、网关、DNS，以及当前 DHCP/静态配置。
- 有线和无线 DHCP/静态 IPv4 配置，Wi-Fi 扫描、手动填写 SSID、密码连接。
- 网络变更先建立 NetworkManager 90 秒检查点，再异步启用新连接。操作者重新连通后明确确认；未确认则自动恢复。原连接配置不被直接覆盖。
- 维护热点能力检测、开启、关闭与主动显示凭据。开机首次检查时自动开启（有可用 AP 网卡且未处于 Wi-Fi 连接或连接过程），有线接入不改变热点；连接 Wi-Fi 后关闭热点，Wi-Fi 连接失败并回滚后不额外等待，Wi-Fi 掉线后留出约 30 秒重连时间再恢复热点；初始引导页显示手机接入地址、Wi-Fi 密码和扫码接入码。
- 低频大屏截图、按画面位置点击、上下滚动、固定按键和文字输入。

## 权限和实现

平台网络读取使用 `terminal.read`，网络写入、确认与热点凭据使用 `terminal.manage`，画面查看和遥控使用 `terminal.input`。终端 Unix socket 与平台路由分别校验方法和路径。本地直连沿用现有私网访问与同源写入约束。

Web 服务继续以 `screen` 用户运行。网络配置使用固定参数调用 NetworkManager，通过克隆/新建连接保留旧配置。回滚时钟由 NetworkManager 管理，不依赖浏览器持续打开。待确认状态写入终端状态目录，密码不写入该状态。

维护热点由独立的 `screen-maintenance.service` 执行固定操作，通过仅供 `screen` 组访问的 Unix socket 提供状态、开启、关闭、凭据四个接口。每台设备首次启动生成独立 SSID，热点密码固定为 `zyxkj1688`；现有设备保留 SSID、UUID 和接口配置，仅迁移密码。迁移活动热点时会重新激活热点，手机需要使用新密码重新连接。镜像 staging 拒绝复制已生成的凭据和运行状态。

热点使用独立 `192.168.50.0/24` 网段，网段冲突则拒绝启动。DHCP 只绑定热点接口，不提供默认网关或上游 DNS；nftables 丢弃热点接口双向转发流量。不开桥接或 NAT。AP 客户端隔离启用。

## 安装和交付

在线安装和独立 Agent 升级会补齐 `imagemagick`、`dnsmasq-base`、`nftables`、`qrencode` 等所需工具；ISO 软件包清单同步更新。Agent image staging 同步带入维护服务与权限规则。PXE 从包含这些依赖的新 ISO 构建；旧 ISO 缺依赖会明确报错。

现存 ISO/PXE 和现有设备不会因源码修改而自动更新。设备升级应先备份既有配置和二进制，安装新增依赖及 unit，并同步更新平台路由和终端程序。

## 使用边界

无线网卡须由 NetworkManager 管理并支持 AP 模式。单无线网卡不能假定同时承担维护 AP 和业务 Wi-Fi；切换到业务 Wi-Fi 时手机需要更换连接。首次无网络且硬件无 AP 能力时，需先连接有线局域网或使用本机设置。

平台与终端系统时间需要一致，以通过短时授权校验；部署时应检查时钟和已有时间同步服务，不能通过放宽授权期限掩盖时钟偏差。

修改静态地址后，直连页面提供新地址的确认链接；平台访问保持原平台地址。DHCP 地址可从初始引导页或平台设备信息查看。手机更换网络后仍需在 90 秒内确认，否则恢复原连接。

轻遥控面向普通网页操作，不提供任意命令、任意快捷键或视频流。截图和坐标以实际显示尺寸换算；多显示器、特殊 X11 层叠和应用对模拟输入的限制仍需设备验收。

## 验证命令

```text
cd agent
go test ./...
go vet ./...
python tests/terminal_web_browser_test.py
```

Linux 辅助服务测试：`python3 -m unittest agent/test_screen_maintenance.py -v`。安装与镜像脚本使用 `bash -n` 检查。浏览器测试运行真实 Chromium，但 API 使用本机测试数据，不操作现场网卡或大屏。

本次源码验证不等于现场网络切换、AP 能力、DHCP 接入或物理大屏操作验收；这些结果需要在目标设备上另行记录。

### 2026-10-19 验证结果

- Agent 全部 Go 测试和 vet 通过；terminal-control 在 WSL/Linux 的 race 检查通过。
- 真实 Chromium 的 4 项场景通过：手机网络配置/显式确认/热点凭据/画面坐标点击；电脑只读权限；直连 IP 更换后的确认链接与 fragment 恢复；电脑与 390/360 像素手机上的统一遥控流程、单一输入区/回车、草稿保留、发送和清空。
- Linux 维护热点辅助服务的 5 项测试通过；原有 ISO/GTK 相关 30 项测试通过（WSL 无物理输入设备产生 GTK 警告）。
- 平台新增路由权限测试通过。完整服务端测试存在 8 组失败，已在临时导出的原始 `913e778` 源码上复现相同失败，均位于既有 `web_rewrite_test.go`；本轮没有修改这些代理实现与测试。服务端 vet 还报告既有 `session_runtime.go` 的 context 诊断，该文件亦未在本轮修改。
- 安装脚本语法与前端 JavaScript 语法检查通过。全目录 diff 检查还会报告原有未提交 `trash_browser_smoke_test.py` 的末尾空行，本轮保留了该文件的原状。
- Server、Agent 和 terminal-control 的 Linux amd64 升级文件已构建；平台与 90/75 的部署和现场读取结果见 [部署记录](terminal-mobile-deployment-20261019.md)，ISO/PXE 没有重建。


Remote keyboard shortcuts include a single settings-menu button using the existing Ctrl+Alt+S native settings binding.


Device identity appears only in the header. The sidebar footer shows the terminal release version; separate Agent/component versions are omitted from this UI. Screen settings and maintenance use a single content column.


Remote desktop columns align at the bottom. Refresh restores the current permitted section in the same browser tab, scoped by device path.


Every successful remote action requests a screenshot after 500ms, then restarts automatic refresh at five seconds. No settings-specific delay or follow-up captures.


Network settings now expose separate wired and Wi-Fi cards, each with its own interface, DHCP/static fields, and submit action. The type switch is removed. Wi-Fi-only credentials never enter wired requests. Missing hardware is explicitly indicated and controls disabled; network checkpoint confirmation remains shared.


Network configuration follows the native menu: Connect Wi-Fi, Wireless network parameters, Wired network parameters. Interfaces are selected automatically using the native first-device rule; no interface picker is exposed, including maintenance hotspot. Wi-Fi connect submits SSID/password separately from saved Wi-Fi IP parameters. DHCP leaves IP fields visible but disabled. Static subnet accepts dotted mask or prefix length. Remote confirmation/rollback remains in place.


## 热点后台开销

热点服务监听 NetworkManager 的 D-Bus 状态事件，以及网络回滚/连接失败标记文件的变化，不再每 5 秒启动命令轮询。启动时检查一次；掉线恢复使用独立的 30 秒计时；连接失败标记会立即唤醒检查。每 60 秒保留一次低频兜底，DHCP 子进程退出也会唤醒恢复。使用本地 GTK 菜单已有的 python3-gi/Gio，不新增常驻服务。


## 未配置页面扫码入口

未配置页面显示本机网络设置二维码，内容为当前可访问地址加 `/#page=network`。手机接入同一局域网或维护热点后，扫码直接进入网络设置；该入口优先于之前保存的分区。有维护热点时另保留 Wi-Fi 接入二维码，区分“连接热点”和“打开设置”。二维码按内容缓存，不随每次后台检查重复生成。
