# 大屏 Web 控制开发准备方案

> 状态：本文件保留最初的设计基线；阶段 1/2 首批已进入实现，当前编译/部署状态见 [首批实现说明](terminal-web-control-implementation.md)。无线网卡 AP/STA 能力尚未核查。目标设备为 192.168.1.90、192.168.1.75。

## 目标与已定架构

提供统一响应式终端配置页，手机可在维护热点或 LAN 访问；服务端授权用户通过 Agent 通道打开同一页面、使用同一后端。大屏保留现有 GTK 设置作为兜底，并与 Web 共用配置/动作实现。终端本地服务独立于 Agent 云连接运行，以 `screen` 普通用户启动；平台暂时离线时，本地配置仍可用。每台设备独立认证；不得将服务公开到公网、接受任意命令或放宽普通隧道的 loopback 限制。

首批范围：系统信息、大屏设置（网址与清理缓存）、Agent 服务端地址、文字输入，以及本地直连与平台远程入口。后续依次完成网络设置/热点恢复、低频画面与轻遥控。缓存复用现有受限 helper，保留网站数据。Agent 离线时拒绝新远程写操作，不自动排队等待未来执行；已经由终端接受的任务继续执行并持久保存结果，重连后按任务 ID 查询。

## 现有实现（不是已完成的 Web 控制）

| 领域 | 现有代码与行为 | 复用边界 |
|---|---|---|
| 大屏配置 | `iso-build/assets/screen-settings-gtk.py` 保存 `/var/lib/screen-kiosk/kiosk-url`，并在 `CONFIG_DIR + "/server-url"` 保存 Agent 服务端地址；当前配置 UI 是 GTK。 | URL/配置校验与共享读写逻辑可抽取供 GTK、本地 HTTP 后端调用；配置文件权限继续仅限本机管理用户。 |
| 大屏运行 | `iso-build/assets/screen-kiosk-session` 启动持久 Chromium profile；`install-screen.sh`、`iso-build/build.sh`、`pxe-build/build-pxe.sh` 安装/打包 kiosk 文件。 | 新 daemon、UI 静态资源、systemd unit、权限/目录和构建清单必须三条安装路径保持一致。 |
| Agent 通道 | `agent/cmd/agent/main.go` 的 `envelope` 与 `case "OPEN"` 处理 `OPEN/OPEN_OK/DATA/CLOSE`，通过 `net.DialTimeout` 建立 TCP 字节流。普通目标要求在授权网段且拒绝 loopback；`gateway_self` 目前只允许 `127.0.0.1:22`。 | 此通道是 TCP 代理，不是配置 RPC。不得扩大 `OPEN` 的本机目标白名单。新增 `OPEN` 的受限 `TargetType=terminal_config` 分支，仅能连接固定 Unix socket；普通 OPEN 与 gateway_self 的原约束不变。 |
| 服务端 Agent 会话 | `server-go/cmd/server/main.go` 的 `ws` (`/agent/connect`) 负责 Agent 注册认证、保持 `agentConn` 并接收控制消息；`session_tunnel.go` 的 `dialSessionTarget` 通过现有 `OPEN` 开通会话字节流。 | 在已有 Agent 身份和绑定态上增加终端配置消息的严格解码、设备 ID 绑定、请求/结果关联、超时与审计；不要把任意 HTTP host/port 转成 `OPEN`。 |
| 服务端权限 | `server-go/cmd/server/main.go` 的 `authenticate`、`tenant_gate.go` 的 `tenantGatewayAllowed`/`tenantDeviceAllowed`，及 `permissions.go` 的角色权限配置是现有边界。当前 web/ssh 等权限不能默认等价于改网络或大屏配置权限。 | 新增细分 `terminal.read`、`terminal.manage`、`terminal.input` 权限并复用组织/部门 scope。高影响网络变更应单独确认权限，审计执行人、设备、操作和结果。 |
| 服务端页面 | `server-go/web/` 有 `admin.html`、`terminal.html` 等静态页面；`main.go` 在 `mux` 上用显式路由 `http.ServeFile` 提供页面，且注册 `/api/v1/...` API。 | 可复用 Go 标准库 `net/http` 与显式静态页面路由；目前没有统一 Web 终端配置页面或终端配置 API。`go.mod` 为 Go 1.23，服务端依赖含 gorilla/websocket、pgx、redis 等；Agent 依赖 gorilla/websocket、x/net。源码目前只看到 migrations 的 `go:embed`，Web 目录由文件路径提供，并非已嵌入。 |

