# 大屏 Web 设置首批实现说明

2026-10-19 手机配置补全：网络配置、维护热点与轻遥控已加入当前源码，安装与镜像清单同步调整，已部署到平台与 90/75。功能边界见 [手机终端配置补全](terminal-mobile-settings.md)，实际结果与回滚信息见 [部署记录](terminal-mobile-deployment-20261019.md)。以下旧部署记录属于各自日期的历史检查点。

状态：阶段 1、2 首批代码已实现并已部署到 90、75 和平台；仅做编译及部署状态核验，没有执行功能测试。agent/cmd/terminal-control/ 当前集中承载服务端实现，尚未拆为独立 internal 包。网络热点/AP 切换和画面遥控尚未实现，沿用原方案文档的后续阶段。

2026-09-29 后续修订：本地访问为 HTTP 80（两机端口空闲），私网直连无需配对；保留本机目的地址、Host、来源和私网客户端限制，平台 Unix socket 的账号/权限校验不变。systemd 服务新增 AF_NETLINK，仅用于 Go 枚举本机接口；之前403原因是沙箱禁用 net.Interfaces 所需的 netlink socket。修改后编译为 Linux amd64 ELF并部署，只重启 terminal-control，未重启 kiosk/Agent。

## 访问方式

终端本地服务由 screen-terminal-control.service 以 screen 用户运行，通过 HTTP 监听 80。GTK“设置中心”里的“Web 设置”显示可用 IPv4 地址；同一私有局域网内直接打开即可，无需配对或输入端口。平台入口为设备详情中的“大屏设置”，路径 /terminal-config/{gatewayID}/，仍要求平台账户和 terminal.read/manage/input 设备授权。

本地 API 包含设备信息、kiosk URL、Agent 地址、文字/枚举按键输入、异步缓存清理任务与任务状态。平台固定代理同一嵌入页面与 API 到 Agent 的 terminal_config Unix socket；该 OPEN 类型拒绝 host/port，仅能连 /run/screen-terminal-control/agent.sock。本地服务校验实际连接目标为 loopback 或当前启用的私网接口 IP，Host 为该目标 IP，客户端来自私网/loopback；所有写 API 严格校验同源 Origin 和 Fetch Metadata。平台 socket 仍单独校验短时用户、设备、动作上下文和平台权限。HTTP 不加密，仅限可信私有局域网使用。没有通用命令接口。

缓存清理沿用原有 kiosk session/helper 请求、处理中、结果文件流程；任务具有幂等键和持久状态。清理仅针对固定网页资源缓存，保留用户 profile 数据和登录状态；Service Worker 自身缓存不在清理范围内。清理失败/服务重启后的结果会按 job ID 保留，不自动重放中断请求。Agent 地址变更后以持久 job 异步请求 Agent 重启。文字通过剪贴板粘贴，回车/清空是固定动作；需要目标输入框已有焦点。

## 构建与部署组件

- 本地服务：agent/cmd/terminal-control/、agent/screen-terminal-control.service、agent/build.sh、agent/install-agent.sh。
- 平台代理与入口：server-go/cmd/server/terminal_control.go、server-go/cmd/server/main.go、server-go/web/admin.html、server-go/cmd/server/tenant_organizations.go。
- GTK 本地访问说明入口：iso-build/assets/screen-settings-gtk.py。
- 安装打包：install-screen.sh、iso-build/assets/0100-kiosk-config.hook.chroot、agent/stage-image.sh 和 PXE 调用的镜像 staging 路径。
- 系统版本显示读取设备既有的 /var/lib/screen-kiosk/version：第一行是终端版本，agent 字段单独展示 Agent 版本；缺少元数据时显示未提供，不用 Agent 版本代替终端版本。

源代码版本仍由项目原 Agent/server 版本信息管理，本次没有新增独立产品版本。部署时应从当前源构建新 Agent、terminal-control 和 server 二进制；勿复用旧 agent/dist 产物。后续验证与实际操作按开发准备方案 docs/terminal-web-control-plan.md 的阶段 3/4 进行。

