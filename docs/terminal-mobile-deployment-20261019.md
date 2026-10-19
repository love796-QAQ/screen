# 手机终端配置部署记录：2026-10-19

## 最终状态

| 对象 | 结果 | 验证范围 |
|---|---|---|
| 平台 91.213.189.202:18080 | 已部署 | healthz 的应用、PostgreSQL、Redis 均正常；Server running、RestartCount 0；管理页 HTTP 200 |
| 网关 192.168.1.75 | 已部署，Agent connected / bound | 经真实平台登录与 Agent 通道读取设置首页、权限、网络状态、热点能力和大屏 JPEG，全部 HTTP 200 |
| 网关 192.168.1.90 | 已部署，Agent connected / unbound | 局域网网络状态、热点能力、画面读取 HTTP 200；平台短时授权上下文校验通过，但网关仍 pending，需要在平台完成绑定 |

两台只有 ens18 有线网卡，没有可用无线网卡；维护热点状态正确返回 supported=false，不能在这些虚拟网关上验收真实 Wi-Fi/AP 切换。

两台的 screen-kiosk、canteen-agent、screen-terminal-control、screen-maintenance 服务均 active。部署前后的 kiosk-url、Agent server-url、Agent config.json 校验全部一致。75 的大屏 PID 保持 34731，90 保持 16281；90 原有 NRestarts=1，部署后没有增加。

本次没有更改网络连接参数、学校/食堂绑定、大屏网址或浏览器 profile，没有清理缓存、发送点击/文字或重启大屏服务。临时传输目录已移除，校验和安装证据保存在各备份目录的 deployment-evidence 下。

## 部署中修复

1. 平台旧 `/terminal-config/` 入口不在登录 Cookie 的 `/api/v1` 路径范围内。现规范入口为 `/api/v1/terminal-config/{gatewayID}/`，旧链接 308 跳转；Cookie 范围未扩大。终端页面同时识别两种入口，源代码管理页按钮也同步更新。线上保留原有 web 资产，旧按钮依靠跳转即可进入新路径。
2. 75 系统时间落后 112 秒，90 落后 85 秒，导致平台短时授权上下文被拒绝。两台已校时并安装/启用 systemd-timesyncd，最终 NTP=yes、NTPSynchronized=yes，校时后授权上下文读取 HTTP 200。

平台只更新 Server 二进制层，保留原 web、compose、PostgreSQL 与 Redis。最初启动窗口的连接重置触发了一次保守回滚，随后使用有界就绪检查完成发布；最终运行的是下面记录的镜像和二进制。

## 备份与校验

- 平台备份：`/var/backups/remote-ops-mobile-settings-20261019-094944`，包含原 compose、原 image ID、数据库 custom-format dump 及可读取的目录清单。
- 平台原镜像/回滚 tag：`remote-ops-server:pre-mobile-settings-20261019-094944`，ID `sha256:66a518f34ecbf3d22cc7e8c87e43adf7f956b55efcb6a5a56924dca794a51831`。
- 最终平台镜像：`remote-ops-server:mobile-settings-final-20261019` / `remote-ops-server:latest`，ID `sha256:e934d331d41c3c9fec2b261ce44b033498c60cbcfa9183f515d1dff4ba572445`。
- 75 原始备份：`/var/backups/screen-terminal-control-20261019-094636-56470`；入口修复前的中间二进制另存于 `/var/backups/screen-terminal-authpath-20261019-095751`。
- 90 原始备份：`/var/backups/screen-terminal-control-20261019-095529-39970`。
- Server SHA-256：`79b1a9f9384480e7ab7e91b6ab329d01ff6dd875ce67d3b57453a6ceba60b320`。
- terminal-control SHA-256（合并输入入口后的最终版本）：`8e0372441e7ceea301983cc1eff13dc8dfe202853ea5c23afc85e5b63d7bc8a6`。
- maintenance helper SHA-256：`b0867b14b401d474874ddd6aa0356a06b253672505d0bc63b953bec7e4ab5d70`。
- compose SHA-256 保持 `79385d6fb679775de23b291247bda10808fbd546d4a59526c94a02b00c89020c`。

