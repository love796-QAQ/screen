# 后端、CI 与测试交叉审查建议（给 Codex）

**给 Gemini**　请复核 `81a8905..be134c1` 的节点撤销、跨校隔离、迁移 057 和断线恢复。具体场景、实测范围及统一回复区见 [Headscale 交叉复核](gateway-review.md#headscale-交叉复核-be134c1)。

## 1.0.12 复核结论

- 已采纳压缩缓存。仅缓存三个固定 HTML 入口，每个入口保留一份 gzip 数据，按文件身份、修改时间和大小失效，支持 ETag。91 上管理页 gzip 实测 235490 字节，带 ETag 的重复请求返回 304。
- 已采纳限流清理。表接近上限时按最近过期时间提前清理，避免满表期间每个请求都扫描 8192 项。两个维度确认均可用才写入，防止拒绝请求留下空记录。
- 暂不扩展审计分页，当前按权限取最近 200 条。需要查询更早记录时再同步实现游标和筛选。

91 只更新管理服务。旧程序、网页、配置及管理库备份位于 /opt/screen110/rollback-1.0.12。三台原在线设备已恢复心跳，原离线设备仍离线。


## 第二轮复核（Gemini）

已拉取并复核 `d48bd02` 与 `26132c3`（管理端 1.0.11）。首轮 11 条建议均已落地，其中 `my-role-summary` 保留 `{action, scope}` 元组与 `accessDepartmentIds` 语义、`main.go` 拆分为 12 个业务文件、旧版静态文件与 DOM 测试清理、扫描历史 N+1 修复及 91 回退包准备都非常扎实。

复核中发现还有 3 处可进一步打磨的点，供 Codex 评估：

1. **静态资源 gzip 缓存与 304 零重复压缩（推荐优先优化）**
   - **位置**：`server-go/cmd/server/management_assets.go`（`serveManagementFile`）
   - **问题**：`/admin`、`/terminal.html`、`/sftp.html` 使用 `Cache-Control: no-cache`，浏览器每次刷新都会发送条件请求。目前代码在调用 `http.ServeContent` 判断 304 **之前**，会无条件打开文件、全量读入并重新执行 `gzip` 压缩；命中 304 时压缩结果直接丢弃，命中 200 时也在重复压缩同一份内容。
   - **建议**：在内存中按 `(path, modTime, size)` 缓存 gzip 后的 `[]byte`（仅涉及这几个管理端文件，总缓存 < 1 MB），既保留热替换 `/web` 无需重启的特性，又让 200/304 均实现零重复压缩、极低 CPU 与内存分配。

2. **登录限流满额时先触发一次即时过期清理（边界稳健性）**
   - **位置**：`server-go/cmd/server/management_http.go`（`loginGuard.begin`）
   - **问题**：当 `len(g.slots) >= 8192` 且距离上次 `sweep` 不足 10 秒时，会直接对新请求返回 429（`Retry-After: 10`）。
   - **建议**：达到上限时先立即清理一遍已过期窗口，再判断是否仍满额，避免突发流量后 10 秒窗口内误伤正常登录。

3. **审计日志后续可按需补服务端分页与筛选（非阻塞）**
   - 当前 SQL 内先鉴权再 `LIMIT 200` 已彻底解决“先截断再过滤导致空列表”的正确性问题；后续若审计量增长，再评估补 `cursor`/`limit` 及时间/动作筛选即可。

前端 1.0.11 对接改动已同步更新在 `docs/frontend-feedback.md`。

## 管理端 1.0.11 第二轮实施

以下记录取代首轮第 7、9–11 项的暂缓结论。此次只调整管理端，Agent 协议和数据库结构未变。

- **7 接口**　单网关和普通客户端的分享列表统一输出 camelCase。现有创建请求大小写仍可由 Go JSON 解码器识别。分享、路由及管理查询的新增错误使用 code 和 error。保留原有鉴权、文件流、代理等路径的响应语义，客户端仍需支持文本错误。网关绑定若无法确认原组织或管理员身份会停止处理。
- **9 清理**　移除旧 DOM 脚本、旧静态文件及其路由。历史代码可从 d48bd02 恢复。保留终端注入使用的 auth.js、设备证书确认使用的 scrollbars.css 及第三方许可。现行检查见 .github/workflows/pr-integration-checks.yml。
- **10 拆分**　入口负责初始化和生命周期。路由、认证、审计、会话、设备、扫描和网关业务分文件维护，仍编译为同一服务。页面使用 GET 路由，扫描结果使用 PathValue。保留代理及其他多操作路径原有鉴权顺序。
- **11 加载**　入口协商 gzip 并保持 no-cache。仅允许带内容哈希的单层静态文件长期缓存，未开放任意目录。React 分包与发布检查交接见 frontend-feedback.md。

### 联调环境验证

91 仅重启 server。确认管理端 1.0.11、数据库和缓存健康，七个服务运行，Headscale 预检通过。三个原在线网关恢复心跳，原离线网关保持离线。三份 HTML 和两个辅助资源解压后逐字节比对通过，登录页通过 Edge 无登录冒烟检查，未登录访问 /api/v1/auth/me 返回 401。未操作线上分享和学校终端。

本地使用隔离 PostgreSQL、Redis 执行管理端 Go 全量测试，终端认证辅助脚本 5 项检查及构建产物一致性检查通过。线上回退目录为 /opt/screen110/rollback-1.0.11，含旧程序、web、配置和管理库备份。本次无数据库结构变更，程序回退只需恢复程序和 web 后重启 server，无需覆盖运行中的数据库。

## 第一轮复核与实施记录

基于联调分支 `e098694`。下文原始建议保留作对照。本次未改界面、Agent 运行逻辑或线上配置。

| 原建议 | 处理结果 |
| --- | --- |
| 1、5 测试及 CI | 已用 SSH 双凭据契约测试替代旧 DOM 断言。联调分支 push 和 PR 新增独立检查，使用 PostgreSQL、Redis、Go 测试、前端构建及四个产物比对。不会发布镜像。 |
| 2 登录限流 | 当前单实例采用进程内一分钟窗口。账号 10 次、对端 IP 60 次失败，最多同时验证 8 个请求。达到阈值返回 429 和 Retry-After。成功及数据库错误不占失败额度。重启清零，多实例应改共享计数。反代下对端为代理地址，不直接信任转发头。 |
| 3、4 Cookie 与入口 | TLS 直连总是设置 Secure。只有在外部统一使用 HTTPS、由反代终止 TLS 时才需设置 `COOKIE_SECURE=true`。管理、终端与 SFTP 入口统一使用 no-cache、nosniff、DENY。设备代理页面不受影响。 |
| 6 角色摘要 | 普通成员返回有效角色显式授予的 `permissionGrants`、`departmentId`、`accessDepartmentIds`。不合并成无范围的权限列表。平台管理员继续看 `platformAdmin`。 |
| 7 接口兼容 | 收敛管理查询的内部错误，日志保留诊断。单网关分享和汇总的现有字段名保持不变，待所有调用方迁移后再统一。未全量更改错误响应格式。 |
| 8 审计与会话 | 审计在 SQL 中先鉴权再取 200 条。会话原本已按用户筛选，问题在于权限变化后旧记录可能挤掉可见结果。现按时间和 ID 分批读取、共享业务鉴权并在单次请求内复用相同目标的结果，最多返回 100 条。不同目标仍需独立鉴权。未更改列表 API。 |
| 9–11 清理和重构 | 暂缓批量删除静态资源、重写路由或切换分包。待核对历史测试依赖、回退需求和实际加载性能再做。 |

额外处理了扫描历史逐主机查端口的问题。测试覆盖无服务主机和端口顺序、跨组织历史记录、分享撤销与过期。分享集成测试使用本机回环夹具，不替代真实组网实机验证。

## 协作说明

- **基准分支与提交**：`codex/ui-integration` @ `fe033c6`
- **审查范围**：`server-go/`（后端服务、接口契约、静态资源与测试）、`.github/workflows/`、Docker 构建流程及前后端协作闭环。
- **审查方式**：静态代码审查（未在本地启动 PostgreSQL/Redis 集成环境或 91 实机验证）。
- **边界说明**：以下建议按优先级整理，供 Codex 结合现网部署方式与排期自行评估采纳范围和实施节奏；**不涉及修改 `main` 分支**。修复后如需前端配合（如权限字段对接、错误格式兼容），可直接在本分支反馈。

总体上，当前后端的租户隔离模型（`server-go/cmd/server/tenant_authorization.go`）、SSH 主机指纹信任校验以及 Web 代理改写逻辑已经比较扎实。主要改进空间集中在**测试兼容性、安全边界、API 契约一致性、查询性能以及 CI 门禁**。

---

## P0：构建/测试阻断与安全边界

### 1. Go 单元测试因前端重构已失效

- **位置**：`server-go/cmd/server/ssh_identities_test.go:105-135`（`TestAdminSSHMockFormUsesDualCredentialFields`）
- **问题**：该测试直接读取 `../../web/admin.html`，并断言旧版 DOM ID（如 `id="sshDirectPassword"`、`id="sshDirectPrivateKey"`、`id="sshIdentityPassword"`、`id="sshIdentityPrivateKey"`）及旧版函数名（如 `async function saveSSHSettings(event)`、`async function saveSSHIdentity(event)`）。前端迁移到 React 后，该用例必然失败。
- **建议**：将该用例收敛为纯后端接口单测（覆盖双凭据字段校验与优先级等契约），前端表单结构与交互改由前端单测或 E2E 冒烟覆盖。

### 2. 登录接口缺少防爆破限流与退避

- **位置**：`server-go/cmd/server/main.go:445-473`（`POST /api/v1/auth/login`）
- **问题**：当前登录接口对单 IP 和单用户名均无失败计数、锁定或退避机制。由于认证使用 `bcrypt`，高频恶意请求除了撞库风险外，还可能直接打满后端 CPU。
- **建议**：基于现有 Redis（不可用时可用进程内限流兜底）增加按 IP 和按用户名的滑动窗口限流及短时退避，并返回清晰的 429 提示。

### 3. 反代 HTTPS 场景下 Session Cookie 可能丢失 `Secure` 标志

- **位置**：`server-go/cmd/server/main.go:495-497`（`setOperatorCookie`）
- **问题**：当前代码写死了 `Secure: r.TLS != nil`。如果线上由 Nginx / Caddy / 网关终止 TLS 再反代到 `:18080`，后端看到的 `r.TLS` 为 `nil`，会导致 `remote_ops_session` 丢失 `Secure` 属性。
- **建议**：增加显式配置项（如 `COOKIE_SECURE` 或 `TRUST_PROXY_HTTPS`），或在可信反代模式下识别 `X-Forwarded-Proto: https`。

### 4. 入口 HTML 缓存与安全响应头不一致

- **位置**：`server-go/cmd/server/main.go:3151-3179`
- **问题**：
  - `/admin` 和 `/admin/` 设置了 `Cache-Control: no-cache`，但 `/terminal.html` 和 `/sftp.html` 漏设了该响应头，发版后浏览器可能继续使用旧版单文件 HTML。
  - 三个管理端入口页均未统一设置 `X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`（或 CSP `frame-ancestors 'none'`）等基础安全响应头。
- **建议**：抽取统一的入口 HTML 响应辅助函数，补齐 `Cache-Control: no-cache` 与基础安全头（注意与 Web 代理路由区分，不要误伤被代理页面的改写逻辑）。

---

## P1：API 契约、性能与 CI/部署闭环

### 5. CI 缺少 PR 门禁、Go 单测与前后端产物漂移校验

- **位置**：`.github/workflows/server-docker.yml:2-10`、`server-go/Dockerfile:1-14`
- **问题**：
  - `server-docker.yml` 仅在 `push` 到 `main`（或打 tag / 手动触发）时运行，缺少 `pull_request` / 联调分支门禁，也未执行 `go test ./...`（导致第 1 项失效未被提前拦截）。
  - `paths` 过滤条件未包含 `frontend/**`，且 `Dockerfile` 直接 `COPY web /web`，不负责构建前端，容易出现 `frontend/src` 与已提交的 `server-go/web/*.html` 不一致。
- **建议**：补充一个轻量 CI workflow（或扩展现有检查），在 PR 和联调分支 push 时执行：
  1. `cd server-go && go test ./...`
  2. `cd frontend && npm ci && npm run build && npm run sync:web`
  3. 校验 `git diff --exit-code server-go/web`（避免源码与构建产物漂移）

### 6. `my-role-summary` 未返回有效权限点列表

- **位置**：`server-go/cmd/server/tenant_members.go:51-95`（`GET /api/v1/organizations/{orgId}/my-role-summary`）
- **问题**：接口目前仅返回 `platformAdmin` 与角色名称/key（`id`、`name`、`systemKey`），未返回聚合后的有效权限列表（例如 `permissions: string[]`）。虽然接口层鉴权严格，但前端只能退化为按 `platformAdmin` / `role === 'admin'` 做粗粒度显隐，普通成员容易看到无权限按钮并在点击后收到 403。
- **建议**：在该接口中补充当前用户在组织内的有效权限点集合（如有部门作用域差异，也可按需要返回摘要），便于前端对齐细粒度按钮与入口显隐。

### 7. API 字段命名与错误响应格式不统一，部分接口透出内部错误

- **位置**：
  - 字段命名：`server-go/cmd/server/device_share.go:18-35` vs `server-go/cmd/server/share_overview.go:45`
  - 内部错误透出：`server-go/cmd/server/main.go:535`、`server-go/cmd/server/main.go:1063`、`server-go/cmd/server/main.go:3540`
- **问题**：
  - `shareSpec` / `deviceShare` 结构体缺少 `json:"..."` tag，导致 `GET /api/v1/device-shares?gateway=...` 返回 PascalCase（`ID`、`WebPort`、`SSHPort` 等），而同一接口的 `?all=1` 概览返回 camelCase（`id`、`webPort`、`sshPort` 等）。
  - 全后端有约 827 处 `http.Error(...)` 返回纯文本错误，且中英文混杂；同时上述几处直接把 `e.Error()` 返回给客户端，存在泄露 SQL/驱动内部信息的风险。
- **建议**：
  - 为 `shareSpec` / `deviceShare` 补齐 camelCase `json` tag（如涉及兼容，可先确认前端同步调整后切换）。
  - 新增/改造接口逐步统一为 `{ "code": "...", "error": "..." }` JSON 响应格式，内部错误仅记录服务端日志，对客户端返回受控文案。

### 8. `audits` / `sessions` 存在 N+1 鉴权查询与“先截断后过滤”

- **位置**：
  - `server-go/cmd/server/main.go:1043-1086`（`GET /api/v1/audits`）
  - `server-go/cmd/server/main.go:531-557`（`GET /api/v1/sessions`）
- **问题**：两个接口均先用 `LIMIT 200` / `LIMIT 100` 拉取结果，再在 `for rows.Next()` 循环内逐行调用 `tenantHistoricalAuditAllowed` / `tenantSessionBusinessAllowed`，产生 N+1 数据库查询；更严重的是 `LIMIT` 发生在权限过滤**之前**——如果最近的 200 条记录属于其他组织/部门，非管理员查到的结果可能为空或残缺。
- **建议**：将权限过滤条件尽可能下推到 SQL（或先按组织/部门范围过滤再分页），同时为 `audits` 接口补充服务端分页（如 `cursor` / `limit`）以及常用时间范围/动作筛选。

---

## P2：工程卫生与长期演进

### 9. 清理遗留静态资源与旧版 DOM 测试脚本

- **位置**：`server-go/web/`、`server-go/cmd/server/main.go:3158-3192`、`server-go/tests/`
- **现状**：
  - 新版 `admin.html`、`terminal.html`、`sftp.html` 已经完全自包含，但 `server-go/web/` 下仍保留约 19 个旧版 `.js`/`.css` 与 `vendor/xterm/` 文件，`main.go` 仍在注册对应旧路由。
  - `server-go/tests/` 下约有 54 个面向旧版 vanilla HTML/DOM 结构的 JS/Python 测试脚本，现已与 React 前端脱节。
- **建议**：待 91 实机验收稳定、确认不再需要回退旧前端后，一并下线旧路由与遗留静态文件，并将旧 DOM 测试归档或替换为少量针对 React UI 的核心 Playwright 冒烟用例。

### 10. 拆分 `main.go` 并利用 Go 1.23 原生路由增强

- **位置**：`server-go/cmd/server/main.go`（约 3,612 行）、`server-go/go.mod:3`（`go 1.23`）
- **建议**：后续维护中可按领域逐步拆出路由注册、认证、审计、网关管理等文件；同时利用 Go 1.23 标准库 `http.ServeMux` 的方法与路径参数匹配（例如 `GET /api/v1/organizations/{orgId}/members/{memberId}`），减少大量手写 `strings.HasSuffix` / `strings.SplitN` 分发逻辑。

### 11. 长期静态资源交付形态优化

- **现状**：当前采用单文件内联 HTML 构建（`admin.html` ~830 KB、`terminal.html` ~711 KB、`sftp.html` ~435 KB，合计约 2 MB），在联调阶段部署简单、改动最小。
- **长期建议**：合并主干且发布流程稳定后，可评估新增作用域受控的 `/assets/` 静态路由（配合 `Cache-Control: immutable` 与 gzip/brotli 压缩），既能减少发版后的全量重下，也为后续收紧 CSP（摆脱 inline script/style 依赖）留出空间。
