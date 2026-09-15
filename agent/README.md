# canteen-agent

运行在食堂 Linux 终端上的无图形 Gateway Agent。安装时自动生成 Gateway ID 和 ED25519 身份；现场只需配置 Server 地址，其余绑定、允许网段、设备和任务由中心平台下发。

目标服务：`/usr/local/bin/canteen-agent`、`/etc/canteen-agent/config.json`、`canteen-agent.service`。

配置文件只需要填写 Server 地址；Gateway ID 和 ED25519 私钥会在首次启动时生成并持久化。默认身份文件为 `/var/lib/canteen-agent/agent.key`，也可由 `gateway.identity_file` 指定。服务端绑定后通过 ACK 下发允许网段，Agent 才会接受 OPEN 并执行 TCP 字节流转发。扫描使用 ARP 邻居信息、ICMP Echo 和受限 TCP 服务探测；ICMP 被设备或网络策略拦截时会自动降级为 TCP 发现，不会中断扫描。

连接认证顺序为 `REGISTER -> CHALLENGE -> PROOF -> ACK`。Server 为每次连接生成一次性随机 Challenge，Agent 使用本机 ED25519 私钥签名；验签成功后 Server 才把连接登记为在线。已登记 Gateway ID 的公钥会被锁定，另一把私钥不能覆盖或冒用它。控制帧还包括 `HEARTBEAT`、`OPEN`、`OPEN_OK`、`OPEN_ERROR`、`DATA`、`CLOSE`、`PING` 和 `PONG`。

在已安装 Go 的构建机执行 `sh agent/build.sh`，生成 Linux amd64 单文件程序。终端运行 Agent 不需要 Go、Python 或 Docker。

安装可执行 `sudo sh agent/install-agent.sh`。地址为空时服务保持运行、等待配置；在大屏网络设置中输入 `IP:端口` 或 HTTP(S) 地址并保存即可连接。也可执行 `sudo sh agent/install-agent.sh 192.168.1.218:18080`（写入 JSON 配置时使用 Debian 自带的 Python 3），或通过 `CANTEEN_SERVER_URL` 提供地址。升级会保留机器身份与已有配置，并保留上一份二进制为 `canteen-agent.previous`。

ISO 和 PXE 构建均调用 `stage-image.sh`，只带入程序、空地址模板与 systemd 服务。Live 安装环境不启动 Agent，目标系统第一次启动才生成独立身份。打包目录若已有身份、运行状态或真实地址，构建会失败，不能将已配对机器直接复制为通用镜像。

连接状态以服务端 ACK 为准。断线、服务停止或进程重新启动会清除连接和绑定标记；GTK 窗口也会将超过心跳期限的旧标记判为未连接。