## 2026-09-29 部署记录

已部署到 192.168.1.90 与 192.168.1.75。两台的 screen-kiosk.service、screen-terminal-control.service、canteen-agent.service 均报告 active；没有执行 Web 功能测试或缓存清理。部署保留了两台原 kiosk-url 和 Agent server-url（文件哈希部署前后相同），未改浏览器 profile。

- 90、75 部署前原始文件备份：两台各自在 /var/backups/screen-terminal-web-20260929-174018。后续 174353（90）和 174403（75）是一次 Windows 格式误包被上传后、Linux 修复包覆盖前的中间备份，不可用于回滚。
- Agent Linux amd64 SHA-256：968a78e17f45de2df65da4a6781a49d10e17ddeaef1ba6e7a315b607fcb69cd7
- terminal-control Linux amd64 SHA-256：bc24329a583c2e8cc5581d430e186218d8ea2fee31b67013b26098b2ef30cf7b
- server Linux amd64 SHA-256：d3bedf48ee7b1bc4d2311214a9f3d207a0541dfcc3f30f01f15c27c68182d2e5
- terminal-control HTTP 80/免配对 Linux amd64 SHA-256：a03d0d5012a542c9a14a6abbec0fbfba4e27e028dcfde14468fa0b7de39c1db8
- terminal-control 桌面/移动布局及版本读取修订 Linux amd64 SHA-256：89d48e833b7e2abd2dd32e51574dcea7cdc1284e380b93f77b05826400da75a4
- screen-terminal-control.service SHA-256：5fc5f15889ae893fd54adae21b78e730fbbbc0ec1b8dacc7c73bd0553f684371

上述产物经 ELF64 amd64 文件头检查。平台更新以原镜像为基础，仅复制更新后的 server 二进制和 server-go/web；部署记录与回滚方式见下文。

首轮设备上传误用了 Windows 默认 GOOS 的可执行文件，服务因此 auto-restart。随后三份二进制全部使用 GOOS=linux、GOARCH=amd64、CGO_ENABLED=0 重新构建，逐台覆盖部署并确认三个设备服务 active；上述 SHA 均为修复后的 Linux ELF 产物。

80端口/免配对修订备份：90 为 /var/backups/screen-terminal-http-20260929-20260929-180811；75 为 /var/backups/screen-terminal-http-20260929-20260929-180819。两台 screen-terminal-control.service 状态 active 且监听 TCP 80；Agent 和 kiosk 未重启。

### 平台部署

2026-09-29 已部署到 91.213.189.202 的 remote-ops 项目。采用旧镜像为基础，仅复制 Linux server 二进制和完整 web 目录；compose 文件未改，使用 --no-build --no-deps 只重建 server。没有运行业务/API功能测试。

- 部署备份：/var/backups/remote-ops-terminal-web-20260929-175013，含原 compose、原 image ID 和部署前 PostgreSQL custom-format dump（248K）。
- 保留回滚 tag：remote-ops-server:pre-terminal-web-20260929。
- 原 image ID：sha256:fb2dd842858fe6c0a461cc4f210a309e499c28c961fa8308b4af4be8b1b1ff50。
- 新 image ID：sha256:e5e2cf2adbef02e74879a8ae2da5553371f0efe664467c57a28c921bb3392c17。
- 容器 remote-ops-server-1 为 running，RestartCount 0；启动日志未发现 fatal/panic。PostgreSQL、Redis 保持运行，未重建。
- compose SHA-256：79385d6fb679775de23b291247bda10808fbd546d4a59526c94a02b00c89020c。

回滚命令：docker image tag remote-ops-server:pre-terminal-web-20260929 remote-ops-server:latest；随后在 /opt/remote-ops 执行 docker compose -p remote-ops -f docker-compose.yml up -d --no-build --no-deps --force-recreate server。

### 2026-09-29 Web界面重新布局