## 建议的首期组件与接口

### 终端本地服务

- 确定新增 `agent/cmd/terminal-control/` 命令、`agent/internal/terminalcontrol/` 后端和嵌入其中的 `web/` 静态页面，复用现有 Agent Go module；独立 systemd 服务 `screen-terminal-control.service`，属于终端发行包，不另起一个产品版本。它不依赖 Agent 进程/云连接，绑定仅限维护 AP 与 LAN 接口，防火墙不开放 WAN。
- HTTP 服务用 `net/http`，同源提供嵌入静态前端及版本化 `/api/v1/terminal/...` 路由。Go 标准库 `embed` 可打包共享 UI；服务端平台只代理该固定 UI/API 路径，避免维护两套前端。
- 本地身份采用每设备随机凭证/配对流程，凭证文件归服务运行用户 `screen` 所有，权限为 0600，目录为 0700，禁止通过静态资源、接口或日志返回凭证；首次接入必须显式配对。不能以浏览器可伪造的 `X-Forwarded-*`、Origin 或平台请求头免除本地认证。热点二维码只携带 SSID/地址，不放明文长期管理密码。
- 服务进程以 `screen` 普通账号运行。需要 NetworkManager 改网或改 root 配置时，不授予通用 sudo；另设窄权限 root helper，只接受结构化、枚举化参数，参数与接口名校验并返回 job ID/状态。
- 规划 API（按下述分期实现）：`GET /api/v1/terminal/info`、`GET|PUT /api/v1/terminal/network`、`GET|PUT /api/v1/terminal/kiosk`、`GET|PUT /api/v1/terminal/agent`、`POST /api/v1/terminal/input`、`POST /api/v1/terminal/browser/cache-clear`、`GET /api/v1/terminal/jobs/{id}`。任务创建返回 202 和 job ID；输入/缓存等操作支持幂等键，避免重试导致重复操作。每条写操作做 CSRF/Origin/认证校验、限流和审计；网络变更用异步 job，断开当前手机连接后仍可读取最终结果。
- 缓存清理作为异步维护 job：终端侧按安全生命周期退出 Chromium、清理固定资源缓存目录并恢复大屏；Web 操作者留在自己的页面查看 job 状态，不能关手机/电脑上的浏览器页面，也不触发终端 GTK 设置窗口弹出。GTK 菜单可以继续用既有“提交后关闭本机设置窗口”的交互，但不机械复制到 Web。

### 平台远程入口与 Agent 消息

- 平台 UI 仅在用户有 `terminal.read/manage/input` 且对目标 gateway 的组织 scope 通过后展示入口。复用 `authenticate` 与 tenant 授权数据；终端配置以运行 Agent 的 gateway 为对象；仅有下属普通设备权限不能获得整个终端的配置权。不得沿用普通 Web 访问授权 `web_request`。
- 同一前端通过平台 `/api/v1/...` 代理层访问设备；平台只暴露固定终端资源，设备 ID 从服务端已授权实体解析，不能由浏览器任意指定 host、port、socket 或命令。
- 复用现有字节流传输，仅新增 `OPEN.TargetType=terminal_config`。Agent 必须已认证且已绑定；该分支拒绝客户端传入目标 host/port，仅 `net.Dial("unix", "/run/screen-terminal-control/agent.sock")`。普通 `gateway_self` 仍只对应本机 SSH。不用 SSH 执行命令，也不新增任意端口入口。
- Unix socket 是平台访问的内部入口，与 LAN HTTP 入口分离。平台在每次操作时校验 terminal 权限与 gateway scope，并传递短时、绑定用户/设备/动作的授权上下文；终端严格限制方法和路径。LAN 请求不能靠伪造相同请求头走内部身份。登出、撤权和设备重新绑定时，旧配置会话应失效。
- 平台入口建议为 `/terminal-config/{gatewayID}/`，通过固定内部通道代理同一页面及其相对 API 路径；前端不使用指向站点根目录的绝对资源路径。socket 权限仅允许规定的服务身份访问；终端 API 自身负责 job ID、幂等和持久结果，避免把传输 request ID 当作任务状态。
- 普通目标的 `OPEN` 和现有业务 web proxy 保持原样，继续拒绝普通 loopback 目标。不能把配置服务变成可探测端口或执行 shell 的代理。