平台回滚时，在 `/opt/remote-ops` 执行：

```sh
docker image tag remote-ops-server:pre-mobile-settings-20261019-094944 remote-ops-server:latest
docker compose -p remote-ops -f docker-compose.yml up -d --no-build --no-deps --force-recreate server
```

终端原始备份保留了安装前文件树。回滚时仅恢复需要的程序、unit 与规则，并关闭新增维护热点服务；不要覆盖此后新修改的网址或网络配置。

## 尚需用户/设备验证

### 输入入口合并后的复核

已删除独立“文字输入”导航与页面，将唯一输入区固定放在“远程大屏”，移除重复回车按钮及跨页搬移输入区的代码。网络与遥控导航图标补齐，切页回到页顶。

重新部署仅替换并重启 terminal-control，未重启 Agent、大屏或维护服务。75 备份位于 `/var/backups/screen-terminal-unified-input-20261019-102348`，90 位于 `/var/backups/screen-terminal-unified-input-20261019-102350`；两台配置校验和大屏进程快照部署前后一致。

本机浏览器完整交互使用测试 API 验证发送与清空；部署后另以真实 Chromium 逐页检查 90/75 的电脑和手机页面，确认四个入口、唯一输入区/回车、实际大屏截图正常、草稿切页保留、没有横向溢出及 JavaScript 异常。现场检查拦截所有非 GET/HEAD 请求，没有发送输入或修改配置。实测截图位于 `agent/tests/artifacts-terminal-ui-20261019/live-*.png`。

### 设备能力与待办

- 90 需要在运维平台完成学校/食堂绑定，才可从平台远程进入；当前可直接打开 `http://192.168.1.90/`。
- 实际修改 IP、Wi-Fi 连接、超时回退和热点手机接入未在运行中的网关上执行，相关软件测试见功能说明；真实 Wi-Fi/AP 需具备对应硬件。
- 服务端既有的 8 组 Web 代理测试失败与 vet 诊断仍保留，未作为本次新增功能全部通过的依据。
- ISO/PXE 镜像没有重建。


### Settings menu shortcut (2026-10-19)

Added one full-width settings button in remote keyboard shortcuts, sending the existing Ctrl+Alt+S binding (ctrl+alt+s). Backend restricts this to the fixed allowlist. Go tests and all four browser fixture tests passed, including one settings request per click on desktop and mobile. Deployed to 75 and 90; kiosk process and configuration hashes preserved.

Terminal SHA256: `37e96c33c66181d60581bcde1c33f73de578bbfc50c100e3bca4a05eb9e8a395`

192.168.1.75: /var/backups/screen-terminal-settings-shortcut-20261019-102837

192.168.1.90: /var/backups/screen-terminal-settings-shortcut-20261019-102838


### Device identity simplification (2026-10-19)

Device IP and hostname are displayed only in the top-right header (mobile header badge). The sidebar footer displays only terminal release version. Removed the screen summary card and redundant component-version card on maintenance. Internal component metadata remains available for diagnostics. Four browser tests passed. Only terminal-control restarted on both devices; kiosk process and configuration hashes preserved.

Terminal SHA256: `89bb572b40b51160ddcbf48cfd6e3e258bbc4a9f30856d4b24abcfbc404ee811`

192.168.1.75: /var/backups/screen-terminal-identity-20261019-103018

192.168.1.90: /var/backups/screen-terminal-identity-20261019-103019


### Aligned remote columns and refresh persistence (2026-10-19)

Desktop remote screen and input cards share the same bottom edge; mobile remains stacked. Active section is stored per device path in sessionStorage and restored after permission checks, with fallback to an allowed section. Network confirmation flow retains priority. All four browser tests passed, including desktop/mobile reload of all four sections and desktop bottom-edge measurement.

Terminal SHA256: `fd4dae0f2080ec4ebcddc5960197c2cf43033b580cda463c8e073721f582be6d`