将终端 Web 设置页调整为桌面侧栏导航和分区内容，窄屏改为顶部横向导航；本次部署没有更新 Agent、平台、systemd unit、GTK 配置、kiosk URL 或 Chromium profile。版本空白的原因是旧 Web 端读取了设备上不存在的 /etc/screen-kiosk-version；现在使用 GTK 已读取的权威文件 /var/lib/screen-kiosk/version，并分别呈现终端系统版本与 Agent 版本，API 保留 version 字段作为终端版本别名。导航与写操作仍受平台 caps 限制；只读用户继续能看设备信息及启动页摘要。

- 90、75 部署前二进制备份均位于 /var/backups/screen-terminal-redesign-20260929-182327/screen-terminal-control。
- 新 terminal-control 二进制 SHA-256：89d48e833b7e2abd2dd32e51574dcea7cdc1284e380b93f77b05826400da75a4。
- 两台 screen-terminal-control.service 均报告 active，TCP 80 监听存在；没有做功能测试、页面截图、缓存清理或大屏/Agent重启。

### 2026-09-29 手机界面微调

手机断点下使用紧凑品牌栏和实际设备 IP，隐藏重复页头及管理用户重复显示的当前网址卡；只读访问仍保留当前网址摘要。分区导航等宽并使用 aria-current 表示选中项，触屏不保留 tap highlight/hover 状态，键盘 focus-visible 轮廓保留。PC布局未变。

- 90、75 本次部署前二进制备份均位于 /var/backups/screen-terminal-redesign-20260929-183009/screen-terminal-control。
- 新 terminal-control Linux amd64 SHA-256：a76e6f9d305eab4bf8f360804b7cc7a42dde75dff16a03097ba4ffa2506f1276。
- 两台 screen-terminal-control.service 均为 active，TCP 80 监听存在；未做功能测试或截图，只重启 Web 服务。

### 2026-09-29 手机头部与导航精修

补充手机端主内容顶部留白；品牌与实际 IP 胶囊并排，导航置于独立分段底，卡片与导航保持间距。桌面规则未变。本次只重启 terminal-control，没有功能测试或截图。

- 90、75 部署前二进制备份均位于 /var/backups/screen-terminal-redesign-20260929-183346/screen-terminal-control。
- 新 terminal-control Linux amd64 SHA-256：722b66dc4c8f380e026351454e526f0b35b13f08d4e0fbe03d57fa3e21273aed。
- 两台服务均为 active，TCP 80 监听存在。

随后将导航分段容器收窄为与品牌栏、主内容对齐的独立圆角控件，并增加底部留白。最终覆盖部署备份：90、75 均为 /var/backups/screen-terminal-redesign-20260929-183423/screen-terminal-control；最终 Linux amd64 SHA-256：4f4a4cee78ab98dc2c4c9c6222670c17e9c46073270264794ccc298f05067f3d。两台服务 active，TCP 80 监听存在；未做功能测试或截图。

### 2026-09-29 iPhone Safari 视口微调

手机端针对 Safari 视口高度加入 100vh fallback 与 100svh，页面高度保持自然延展，不禁用长内容滚动；加入 viewport-fit=cover、白色 theme-color 和根背景，顶部/底部仅应用 safe-area inset。PC布局不变。

- 90、75 部署前二进制备份均位于 /var/backups/screen-terminal-redesign-20260929-184015/screen-terminal-control。
- 新 terminal-control Linux amd64 SHA-256：7bc98948d52f5816d60cff8b8f73ede2a2f1704020590e7e6f420ba66bbb6b30。
- 两台 screen-terminal-control.service 均 active，TCP 80 监听存在；未做功能测试或截图。

追加手机滚动条及底部背景修订：仅隐藏 html/body 的系统滚动条，不限制纵向滚动或 textarea；mobile app-shell 使用纵向 flex，主栏填满最小视口剩余空间，避免内容较短时根白背景露出。最终部署 90、75，备份均为 /var/backups/screen-terminal-redesign-20260929-184612/screen-terminal-control；SHA-256：72418461690ee186f71714bd578c9e20e695b398b1652aa09b33f6e04aabc6ae。两台服务 active，TCP 80监听；未做功能测试或截图。

