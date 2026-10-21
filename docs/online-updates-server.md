# 管理端终端应用升级

管理员在“平台设置 / 版本管理”上传已签名 tar.gz，再手动发布。发布按 amd64/arm64 分别保存当前版本，不会触发安装。网关卡片“检查更新”通过已有受鉴权终端隧道启动检查并显示状态；只有绑定且在线、检查确认 available 和 availableVersion 后才启用“远程升级”。执行须再次确认，终端 start 会再次验证目标版本和可用性。

## API

- GET /api/v1/admin/terminal-updates：管理员包列表。
- POST /api/v1/admin/terminal-updates：原始 tar.gz 请求体，压缩及展开均最多 256 MiB；验签、验证路径/哈希/mode 后原子存储。
- POST /api/v1/admin/terminal-updates/{packageSha256}/publish：重新验签后原子切换发布指针，记录审计。
- GET /api/v1/terminal-updates/latest?arch=amd64&version=1.0.0：公开只读，无发布或客户端版本不低于发布版本返回 HTTP 200 {available:false}，不包含 manifestJSON。返回 manifestJSON（原始 manifest bytes 的 base64）、signature（base64）、packageUrl（同源绝对路径）、packageSize、packageSha256，以及供管理列表显示的 manifest。
- GET /api/v1/terminal-updates/packages/{sha256}.tar.gz：公开只读内容寻址包；已知地址的已上传包也可下载。包不可包含秘密。
- /api/v1/terminal-config/{gatewayId}/api/v1/terminal/updates：GET 状态；POST /check 和 /start 使用 terminal.manage 权限。复用租户部门绑定有效性检查和在线 agent 隧道，不给公开下载接口任何执行权限。

## 包格式与配置

仅 regular 文件：manifest.json（签名原始字节）、signature.ed25519（base64 文本）、payload/{manifest.files.path}。manifest 字段 version、arch、minVersion、notes、requiresReboot、files[{path,sha256,mode}]。version 严格 major.minor.patch；minVersion 可空。mode 420/493。仅允许与 agent/internal/updates/protocol.go 相同的应用文件清单；不允许系统配置、unit、密钥、升级引擎或 helper。

TERMINAL_UPDATE_STORAGE_DIR 默认 /data/terminal-updates，Docker 显式使用 /updates，Compose 持久化到 terminalupdates 卷。镜像预建目录归非 root UID 65532。生产自定义挂载需保证该 UID 可写。

TERMINAL_UPDATE_PUBLIC_KEY 可覆盖 base64 Ed25519 公钥；默认与 agent/update-public-key 一致。非法配置会拒绝上传及发布，不接受 unsigned 包。私钥不存管理端、不入镜像。

验证：新增签名包成功、篡改 payload 拒绝、无绑定公开查询、只读方法限制及终端路径权限测试。未部署、未发布真实包、未触发设备安装。

升级包与网关采用同一限制：压缩和展开均最多 256 MiB，单文件最多 128 MiB，清单最多 100 个文件。必须使用更高的应用版本号发布，不能用同版本替换实现更新。

版本管理支持版本/说明搜索、架构与发布状态筛选、签名校验和包详情。POST /api/v1/admin/terminal-updates/{id}/withdraw 撤回当前架构发布；DELETE /api/v1/admin/terminal-updates/{id} 删除未发布包。已发布包必须先撤回，操作均需要平台管理员权限并记录审计。网关管理中的应用更新区域单独展示版本与状态，发布不会自动安装。