## 网络与认证风险/待决项

1. 无线网卡能否同时维持 AP+STA、驱动的 `valid interface combinations`、NM 版本及 DHCP/DNS 组件尚未调查；不能假设单 Wi-Fi 可稳定并发热点与上联。需后续实机确认。暂定策略：有线已连时可选择常驻维护 AP；纯 Wi-Fi 配网时 AP 切 STA，STA 失败则恢复 AP，并保留有线/LAN兜底。切换需事务式 job、倒计时回滚、配置备份。
2. 当前 GTK 改网入口、NetworkManager profile 管理及 root helper 权限需在实现前核实，特别是静态 IP 保存后连接重激活、远程访问中断与自动回滚。
3. 本地服务目前用 HTTP，仅允许 loopback/当前私网接口且要求一次性配对后的认证；只应在可信私有局域网访问，因为本地 HTTP 不加密。平台入口仍走平台自己的传输保护和认证。还需持续落实暴力尝试速率限制、会话过期、日志脱敏、凭证轮换。服务端代理不能将本地设备认证绕过为平台请求头信任。
4. 服务端同页代理需明确 WebSocket/SSE/大文件行为和跨域/CSRF策略；首期尽量同源、无任意代理。

## 分期与预计改动清单（后续开发，不是本轮改动）

**阶段 1：本地配置中心。** 在 `agent/cmd/terminal-control/` 建立独立服务；抽取配置模型/校验，完成本地认证、系统信息、大屏网址/清理缓存、Agent URL、文字输入和电脑/手机自适应页面。文字输入仅发送文本与枚举按键，不接受命令；首批仍需目标输入框已有焦点，完整无鼠标操作由后续轻遥控补齐。GTK 菜单保留，并逐项接入共用动作，不能以本地服务暂时不可用为由丢掉维护兜底。新增 unit、构建/安装条目，同步三条安装路径。

**阶段 2：平台远程入口。** 新增 gateway 级 terminal 权限、固定页面代理和 `terminal_config` Unix socket 通道；平台与直连使用同一套页面。Agent 离线时显示不可用；终端已接受的任务在断连后继续执行。预计改动：Agent OPEN 分支、服务端授权/路由/固定终端代理、管理页面入口，必要的权限/审计 migration。

**阶段 3：网络和热点。** 基于 NetworkManager 完成 DHCP/static、Wi-Fi 扫描与连接、异步应用/回退。先读取90/75网卡能力，再实现首次初始化AP、有线联网下常驻维护AP、Wi-Fi配网后切STA、失败恢复AP。不能将“外网不通”直接判为配网失败；不得桥接维护热点与业务内网。初始化二维码分为连接热点与打开配置页，不能依赖手机必然自动弹门户。

**阶段 4：轻遥控。** 低频截图点选、滚动与明确授权的按键操作，完成普通业务网页的无实体鼠标键盘操作；维持带宽上限，不开放通用命令行。

首批文件位置固定为：`agent/cmd/terminal-control/main.go`、`agent/internal/terminalcontrol/`（认证、配置、任务、嵌入前端）、`iso-build/assets/screen-terminal-control.service`；平台阶段新增 `server-go/cmd/server/terminal_control.go` 并接入现有权限/页面入口。新二进制与所需权限配置同时进入 `agent/build.sh` 或同目录专用构建脚本、`install-screen.sh`、`iso-build/build.sh`、`pxe-build/build-pxe.sh`，不能只更新在线安装路径。前端零 CDN 依赖。

缓存交互保持：本机GTK提交后关闭整棵设置窗口树；浏览器退出、清理后重新打开大屏，不能弹回GTK。Web操作者留在自己的页面查看任务结果，不能关闭手机或电脑浏览器。结果文案区分“已接受”“清理完成”“浏览器已启动”，不能仅凭文件已删除就宣称网页已加载成功。

## 本轮范围

本文记录原始开发准备决策；当前实现及部署状态见 terminal-web-control-implementation.md。硬件 AP 能力尚未检查；后续按用户要求继续阶段 3/4。