追加 iPhone Safari 底部主题同步：手机断点将根、body、app-shell、sidebar 与主栏背景统一为浅灰，内容卡仍白色；theme-color按手机/桌面断点分别设为浅灰/白色。部署备份两机均位于 /var/backups/screen-terminal-redesign-20260929-184836/screen-terminal-control；SHA-256：cde1dea02ca8dd4ec8203279693041b3ec45fa8c81e78ca3988c56e95155d168。两台服务 active，TCP80监听存在，未做功能测试或截图。

### 2026-09-29 Chromium进程核验与卡片边框修订

GTK与Web的保存网址最终共用 /usr/local/bin/screen-kiosk-clear-cache --stop-browser。GTK写入 kiosk-url 后经 screen-settings wrapper 调helper；Web后端写入同一文件后直接调同一helper。故根因相同；GTK wrapper仅将helper错误写到日志且关闭设置窗，Web将其作为503错误显示。实际Chromium主进程及sandbox子进程带固定profile参数，但screen用户读取部分 /proc/PID/exe 得EACCES，旧helper对此fail closed。

修复将可执行文件核验集中处理：readlink成功必须为 chromium/chrome；仅EACCES/EPERM时才读取 /proc/PID/comm 并精确匹配 chromium/chrome；comm读取失败及其他errno仍拒绝识别。候选仍必须属于当前uid且命令行精确使用固定profile；匹配进程继续作为profile占用进程参与cache清理等待。未放宽为任意进程或root操作。浏览器维护和Agent卡片改为普通细边框。

- 90、75部署前的terminal-control和helper备份均在 /var/backups/screen-terminal-redesign-20260929-185753/。
- terminal-control Linux amd64 SHA-256：8323a1c9db612f22cc56b08d04b86c3ae118ed75106a92c281191dc4ee3a9e8e；helper SHA-256：76f5c3d3ad9fe5c9e96b02dd35100e359b1f778f5a5a6e104df45c8a8e337a29。
- 两台terminal-control服务active，TCP80监听存在。只重启Web服务；未执行缓存清理、kiosk重启或功能测试。

### 2026-09-29 运维平台连接/绑定状态

Web维护页复用GTK与Agent现有marker，不以server URL存在推断在线或绑定。Agent ACK后更新 `/var/lib/canteen-agent/connected`，并按ACK写入/移除 `bound`。Web GET `/api/v1/terminal/agent` 现返回connectionStatus和bindingStatus；connected沿用GTK新鲜度窗口（mtime在当前时间前65秒内），同时要求connected不早于当前server-url配置mtime，避免保存新地址后旧marker显示为在线。未连接时binding为unknown；ENOENT按断开/未绑定来源语义处理，权限等读取错误显示unknown。接口不返回gateway ID、token或身份数据，GET路由沿用terminal.read/manage权限。

维护页每5秒最多串行刷新一次，仅在维护页活动且浏览器页面可见时轮询；8秒AbortController超时、失败显示未知，切页/隐藏页面使旧结果失效并中止请求。定时刷新不覆写地址输入框。浏览器维护与Agent设置卡恢复普通细边框。

- 90、75部署前terminal-control二进制备份均位于 `/var/backups/screen-terminal-agent-status-20260929-191052/screen-terminal-control`。
- 新terminal-control Linux amd64 SHA-256：`d0136a4e7567d5817e9d3ec71f8d9b10cd651816d0cae6b98183913d3fe971e9`。
- 两台terminal-control服务active且TCP 80监听存在；只重启Web服务，没有重启Agent/kiosk或执行功能测试。

## 2026-10-19 Dynamic iframe/frame proxy navigation

