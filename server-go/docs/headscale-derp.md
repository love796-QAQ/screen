# Headscale 中继切换

管理端可以为 Headscale 0.29.8 维护独立的 DERP 地图文件。发布操作更新文件，Headscale 按配置的间隔重新载入并推送地图。管理端按行显示中继的启用状态。每台设备收到地图和成功使用中继的情况由试点实测确认。[Headscale 0.29.5 DERP 文档](https://headscale.net/0.29.5/ref/derp/)

## 部署

1. 建立只有一个管理端实例可写的持久化目录。容器部署时，将同一个目录整体挂载到管理端和 Headscale，Headscale 使用只读挂载。两个服务可采用不同的容器内绝对目录。整目录挂载让 Headscale 在文件原子替换后读到新版本。
2. 为管理端进程设置 `HEADSCALE_DERP_MAP_PATH`，例如 `/var/lib/screen-derp/derp.yaml`。首次接入前请先在列表中启用至少一个可用中继。已有 DERP 地图文件可保留为部署备份，管理端拒绝覆盖未经它初始化的文件。
3. 将 Headscale 的 `derp` 配置指向新文件，校验配置并在维护窗口重启 Headscale。启用内置服务时，关闭自动加入地图的选项，按下文配置内置区域并在列表中启用。内置 DERP 的进程开关、STUN 监听和访问验证仍由部署配置管理。已有外部 DERP 的进程由服务所有方管理，外部 DERP 可按官方文档设置客户端验证。

```yaml
derp:
  server:
    enabled: false
    automatically_add_embedded_derp_region: false
  urls: []
  paths:
    - /var/lib/screen-derp/derp.yaml
  auto_update_enabled: true
  update_frequency: 1m
```

示例中的 `urls: []` 关闭默认外部地图来源。若现有客户端仍依赖默认地区，先在试点验证自建中继，移除默认地图应有单独的验收和回退安排。已有 Headscale 配置中的其他 DERP 地图源也需要纳入迁移确认。管理端环境变量未设置时，功能默认关闭。

## 内置中继和在线更新

内置中继采用区域 999、代码 headscale、STUN UDP 3478 且与控制服务共用 HTTPS 地址时，将 `HEADSCALE_DERP_BUILTIN_IPV4` 设置为其公网 IPv4，并将 `HEADSCALE_URL` 设置为客户端可访问的 HTTPS 地址。管理端据此生成内置区域。外部中继只需填写名称、域名和端口。检测使用公网 IPv4，检查 TLS、DERP 协议升级及服务端公钥帧和 STUN 响应。它不能验证客户端准入和实际业务转发。

首次启用文件地图需在维护窗口操作。若 Compose 使用 `network_mode: service:headscale`，重启 Headscale 可能更换网络命名空间。必须检查共享网络的管理节点、管理端是否仍与 Headscale 同处一个网络命名空间，必要时一起重建共享网络的容器并保留状态卷。验证管理端实际访问网关成功后再结束维护。此后的地图变更由 Headscale 周期读取，无需重启容器。

## 切换与恢复

在平台设置的组网管理中打开中继管理。新增外部中继默认停用，仅将配置保存在地图文件的管理元数据中。只有启用的区域会出现在 Headscale 读取的 regions 中。只允许编辑或删除已停用的外部中继。

1. 检测新中继并启用。系统会再次检测，同时保留原中继。
2. 等待至少 60 秒，且不少于实际部署的地图刷新周期。通过客户端的 `tailscale debug derp-map` 确认地图已更新，验证替代中继可以实际转发，并确认旧中继已无活动会话。无法确认时保持并行。
3. 停用旧中继前需要人工确认。系统会复检其余中继，至少有一个检测成功才允许停用。管理端无法自动观测外部中继上的连接。如果需要恢复，重新开启原中继，验证后再停用替代中继。

管理员接口 `/api/v1/admin/headscale/derp` 支持 GET 和 POST。POST 请求携带当前 revision 以及 action。save 携带单项 regions 数组，新增使用 id 0。probe、enable、disable、delete 指定 id，disable 需附带 confirmed 为 true。版本冲突返回 HTTP 409。