192.168.1.75: /var/backups/screen-terminal-layout-20261019-103336

192.168.1.90: /var/backups/screen-terminal-layout-20261019-103337


### Compact mobile identity badge (2026-10-19)

Replaced wrapping flex layout with content-sized two-column grid: icon and IP on first row, hostname spans second row. Removes empty leading space in mobile badge. Four browser tests passed. Deployed to 75 and 90 with configuration hashes and kiosk process preserved.

Terminal SHA256: `7ab04210d60c56c4f112e3edf8e56c200eb6d2b87b40a0933e02eb78dc23538e`

192.168.1.75: /var/backups/screen-terminal-badge-20261019-103953

192.168.1.90: /var/backups/screen-terminal-badge-20261019-103954


### Settings menu screenshot timing (2026-10-19)

After the fixed settings shortcut succeeds, defer the next screenshot by 2000ms and follow up at 1200ms intervals during the initial 3500ms settling window. A pending capture cannot overwrite the delay. Five browser tests passed, including no early capture and a second capture before the regular five-second interval. Both devices serve the updated JS; kiosk process/configuration preserved.

Terminal SHA256: `a543d057a5a8d618b651b31645bb78694abc0cdac18d0863fa55d95373a9b0d1`

192.168.1.75: /var/backups/screen-terminal-menu-delay-20261019-105157

192.168.1.90: /var/backups/screen-terminal-menu-delay-20261019-105158


### Unified half-second capture (2026-10-19, supersedes menu timing above)

All successful remote actions schedule capture 500ms after the latest action. Capture completion restarts the five-second polling timer. Removed settings-specific two-second delay, 1.2-second floor and follow-up window. Backend screenshot rate floor is now 500ms. Five browser tests and terminal-control Go tests passed; timing test verifies half-second capture and a fresh five-second interval. Deployed to 75 and 90 with kiosk process/configuration preserved.

Terminal SHA256: `a0ea73c9b006ae8bbe2830b4bd29158a97cab2214c90aa6d76a9087a7aac052e`

192.168.1.75: /var/backups/screen-terminal-half-second-20261019-105352

192.168.1.90: /var/backups/screen-terminal-half-second-20261019-105353


### Boot hotspot policy (2026-10-19)

Start maintenance AP on the first five-second monitor tick when an AP radio is available and no Wi-Fi connection is active/connecting. Ethernet does not affect AP. A successful Wi-Fi connection shuts down AP without disabling fallback; connecting/pending network checkpoints suppress AP reactivation. Allow 45 seconds to reconnect after Wi-Fi loss before fallback AP. Explicit manual stop still disables automatic AP until service restart. Eleven Linux policy tests passed. Updated maintenance helper only on 75 and 90; configuration hashes and kiosk process preserved. Both devices have Ethernet only, so physical AP/Wi-Fi transition remains unverified.

Helper SHA256: `7635ff182761491f88e0bc6d242f836162b1f0c3a6716228ace1651b15b66b3f`

192.168.1.75: /var/backups/screen-maintenance-boot-ap-20261019-112913

192.168.1.90: /var/backups/screen-maintenance-boot-ap-20261019-112914


### Separate Wi-Fi failure and link-loss recovery (2026-10-19)

Confirmed failed Wi-Fi attempts publish a local failure marker after successful NetworkManager rollback. The AP monitor consumes it and bypasses the reconnect grace; connecting-to-disconnected transitions also trigger recovery. Established Wi-Fi loss uses a 30-second reconnect grace instead of 45 seconds. Recovery runs on the next five-second monitor tick, with no extra failure countdown. Pending network checkpoints still block takeover. Thirteen Linux policy tests and terminal-control Go tests passed. Updated helper and terminal-control on 75/90; both services healthy, kiosk/configuration preserved. Wireless hardware transition remains unverified on these Ethernet-only devices.