- Observed authenticated router home page at the session proxy path, with iframe `src=/html/ipconInfo.html` resolving to the platform root instead of the session path; that frame rendered the platform 404.
- Device menu JavaScript uses jQuery `.attr('src', ...)` when switching frame pages.
- Added synchronous iframe/frame src property and setAttribute hooks in `server-go/cmd/server/web_rewrite.go`, reusing the target-scoped URL mapper. No device-specific paths. HTML-string-created frames remain outside this change.
- Linux amd64 build passed, ELF header confirmed. Binary SHA256: `40882982b565d704fa41cd58f65a9b52a432db6390c91bda517bb060f0896818`.
- Deployed server-only binary layer over the previous production image, retaining existing web assets. Explicit executable mode set by COPY --chmod=755 (initial permission error corrected immediately).
- Rollback image: `remote-ops-server:pre-proxy-frame-20261019`. Compose and previous image ID backup: `/var/backups/remote-ops-proxy-frame-20261019-1620/`.
- Server running, /healthz reports postgres/redis healthy, /admin HTTP 200. No functional regression tests or browser reload performed, per user's standing testing preference. Existing proxy sessions may need reopening after server restart.

### Follow-up: frame embedding response policy

The rewritten iframe now navigated to the correct session-prefixed URL, but Chromium refused the embedded document. The isolated proxy branch itself unconditionally set CSP `frame-ancestors none`. Changed that authenticated branch to `frame-ancestors self` plus `X-Frame-Options: SAMEORIGIN`; kept other CSP directives and the non-isolated sandbox branch. Server-only binary redeployed, SHA256 `1108f675265994eb56e281163a1534e3ddf8031496b091780d3288527ba15f98`; rollback intermediate image `remote-ops-server:before-frame-policy-20261019`, original rollback remains `remote-ops-server:pre-proxy-frame-20261019`. Health check reports postgres/redis healthy. No browser navigation or functional tests performed.

## 2026-10-19 Remote Web compatibility pass (path-based sessions retained)

Implemented for the current path proxy; no wildcard domain/subdomain configuration was added.

- URL resolution now uses request-local device paths and document-local first base href. Encoded path segments, queries, fragments and above-root relative navigation retain the authenticated session namespace.
- JavaScript navigation uses a pinned Goja parser and source-position insertions (never execution); inline scripts, inline handlers and static string member forms are covered. Static module declarations are masked only in the parser copy; shadowed browser names are conservatively skipped. Source-map loading is disabled.
- iframe/frame attribute setters, srcdoc and synchronous HTML insertion paths, dynamic form submitter actions, anchors/new-tab/middle-click/download navigation, and dynamic script/style URLs are mapped through the existing device constraints. Srcdoc rewriting is depth-bounded and client installation is guarded per window.
- HTTP/HTML Refresh transitions are retained and rewritten. Same-device HTTPS transitions use the existing approved-endpoint/certificate-review flow; a POST redirect to certificate review becomes a navigation and must be resubmitted by the operator rather than silently replayed across the trust transition.
- Set-Cookie and document.cookie share per-session name/path mapping; only this device session's mapped cookies are forwarded. Default cookie paths derive from the actual upstream request directory. This does not provide origin-level localStorage isolation.
- Same-session Referer and Origin/Host are translated to the actual device authority with normal default-port formatting. Digest uses a page-rendered login flow, expiring HA1/CSRF/challenge state, real upstream request URIs and bounded replay; MD5/SHA-256 and session variants are supported. Digest auth-int remains explicitly unsupported. Request bodies beyond 4 MiB are never automatically replayed after authentication failure.
- Integrity attributes are removed only for local script/style resources which the proxy can rewrite. JS/CSS rewriting recognizes additional legacy MIME types, accepts up to 32 MiB, and reports oversized resources instead of silently passing incompatible source through. Other opaque resource formats and unparseable/generated runtime JS are not claimed as universally supported.

Validation: Go formatting/diff whitespace checks, generated client JavaScript node syntax check, Linux amd64 build, ELF architecture 62. No functional tests, browser reloads or device setting writes were performed, following the user's standing preference.
Binary SHA256: `32ac7f7d691bf3367b88618766880799f090b4fdc1fa7561dbc2e28c69716f39`.
Deployment backup: `/var/backups/remote-ops-web-compat-20261019/`; rollback image `remote-ops-server:pre-web-compat-20261019`. Existing production web assets are retained by layering only the new binary over the prior image.
