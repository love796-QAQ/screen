# canteen-agent

运行在食堂 Linux 终端上的无图形 Gateway Agent。安装时自动生成 Gateway ID 和 ED25519 身份；现场只需配置 Server 地址，其余绑定、允许网段、设备和任务由中心平台下发。

目标服务：`/usr/local/bin/canteen-agent`、`/etc/canteen-agent/config.json`、`canteen-agent.service`。

配置文件只需要填写 Server 地址；Gateway ID 和 ED25519 私钥会在首次启动时生成并持久化。默认身份文件为 `/var/lib/canteen-agent/agent.key`，也可由 `gateway.identity_file` 指定。服务端绑定后通过 ACK 下发允许网段，Agent 才会接受 OPEN 并执行 TCP 字节流转发。扫描使用 ARP 邻居信息、ICMP Echo 和受限 TCP 服务探测；ICMP 被设备或网络策略拦截时会自动降级为 TCP 发现，不会中断扫描。

连接认证顺序为 `REGISTER -> CHALLENGE -> PROOF -> ACK`。Server 为每次连接生成一次性随机 Challenge，Agent 使用本机 ED25519 私钥签名；验签成功后 Server 才把连接登记为在线。已登记 Gateway ID 的公钥会被锁定，另一把私钥不能覆盖或冒用它。WebSocket 保留心跳、扫描、诊断和组网控制。远程数据经 Tailscale 传输。远程升级前请先阅读[切换说明](../server-go/docs/headscale.md)。

在已安装 Go 1.27.4 或更高版本的构建机执行 `sh agent/build.sh`，生成 Linux amd64 单文件程序。构建使用 Tailscale v1.106.6 的依赖；离线构建时须事先准备 Go 工具链及模块缓存。终端运行 Agent 不需要 Go、Python 或 Docker。

安装可执行 `sudo sh agent/install-agent.sh`。地址为空时服务保持运行、等待配置；在大屏网络设置中输入 `IP:端口` 或 HTTP(S) 地址并保存即可连接。也可执行 `sudo sh agent/install-agent.sh 192.168.1.218:18080`（写入 JSON 配置时使用 Debian 自带的 Python 3），或通过 `CANTEEN_SERVER_URL` 提供地址。升级会保留机器身份与已有配置，并保留上一份二进制为 `canteen-agent.previous`。

ISO 和 PXE 构建均调用 `stage-image.sh`，只带入程序、空地址模板与 systemd 服务。Live 安装环境不启动 Agent，目标系统第一次启动才生成独立身份。打包目录若已有身份、运行状态或真实地址，构建会失败，不能将已配对机器直接复制为通用镜像。

连接状态以服务端 ACK 为准。断线、服务停止或进程重新启动会清除连接和绑定标记；GTK 窗口也会将超过心跳期限的旧标记判为未连接。

## Headscale 真机协议集成测试

在一次性 Linux 或 WSL 环境中以 root 运行。环境需要 Go、iproute2、OpenSSL、Python 3、可用的 `/dev/net/tun`，以及创建网络命名空间的权限。准备 Headscale 0.29.8 或更高版本的 Linux 可执行文件及同版本上游 `config-example.yaml`，并在一个目录内放置 `tailscale` 和 `tailscaled`。用户态网关混合版本测试已覆盖客户端 1.102.3 和 1.106.6。管理端模式还需要 PostgreSQL 17 的 `initdb`、`postgres`、`pg_isready`、`psql`，以及 `runuser` 和系统用户 `nobody`。

```sh
export HEADSCALE_BIN=/absolute/path/to/headscale
export HEADSCALE_EXAMPLE_CONFIG=/absolute/path/to/config-example.yaml
export TAILSCALE_BIN_DIR=/absolute/path/to/tailscale-directory
export POSTGRES_BIN_DIR=/absolute/path/to/postgresql/bin
export SING_BOX_BIN=/absolute/path/to/sing-box

sh agent/tests/headscale_lan_realtailnet.sh --management-tsnet
sh agent/tests/headscale_lan_realtailnet.sh --management-tsnet-sing-box
SING_BOX_SYSTEM_INTERFACE=true sh agent/tests/headscale_lan_realtailnet.sh --management-tsnet-sing-box
```

脚本在临时环境验证用户态网关本机 TCP 和权限撤销。内网 4via6 的配置和访问方式见 [Headscale 部署说明](../server-go/docs/headscale.md)。

两个 `sing-box` 模式要求带 `with_tailscale` 构建标签的 sing-box，默认经本地 HTTP CONNECT 代理访问；设置 `SING_BOX_SYSTEM_INTERFACE=true` 则改用测试网络命名空间内的虚拟网卡和显式路由，让普通 TCP 程序直接访问。测试使用管理端真实接口批准客户端原生登录请求，并通过数据库夹具配置授权；不覆盖浏览器界面操作。

每次执行都使用随机命名的网络命名空间和独立的临时文件。脚本退出时终止这些命名空间内的进程并删除命名空间，保留启动时打印的日志目录以便排查。