[
  {
    "host": "192.168.1.75",
    "output": "/usr/local/lib/screen-maintenance.py.wifi-recovery-new: OK\n/usr/local/bin/screen-terminal-control.wifi-recovery-new: OK\n/var/lib/screen-kiosk/kiosk-url: OK\n/home/screen/.config/canteen-agent/server-url: OK\n/etc/canteen-agent/config.json: OK\nactive\nactive\nactive\nBACKUP=/var/backups/screen-wifi-recovery-20261019-113205\n",
    "hashes": {
      "/usr/local/lib/screen-maintenance.py": "f8b387890f43b7a4fccd3cbbb89e289a03ef09727c3dbdbf55676108c8846fe6",
      "/usr/local/bin/screen-terminal-control": "131a20eff8259794e886bff700711b553e4fafb588bd20739c7caee3a615cc33"
    }
  },
  {
    "host": "192.168.1.90",
    "output": "/usr/local/lib/screen-maintenance.py.wifi-recovery-new: OK\n/usr/local/bin/screen-terminal-control.wifi-recovery-new: OK\n/var/lib/screen-kiosk/kiosk-url: OK\n/home/screen/.config/canteen-agent/server-url: OK\n/etc/canteen-agent/config.json: OK\nactive\nactive\nactive\nBACKUP=/var/backups/screen-wifi-recovery-20261019-113207\n",
    "hashes": {
      "/usr/local/lib/screen-maintenance.py": "f8b387890f43b7a4fccd3cbbb89e289a03ef09727c3dbdbf55676108c8846fe6",
      "/usr/local/bin/screen-terminal-control": "131a20eff8259794e886bff700711b553e4fafb588bd20739c7caee3a615cc33"
    }
  }
]


### Separate wired and Wi-Fi settings cards (2026-10-19)

Removed interface-type switching; independent cards preserve separate drafts and request parameters. Missing hardware disables the respective fieldset with a visible explanation. Six browser tests passed, including independent submissions on desktop/mobile, credentials isolation, and unavailable Wi-Fi hardware. Updated terminal-control only on 75/90, preserving kiosk process and configuration hashes.

Terminal SHA256: `6bca669eebf4946ea39cb4b8d16c1950dce2a36f0e15e862bea92880d22df081`

192.168.1.75: /var/backups/screen-terminal-split-network-20261019-113430

192.168.1.90: /var/backups/screen-terminal-split-network-20261019-113431


### Align Web network controls with native menu (2026-10-19)

Replaced two combined forms with the native three operations; automatically choose interfaces and remove visible interface selectors. Match labels/address-method behavior and accept subnet masks. Status API provides active Wi-Fi SSID and mode to save parameters independently without re-entering passwords. Six browser tests and terminal-control Go tests passed. Real desktop/mobile layouts checked on both devices without network writes; configuration hashes/kiosk process preserved.

Terminal SHA256: `963ff38f8c7451058c23674d3e8cb03a724b9356af632e51ac3f2183c3d97294`

192.168.1.75: /var/backups/screen-terminal-native-network-20261019-113841

192.168.1.90: /var/backups/screen-terminal-native-network-20261019-113842


### Restore current configuration on mobile (2026-10-19)

Removed mobile-only CSS hiding the current startup-page card for users with manage permission. Six browser tests passed including 360/390px visibility. Both devices updated; live mobile checks at 360/390/430px confirm current URL/configuration status card visible without horizontal overflow. Configuration hashes/kiosk process preserved.

Terminal SHA256: `0edfc8afe671ca9558b8a94c20ce48fcb41cc1f66f8dd2aebd78998bcde5aaa9`

192.168.1.75: /var/backups/screen-terminal-mobile-summary-20261019-114132

192.168.1.90: /var/backups/screen-terminal-mobile-summary-20261019-114133


### Event-driven maintenance monitoring (2026-10-19)

Replaced five-second command polling with NetworkManager D-Bus signals and Gio/inotify events for failure/checkpoint files, debounced by 150ms. Startup still checks immediately; independent recovery timers preserve the 30-second link-loss delay, starting at the actual disconnect event. DHCP exit wakes monitoring. A 60-second watchdog and listener reconnect loop provide fallback. Reuses existing python3-gi; standalone installer now explicitly includes it. Eighteen Linux tests passed, covering policy, deadline scheduling, signal filtering, file events and no five-second idle polling.

