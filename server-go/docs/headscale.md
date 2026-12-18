# Headscale 节点监控

管理端通过 Headscale 0.29.x 的 [REST API](https://headscale.net/0.29.5/ref/api/) 查询组网状态和节点。

在管理端服务进程配置以下环境变量并重启服务。

| 变量 | 用途 |
| --- | --- |
| `HEADSCALE_URL` | Headscale HTTPS 源地址，例如 `https://headscale.example.com`。允许显式端口和末尾斜杠。 |
| `HEADSCALE_API_KEY` | Headscale REST API 密钥。存放在部署环境的密钥配置中。 |

平台管理员可以访问以下接口。

| 接口 | 响应 |
| --- | --- |
| `GET /api/v1/admin/headscale/status` | `configured` 表示已配置，`connected` 表示本次成功完成鉴权及节点查询。 |
| `GET /api/v1/admin/headscale/nodes` | 返回节点 ID、名称、组网 IP、在线状态和最近在线时间。 |

服务端校验 HTTPS 证书，拒绝重定向，每次查询最多等待 5 秒。默认情况下，管理端仅发起节点读取请求。

## 终端自动注册

自动注册默认关闭。需要 Headscale 0.29.x 单独试点实例，采用数据库策略模式，并已通过其 API 加载显式拒绝互通的策略 `{"acls":[]}`。服务端在每次签发前读取 `GET /api/v1/policy`，确认数据库更新时间，并核对策略为经固定指纹的初始拒绝规则或管理端维护的策略版本。按 API 响应中解码后的 `policy` 字符串原始 UTF-8 字节计算指纹，保留其中的空白和换行。文件模式的 API 读取磁盘文件，无法用于确认运行中的策略。

| 变量 | 配置位置及用途 |
| --- | --- |
| `HEADSCALE_ENROLL_ENABLED` | 管理端服务，设为 `true` 启用注册，默认为 `false`。 |
| `HEADSCALE_ENROLL_USER_ID` | 管理端服务，试点 Headscale 用户的数字 ID。 |
| `HEADSCALE_ENROLL_POLICY_SHA256` | 管理端服务，已核验试点策略的 64 位十六进制 SHA-256。 |
| `HEADSCALE_MANAGE_CLIENT_POLICY` | 设为 `true` 后，由管理端维护客户端和管理端的 Headscale 策略；默认关闭。 |
| `HEADSCALE_BROWSER_SOCKET` | 可选，管理端专用 tailscaled 的 Unix 套接字路径。组网概览按需读取本机状态，节点 ID 必须与 HEADSCALE_BROWSER_NODE_ID 一致。 |
| `HEADSCALE_CLIENT_USER_ID` | 技术人员客户端使用的 Headscale 用户数字 ID，须与终端注册用户不同。 |
| HEADSCALE_BROWSER_NODE_ID | 平台独占的管理节点数字 ID，必须为有效平台管理员登记的节点。 |
| SCREEN_HEADSCALE_ENROLL_URL | 终端可选。显式设置时固定控制地址，优先于服务端下发值。 |

管理端开启注册和策略管理后默认启用 tsnet、4via6 和专用节点自动授权。只有绑定后的 HTTPS 管理连接才能下发 Headscale 地址。终端无需安装 tailscaled，保留 Agent 状态目录以复用节点身份。旧环境显式配置的 HEADSCALE_USERSPACE_EXPERIMENTAL、HEADSCALE_LAN_EXPERIMENTAL、HEADSCALE_BROWSER_AUTO_GRANTS 仍然生效，切换前核对这些开关。

通过管理端日志确认预授权密钥送达及节点绑定，通过 `journalctl -u canteen-agent` 检查终端登录结果。出现登录失败时，核对 Tailscale 版本、服务状态、HTTPS 证书和注册前的客户端登录状态。关闭试点时，在 Headscale 撤销不再使用的节点与未到期密钥。

## 客户端登记与 SSH 授权

该功能要求专用 Headscale 实例和数据库策略模式；首次启用前必须设置上表中的初始拒绝策略指纹。管理端会核对当前策略是否为初始拒绝策略或其此前写入的版本，遇到外部策略变更会停止同步。不要与其他策略写入方同时管理同一实例，Headscale 的策略接口不提供跨系统的原子比较并交换。

用户在右上角账号菜单打开“我的客户端”，复制控制服务器地址，在客户端设置后发起登录。sing-box 设置 control_url 和持久化 state_directory，省略 auth_key。回到“我的客户端”，填写客户端名称，粘贴注册链接或 Auth ID 后提交申请。平台自动关联当前账号，用户可撤回待审批申请。

平台管理员在“平台设置 → 组网管理 → 客户端管理”核实申请人和设备后批准或驳回。批准时后端通过 Headscale 0.29.8 的 auth/register 注册，按返回的节点和机器公钥绑定账号。已绑定客户端继续有效。设备及端口权限在“访问授权”中单独分配。仅使用网页版无需申请客户端入网。

网关 TCP 22 仍要求账号对该网关具备 SSH 权限。其他本机 TCP 端口需要账号具备相应范围的「网关其他 TCP 端口直连」权限，并由平台管理员逐客户端、网关和端口授权。请仅授权预期服务正在使用的端口，客户端仍需完成目标服务要求的认证。

权限、范围或节点状态变化后，后台每 20 秒重新计算策略，也在授权操作后立即尝试同步。页面上的同步状态是控制面写入与读取确认，不代表每个客户端已经收到策略；同步失败时旧策略可能继续有效，应排查并重试。入站租约在连接或策略验证失效后最多保留约 90 秒；断电或 tailscaled 独立故障期间的行为需要在目标设备上验证。Headscale 客户端撤销会撤掉管理端策略授权，当前不自动删除 Headscale 节点或保证终止所有已建立会话。

## 学校内网 4via6

为网关设置允许的私有 IPv4 网段。管理端为每个网关分配独立站点编号，网关发布带站点编号的 4via6 前缀，管理端只自动审批与配置匹配的前缀。相同 IPv4 在不同网关下对应不同的 IPv6 地址。扫描不会修改路由。

客户端需有组网 IPv6 地址并接收子网路由。在组网页面为客户端授权具体设备的 Web、SSH 或自定义 TCP 或 UDP 端口，使用页面显示的 [IPv6]:原端口。设备 IP、所属网关或服务变化时应重新核对授权。首次上线需要等待网关发布、Headscale 审批和客户端接收路由。

普通客户端的 TCP 和 UDP 必须分别授权。可为已登记设备选择有效期，到期自动重算策略。控制面或网络故障可能导致客户端延迟收到撤权。Ping 由 Tailscale 处理，已开放端口的目标可能同时响应 Ping。网关仅向直接相连的私有 IPv4 设备转发 TCP / UDP。扫描不增加授权。网关本机服务仍使用本机组网地址。

升级前备份 PostgreSQL。迁移 046 将有效旧授权迁至设备真实端口并删除映射表，旧书签需要更新。047 增加 UDP 和有效期。先确认管理端、网关和客户端支持组网 IPv6，等待路由发布、审批和接收。

## 远程升级顺序

新版两端均已移除旧 WebSocket 数据转发。仍依赖旧通道的现场先使用过渡版本完成组网配置，核实管理端和客户端均能访问后再换新版。未完成入网时请保留现场或独立 SSH 入口。临时 IP 会话只复用同网关、同服务类型、同地址和端口的已授权设备映射。

## 浏览器通过组网访问

管理端运行环境须能绑定自己的 Tailscale IPv4 和 IPv6 地址。容器需要与该节点共享网络命名空间，单纯配置环境变量无法建立路由。管理端节点须由平台独占。将其登记到专用账号，设置 HEADSCALE_BROWSER_NODE_ID 为节点数字 ID，开启受管策略及用户态网关。更改环境变量后重建管理端容器或重启服务。

### 可选 Docker 管理节点

使用已有专用管理节点时跳过此步骤。Linux Docker 主机需提供 /dev/net/tun。准备好独立 Headscale 及上述环境变量，在管理端目录执行以下命令。离线环境需事先导入对应镜像。

~~~sh
docker compose -f docker-compose.yml -f docker-compose.tailnet.yml up -d
docker compose -f docker-compose.yml -f docker-compose.tailnet.yml logs management-node
~~~

首次用专用平台管理员账号在“我的客户端”提交日志中的登录链接，在“客户端管理”批准后将节点数字 ID 填入 HEADSCALE_BROWSER_NODE_ID。重跑同一条 up 命令。后续维护要使用同一组 Compose 文件，保留 management-state。不要将专用节点配给个人。

- 已绑定的组网网关自动提供 TCP 80（大屏设置和桌面）和 22（SSH 和 SFTP）。
- 启用 4via6 后，专用管理节点自动获得已绑定网关允许网段的 TCP 访问权限。网页临时访问可直接指定范围内未登记的 IP 和端口，仍需通过业务权限检查。
- 专用节点需由平台独占。普通客户端只按已授权设备和端口放行。撤销专用节点登记会停止其授权。

### 组网概览的连接状态

管理端仅查询本机 LocalAPI 的 status。容器以非特权用户运行，挂载套接字所在目录时须确保管理端无法读取 tailscaled 的状态密钥。网关名称按当前控制服务和节点 ID 关联平台网关，修改设备名称后刷新即可更新。

首选中继取自节点通告的区域，和业务流量的实际路径分开展示。连接状态以管理端视角为准，只有活跃连接才判断直连、DERP 中继或节点中继。空闲不代表离线。未配置套接字、节点不在管理端可见范围内或没有实时数据时显示横线。