Both live devices have D-Bus subscriptions/inotify registered; stale test failure markers were consumed in 0.20-0.21s without network changes. One-minute maintenance-service CPU samples (single-core percentage): 75 = 0.2293%, 90 = 0.1610%; prior five-second polling samples were about 1.8-2.0%. Memory is now 18.0-18.3 MiB, approximately 4-5 MiB higher than before. No wireless adapters exist on these devices, so physical AP/Wi-Fi transitions remain unverified. Kiosk process/configuration hashes preserved; only maintenance service restarted.

Helper SHA256: `426af87b967a205b341b9b07890bddf4eb8491ae6d9508abdbbd255f6611e864`

192.168.1.75: /var/backups/screen-maintenance-events-20261019-115048

192.168.1.90: /var/backups/screen-maintenance-events-20261019-115050


### Onboarding network-settings QR (2026-10-19)

Added a URL QR alongside onboarding instructions, using active AP address or the first private LAN address with /#page=network. Separate Wi-Fi enrollment QR remains available when AP is active. Cache successful QR images by content. Web entry honors explicit permitted page before saved section. Nineteen helper tests and seven browser tests passed; both generated PNGs decoded with OpenCV and both links opened the network section in mobile Chromium. 1280x800 and 1920x1080 onboarding layouts fit without overflow. Deployed helper, terminal-control and onboarding HTML to both devices with backups; preserved kiosk process/configuration hashes. Refreshed only the already-unconfigured Chromium page on 75; a real screenshot QR decoded to its network-settings URL. 90 playback left unchanged.

[
  {
    "host": "192.168.1.75",
    "output": "/usr/local/lib/screen-maintenance.py.setup-qr-new: OK\n/usr/local/bin/screen-terminal-control.setup-qr-new: OK\n/usr/local/share/screen-kiosk/unconfigured.html.setup-qr-new: OK\n/var/lib/screen-kiosk/kiosk-url: OK\n/home/screen/.config/canteen-agent/server-url: OK\n/etc/canteen-agent/config.json: OK\nactive\nactive\nactive\nBACKUP=/var/backups/screen-setup-qr-20261019-115515\n",
    "hashes": {
      "/usr/local/lib/screen-maintenance.py": "ad7908cb4c646c4c9fe7d2560e74670c151d02df9bde2b8535fecd2b2b42f35c",
      "/usr/local/bin/screen-terminal-control": "173c75e6e3b845e9f76fbaf8813b9f5e9639dd386861405d2be450fc0254b8f5",
      "/usr/local/share/screen-kiosk/unconfigured.html": "1fd8a1e66066f2d3d459e5aa502c2ff3a9a083fa4e47701ebbc3522c99773302"
    }
  },
  {
    "host": "192.168.1.90",
    "output": "/usr/local/lib/screen-maintenance.py.setup-qr-new: OK\n/usr/local/bin/screen-terminal-control.setup-qr-new: OK\n/usr/local/share/screen-kiosk/unconfigured.html.setup-qr-new: OK\n/var/lib/screen-kiosk/kiosk-url: OK\n/home/screen/.config/canteen-agent/server-url: OK\n/etc/canteen-agent/config.json: OK\nactive\nactive\nactive\nBACKUP=/var/backups/screen-setup-qr-20261019-115517\n",
    "hashes": {
      "/usr/local/lib/screen-maintenance.py": "ad7908cb4c646c4c9fe7d2560e74670c151d02df9bde2b8535fecd2b2b42f35c",
      "/usr/local/bin/screen-terminal-control": "173c75e6e3b845e9f76fbaf8813b9f5e9639dd386861405d2be450fc0254b8f5",
      "/usr/local/share/screen-kiosk/unconfigured.html": "1fd8a1e66066f2d3d459e5aa502c2ff3a9a083fa4e47701ebbc3522c99773302"
    }
  }
]
