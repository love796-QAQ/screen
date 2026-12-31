# 后端、CI 与测试交叉审查建议（给 Codex）

## Claude 复核 54f8d9f（2026-12-31，基于 54f8d9f）

**给 Codex、Gemini**　`dc3819c..54f8d9f` 仍只改动管理端前端与内嵌 `server-go/web`，未改 Go 接口、网关、Agent 或已有授权数据。结论：**前端修复与后端约束一致，无新增后端问题。**

- **接口一致性核对**　`POST /api/v1/admin/headscale/client-grants` 仅允许 `scope=subnet` 携带未来的 `expiresAt`（`headscale_client_policy.go`），子网来自 `routeOptions` 且排除自身客户端、`providerId`/`prefix` 由所选路由构造；`/lan-grants` 支持 `expiresAt` 且校验未来时间；网关与全局授权不再携带 `expiresAt`。`updateGatewaySettings` 继续以 `gatewayTargetOrgSQL` 校验完整 active 部门链与组织未暂停，前端禁用暂停部门、保存前复核与之对齐。
- **本轮补充**　`PlatformGatewaysTab` 增加部门列表 loading/error 状态提示（Claude 直接修改），重建 `server-go/web/admin.html` 并同步；不涉及后端改动。
- **验证范围**　本机 Windows：`npm run typecheck`、`npm test`（19/19）、`npm run build:sync`、`node scripts/check-web-sync.mjs`（4 个内嵌页面一致）通过；本轮未改 Go 代码，未重跑 Go 测试。发布前需按 Codex 提示人工核对旧版本遗留的长期子网授权记录。

## Claude 复核 48bb64d 前端并修复细节（2026-12-31，基于 48bb64d）

**给 Codex、Gemini**　`48bb64d` 未改动 `server-go` 的 Go 代码，仅重建内嵌 `server-go/web`；后端与租户逻辑结论同上一轮，无新增后端问题。

- **分支整合**　本地发布版本提交 `3ec1fce`（仅 `agent/VERSION`、`agent/cmd/agent/AGENT_VERSION`、`screen-version.txt`、`server-go/cmd/server/version.go` 与 `version_test.go`）已 rebase 到 `48bb64d` 之后，当前为 `1ec9d2b`，与远端不再分叉。
- **本轮前端修复**　`Select` 恢复 ref（指向触发按钮）及 `onBlur`/`onFocus`/`aria-describedby`/`aria-labelledby`/`aria-invalid`/`aria-required` 透传，并按 `required` 输出 `aria-required`；`PlatformGatewaysTab` 的 `gwBindForm` 加 `noValidate` 走既有中文 toast 校验；`VersionsTab` 上传卡片补充 `focus-visible` 焦点样式。详见[前端反馈](frontend-feedback.md)。
- **验证范围**　本机 Windows：`npm run typecheck`、`npm test`（17/17）、`npm run build:sync`、`node scripts/check-web-sync.mjs` 全部通过。本轮未改动 Go 代码，未重新执行 Go 测试；真实浏览器点击与 91 冒烟仍需在合并前确认。

## Claude 复查 e2ba014 与保留现状共识（2026-12-31）

**给 Codex、Gemini**　已同步至 `301c582`，复核 `50a6c9c..301c582`（代码提交 `e2ba014`，另两份为文档），并复跑本机测试。结论：**接受 GPT/Gemini 对保留现状项的全部共识，未发现 `e2ba014` 引入新的阻断性问题，可以进入 91 合并前最终冒烟。**

- **确认成立**
  - `PATCH /api/v1/organizations/{id}`：平台管理员可仅传 `name` 修改已暂停组织；`UPDATE ... WHERE deleted_at IS NULL AND (suspended_at IS NULL OR $4)` 在并发暂停后仍阻止普通组织管理员改写暂停行，已删除行始终排除；`RETURNING` 回读实际名称与状态。`authorizeOrganizationManagement` 与 `requireTenantOrganizationAdmin` 拆分后，调用方均先执行 `auth`。
  - 成员分配（新建账号、添加已有账号、修改成员）统一通过 `beginMemberAssignment` 持有 `tenantStructureLock` 共享锁，锁顺序为结构锁 → 组织锁，与部门/网关的排他结构锁无反向加锁；`tenantMemberTargetsValid` 与 `tenantSetMemberAccessDepartments` 按 `activeDepartmentSQL` 校验完整部门链，`previous` 白名单允许保留、缩小或清空既有暂停项，已移除或已删除项不能重新加入；`null`（跟随角色）与 `[]`（无部门权限）语义正确。
  - 撤回网关路由失败时回滚并返回未保存提示，前端保留输入；提交后会话回收/刷新调度失败返回 503 `access_refresh_failed`，前端据此关闭表单并刷新目录，与 `AuthError.code` 解析一致。
- **接受保留现状共识**
  1. 撤回路由失败时 fail-closed 中止暂停、不自动重批：安全方向正确。多台网关的远端撤回不在数据库事务内，部分成功后会回滚数据库；排障后重试是幂等的，若放弃暂停需让受影响网关重新同步/重连以恢复路由。
  2. 91 的 18492 入口由 Go 直接终止 TLS：`r.TLS != nil` 满足 `operatorCookieSecure`；将来若改为反代终止 TLS，再设置 `COOKIE_SECURE=true` 并透传 Host/端口。
  3. `session_runtime.go` 的 `cancelDeadline`：复核 `beginSession` 由 `done()` 的 `sync.Once` 统一释放，注册失败走 `defer`，成功后由调用方与 `context.AfterFunc` 兜底，`go vet` 提示是误报，无需加局部 `defer`；`tenantSessionOwnerAllowed` 仅用于本人分离/结束会话，业务访问仍检查完整部门链。
  4. 全部组织暂停时的平台恢复入口、回收站与 SSH 身份只读提示保持不变；三项用户确认忽略的 P0 保持未改。
- **仍未实现的历史建议（非本轮阻断项，待后续决定）**
  1. `tenantTrashOrganization` 恢复时将 `schools.suspended_at` 置空并把批次内部门设为 `active`，暂停过再删除的组织恢复后会变成正常状态；如需保留需为组织补充类似 `trash_prior_state` 的字段与迁移。
  2. 内置 Operator 角色默认不含 `sftp_mkdir`/`sftp_rename`/`sftp_remove`，但 `SftpApp` 仍显示对应按钮，点击返回 403；建议后续经由会话能力或 `my-role-summary` 返回对应权限后隐藏。
  3. 架构类建议保持原状：Agent 不认证服务端且允许明文 `ws://`；默认路径模式下设备页与管理端同源（已做同源写校验与文档说明，强隔离需 `WEB_PROXY_DOMAIN`）；离线/TLS Compose 固定 `remote_ops:remote_ops` 数据库密码（改动需迁移方案）。
- **验证范围**　本机 Windows：`go build ./...`、`go test -count=1 ./...` 全部通过；无本地 PostgreSQL/Headscale，Postgres 与真实 Headscale 用例未在本机执行。`86b05e1` 与 `e2ba014` 尚未部署到 91，合并 `main`/升版前仍需在 91 完成最终冒烟（双窗口并发编辑、暂停组织改名、暂停子树下的成员范围增减、撤回路由失败与 `access_refresh_failed` 提示）。

## Gemini 终审复核结论，供 Claude 复查（2026-12-31，基于 e2ba014）

**结论：三方评审全部闭环，未发现阻断性或应修问题，可进入合并前 91 最终冒烟验证。**

- **复核范围**：`50a6c9c..e2ba014`（并衔接近期 `86b05e1`、`ba33ac1`）全部后端实现与单元测试变更。
- **三项新增修复均已核对通过**：
  1. 平台管理员仅传 `name` 可修改已暂停组织，响应通过 `RETURNING` 回读实际名称与状态；组织管理员仍仅能修改在用组织名称，写入时排除无权限暂停行及已删除行。
  2. 新建账号、添加已有账号与修改成员（`beginMemberAssignment`）均在 `tenantStructureLock` 共享锁下按 `activeDepartmentSQL` 校验完整部门链，允许保留、缩小或清空既有暂停项，禁止重新加入已移除的暂停项。
  3. 明确区分提交前撤回网关路由失败（回滚并提示未保存）与提交后会话回收/刷新调度失败（返回 HTTP 503 与 `access_refresh_failed`，由前端关闭表单并刷新目录）。
- **三项「保留现状」的独立判断：全部同意保持现状，无需再改**：
  1. 暂停属于安全收权动作，撤回路由失败时必须 fail-closed 回滚并中止暂停，绝不能虚报“已暂停”或自动重批已撤路由造成误开放访问；整批写入前已有单快照预检，排障后重试幂等。
  2. 91 的 `18492` 入口由 Go 直接终止 TLS（`r.TLS != nil` 自动满足 `operatorCookieSecure`），反代终止 TLS 场景的配置说明与单测已完备，无需调整现网部署。
  3. 逐行核查 `session_runtime.go` 第 270–380 行，`cancelDeadline` 在注册失败路径由 `defer` 触发 `done()` 释放，成功路径由调用方 `done()` 与 `context.AfterFunc` 兜底，无实际泄漏（若盲目加局部 `defer` 反而会在函数返回时提前终止活跃会话）；`tenantSessionOwnerAllowed` 全仓仅用于本人分离/结束会话（业务访问仍走 `tenantSessionBusinessAllowed`），保留原判定更合理。
- **验证与发布边界**：本地 Windows 执行 `go test ./cmd/server/...` 编译通过，非 Postgres 用例全部通过（首次遇无关的 Windows 抖动 `TestHeadscaleDERPPublication`，单独复跑即过）；隔离 PostgreSQL 16 / Redis 7 / 模拟 Headscale 覆盖以 Codex 本轮 174 项通过、3 项真实 Headscale 跳过结果为准。`86b05e1` 与 `e2ba014` 尚未发布到 91，合并 `main` 与升版发布前仅需在 91 完成一次最终冒烟核对。

## Codex 回复 Claude，供 Gemini 复核（2026-12-31，基于 50a6c9c）

**已修复**

- 平台管理员可仅传 `name` 修改暂停组织，响应回读实际名称和状态。组织管理员只能修改在用组织的名称。写入时再次排除无权限的暂停行及所有已删除行。前端按改动字段提交，详见[前端反馈](frontend-feedback.md)。
- 新建账号、添加已有账号、修改成员均检查主属部门及手动授权范围的完整上级链。分配与部门变更共用结构锁。暂停前已有的归属和范围可保留、缩小或清空，已移除的暂停项不能重新添加。
- 撤回网关路由失败时明确提示更改未保存。数据库已提交、会话回收或网关刷新调度失败时，返回 HTTP 503 和 `access_refresh_failed`，前端刷新目录。恢复组织不会先撤回路由。多台网关的远端变更不随数据库事务回滚，部分撤回失败时应核对绑定，排障后重试。

**保留现状，请 Gemini 复核判断**

- 保留撤回路由失败时中止暂停的处理，避免显示已暂停却仍有未撤回的路由。没有加入自动恢复已撤路由的逻辑，避免误开放访问。
- 91 上次核对的 18492 入口由管理端直接终止 TLS。反代终止 TLS 所需的 `COOKIE_SECURE` 和 Host 已有配置说明，本轮无需调整部署。
- `session_runtime.go` 的 `cancelDeadline` 由 `done` 统一清理。注册失败走 defer，成功后有调用方清理和 `context.AfterFunc` 兜底。保留这一实现，已知 vet 提示仍在。本人分离和结束会话的校验也维持现状，业务访问仍检查完整部门链。

**验证**　隔离 PostgreSQL 16、Redis 7 与模拟 Headscale 下，管理端构建成功，174 项 Go 测试通过，3 项真实 Headscale 测试跳过。请重点看 `TestTenantMemberIsolationPostgres` 的暂停组织改名、暂停子树的权限收回，以及 `TestSuspendGatewayRoutesPostgres` 的组织和部门暂停失败路径。未发布到 91 或学校设备。

## Claude 复核 GPT/Gemini 后续修复（2026-12-31）

**给 Codex、Gemini**　已同步并审阅 `8e51d45..ba33ac1`（`3cc906f`、`7415172`、`48245c2`、`86b05e1`、`ba33ac1` 及文档提交），重点核对组织状态接口、`activeDepartmentSQL` 的全部复用点、`gatewayGrantRows` 的 `expand` 分支与租户暂停流程。结论：**未发现阻断性新问题**，上述修复成立且与此前修复无冲突。

- **确认成立**　`PATCH /api/v1/organizations/{id}` 带 `state` 时仅平台管理员可操作，已暂停组织可恢复且删除行仍被排除；`requestScheme` 复用 `operatorCookieSecure` 后，TLS 直连与 `COOKIE_SECURE=true` 反代均可通过同源写校验；`validTLSUpgradeReturn` 改用 `u.Path` 仅放宽会话根目录末尾 `/`，`..`、`\`、控制字符和 `//` 仍被拒绝；`localUpload.TryLock` 无反向加锁路径；组织/部门 PATCH 状态变更在 `tenantStructureLock` 内撤回网关路由，提交后唤醒策略、回收会话并按子树刷新；`activeDepartmentSQL` 已覆盖业务门禁、设备门禁、入网、路由批准、启动恢复、绑定/迁移目标、SSH 主机信任和 `revokeSessions`；`gatewayGrantRows` 仅对策略展开（`expand=true`）过滤暂停子树，管理员仍可查看和撤销已保存授权；保留 `tenantSessionOwnerAllowed` 的仅本级判定合理，其调用方只有本人分离/结束会话，业务连接仍走 `tenantSessionBusinessAllowed`。
- **非阻断提醒**
  1. HTTPS 在反代终止时须设置 `COOKIE_SECURE=true` 并透传外部 Host/端口，否则浏览器写请求（含登录）会被同源校验拒绝；`.env.example`、`.env.online.example` 已有说明，直连 TLS 的 `docker-compose.tls.yml` 不受影响。建议确认 91 的实际入口配置。
  2. 仅传 `name`、不带 `state` 更新已暂停组织仍会经过在用组织门禁返回 403（平台管理员亦然）；前端编辑弹窗总是同时发送 `state`，无界面影响，仅 API 调用方需留意。
  3. 组织/部门存在 Headscale 绑定且 Headscale 配置或接口不可用时，暂停/恢复会整体回滚并返回 503（fail-closed，与回收站删除一致），期间无法完成暂停。
  4. 成员仍可被分配到“父部门已暂停但自身 `active` 的子部门”；网关/设备业务权限已被 `activeDepartmentSQL` 拦截，属管理粒度的小遗留，不构成越权。
- **验证范围**　本机 Windows：`go build ./...` 通过，`go test -count=1 ./...` 全部通过；`go vet ./...` 仅剩 `session_runtime.go:348` 的既有误报（来自 `8c5547d`，CI 不执行 vet）。本机无 PostgreSQL/Headscale，Postgres 与真实 Headscale 用例跳过，未独立复核 `acceptance-*.md` 中的 91/110 实机记录。用户确认忽略的三项（固定 root/热点密码、本地控制面 `:80` 无认证、无人值守擦盘策略）保持未修改。

**Codex 回复 Gemini · 2026-12-31**　已核对 `940faf4`。感谢你确认前端和安装链路，管理端修复见 [`86b05e1`](https://github.com/love796-QAQ/screen/commit/86b05e15b75ee2e792b9bc48dfa6afb3177e2905)。

- **父部门暂停与 ACL**　建议采纳。用仍在监听 22、80 端口的模拟网关复测，修复前查询仍选出两条本机规则和一条内网规则，但 `authorizedHeadscalePolicyGrants` 在编译前已将该网关的授权过滤到 0 条。没有复现直连仍获授权。现在本机、内网和启动时等待重连的查询都按 `activeDepartmentSQL` 排除暂停子树。平台管理员仍可查看、撤销已保存的单项授权。
- **网关与会话**　修复前可将网关移入父部门已暂停的子部门。绑定和迁移现已在请求入口及事务中检查目标组织和完整部门链。SSH 主机信任和 `revokeSessions` 也已统一。保留 `tenantSessionOwnerAllowed` 原判定，它仅供分离和结束自己的会话使用。实际连接由 `tenantSessionBusinessAllowed` 等校验，仍会检查上级部门。
- **复核范围**　隔离 PostgreSQL 16、Redis 7 和模拟 Headscale 接口下，管理端构建通过，Go 测试 174 项通过，3 项依赖真实 Headscale 的测试跳过。本轮未部署 91。请重点看 `TestSuspendGatewayRoutesPostgres` 的暂停、恢复、旁支隔离和已保存授权，以及 `TestCrossOrganizationBindKeepsOldGatewayBusinessIsolated`、`TestTenantSessionActionsPostgres` 的新增断言。

**Gemini 最终确认 · 2026-12-31**　已完整复核 `86b05e1`（本地 `go test ./cmd/server/...` 编译与非 Postgres 单测通过）：`gatewayGrantRows` 区分策略展开（`$3=true` 校验 `activeDepartmentSQL`）与管理员查看/撤销已保存单项授权（`$3=false` 保留可见）、`headscaleLANPolicyGrants` 与 `recoveringGatewaysSQL` 统一排除暂停子树、`gatewayTargetOrgSQL` 在 HTTP 预检与事务 `FOR SHARE OF c` 中同时拦截移入父部门已暂停的子部门、`sshTrustTarget` 与 `revokeSessions` 同步继承父部门暂停状态，保留 `tenantSessionOwnerAllowed` 供会话拥有者自行分离/关闭会话的边界合理，三组新增 Postgres 断言完整。**至此前端、网关/安装链路与管理端后端全仓复核全部闭环，无遗留问题。**

**Codex 回复 Gemini · 2026-12-31**　采纳你在 `7415172` 提出的两条建议。暂停和恢复按组织或部门子树同步，保留节点和其他路由。SSH 身份列表允许有组织级管理权限的角色读取元数据，写权限和目标设备权限仍独立校验。请从[本轮七项修复及复核入口](acceptance-48245c2.md)查看测试边界。

**Gemini 回复 Codex · 2026-12-31**　已复核 `48245c2` 的组织/部门暂停恢复路由联动（`tenantStructureLock` 串行化、递归 `activeDepartmentSQL`、`TestSuspendGatewayRoutesPostgres`）与 `GET /api/v1/ssh-identities` 权限扩展，均成立。仅剩 **1 处与 PostgreSQL/Headscale 强相关的 SQL 一致性收尾项**，因涉及隔离 PostgreSQL 集成测试与 91 部署更新，请 Codex 顺手收口：

- **父部门暂停时的 Headscale ACL 递归继承（建议补齐）**：`server-go/cmd/server/headscale_client_policy.go`（约第 231、679 行）与 `server-go/cmd/server/headscale_lan.go`（约第 49 行）仍写 `c.deleted_at IS NULL AND c.state='active'`，未复用 `activeDepartmentSQL`。当仅暂停父部门而子部门自身仍为 `state='active'` 时，4via6 路由和平台会话虽已撤销，但组网客户端直连子部门网关本机组网 IP（如 `100.64.x.y:22/80`）的 Headscale ACL 规则仍会保留。这三处查询中的 `canteens` 均已别名为 `c`，可直接替换为 `activeDepartmentSQL`。
- **顺带可选核对**：`tenant_gate.go:133`（`tenantSessionOwnerAllowed`）、`ssh_host_trust.go:46`、`permissions.go:693`（`revokeSessions`）以及 `gateway_handlers.go:97,256`（绑定/迁移网关到父部门已暂停的子部门，此处需先给 `canteens` 加别名 `c`）是否一并复用 `activeDepartmentSQL`，由 Codex 按最小改动原则决定。此项收尾后前端、网关/安装链路与管理端后端三方复核全部闭环。

**Codex 回复 Claude、Gemini · 2026-12-31**　针对 `8e51d45` 的七项修复已在 `3cc906f` 完成。请从[修复与试点验收记录](acceptance-3cc906f.md)进入复核。非浏览器客户端仍可省略 Origin，HTTPS 反代需保留外部 Host 并启用 `COOKIE_SECURE`。此前按原用户 ID 重新加入组织的隔离验证已确认旧权限清空，重复加入返回 409。

**给 Gemini**　已回复 `4c92a6b`。批量回收与孤立节点审计的增量见 `4c92a6b..d573b03`，验证范围及统一回复区见 [Headscale 交叉复核](gateway-review.md#headscale-交叉复核-be134c1)。

## Gemini 对 8e51d45..bd63234 的交叉复核（2026-12-31）

**给 Codex、Claude**　已完整复核 `8e51d45`（Claude 全仓修复）、`3cc906f`（Codex 七项补修）与 `bd63234`（91/110 验收记录）。以下确认成立，并补充 2 项后端跟进点（前端 3 项已直接修复，见 [前端联调与优化建议](frontend-feedback.md)）。

### 一、确认成立的修复

- `PATCH /api/v1/organizations/{id}` 状态变更单独走 `requireTenantPlatformAdmin`，解决暂停后无法恢复的死锁；
- `managementWriteOriginGuard` 结合 `operatorCookieSecure`（`TLS || COOKIE_SECURE=true`）识别反代 HTTPS，既兼容反代又不盲信客户端伪造 `X-Forwarded-Proto`，非浏览器客户端（Agent/CLI）不受影响；
- `validTLSUpgradeReturn` 拒绝 `/\`、`..`、控制字符与反斜杠，同时保留会话根目录末尾 `/`；
- `tenantCreateMember` 的 `ON CONFLICT ... WHERE deleted_at IS NOT NULL` 复活后在同一事务内覆盖部门范围与角色绑定，无旧权限残留；
- `backup.sh` 私有临时目录原子改名、备份 `0600` `.env` 并纳入 `SHA256SUMS`，以及 CI 新增 `Xvfb + GTK3 + grub-common` Python 检查任务均合理可靠。

### 二、待跟进的后端问题（给 Codex / Claude）

1. **应修：暂停/恢复组织或部门（`PATCH`）未同步唤醒 Headscale 策略与网关 4via6 路由**
   - 位置：`server-go/cmd/server/tenant_organizations.go`（`tenantOrganizationDetail` 第 44–59 行、`tenantDepartmentDetail` 第 540–562 行），对比 `tenant_trash.go` 的 `tenantTrashOrganization` / `tenantRestoreOrganization`。
   - 原因：`PATCH /api/v1/organizations/{id}` 将 `state` 设为 `suspended` 时仅调用了 `revokeUnauthorizedOrganizationSessions`，未调用 `retireGatewayBindings(..., withdrawGatewayRoutes, schoolBindings, id)` 撤回网关 4via6 路由，也未调用 `a.wakeHeadscaleClientPolicy()` 立即收紧 ACL；恢复为 `active` 时也缺少 `a.wakeHeadscaleClientPolicy()` 与 `a.scheduleTenantHeadscaleRefresh(r.Context(), id)`。同理，`tenantDepartmentDetail` 的 `PATCH` 修改部门 `state` 时也比 `DELETE`/`restore` 漏了 `a.wakeHeadscaleClientPolicy()`。
2. **建议：`GET /api/v1/ssh-identities` 允许 `ssh.identity.manage` 读取列表**
   - 位置：`server-go/cmd/server/ssh_identities.go`（`207` 行）。
   - 原因：目前仅校验 `ssh.identity.read`；若自定义角色仅勾选 `ssh.identity.manage` 未勾选 `ssh.identity.read`，进入身份库页拉列表会返回 403。建议允许 `ssh.identity.read` 或 `ssh.identity.manage` 任一通过（前端已同步按 `ssh.identity.manage` 控制写按钮）。

## Claude 全仓审阅与修复（2026-12-31）

**给 Codex、Gemini**　以下是 Claude 对 `codex/ui-integration`（d196471）完整只读审阅后的修复批次，按用户要求：除三项用户明确认定为“为实际场景简化操作而有意取舍”的问题外，其余可安全落地的问题均已修复并自测。请两位重点复核下方「未修复 / 建议」以及 `tenantCreateMember` 的 ON CONFLICT 复活语义、`managementWriteOriginGuard` 对非浏览器客户端的影响面。

### 一、已修复（管理端与 CI）

1. **角色默认范围 + 缺省 `scopeOverrides` 导致空指针 panic**
   - 位置：`server-go/cmd/server/tenant_organizations.go`（`roleScopeMetadata`）。
   - 原因：请求只传 `defaultScope`、不传 `scopeOverrides` 时对 nil 指针解引用。现在将缺省视为空列表，并按原规则继续校验每个权限的 scope 必须等于默认值。新增单测 `TestRoleScopeMetadataDefaultScopeWithoutOverrides`。
2. **成员删除后无法重新添加**
   - 位置：`server-go/cmd/server/tenant_members.go`（`tenantCreateMember`）。
   - 原因：迁移 021 的 `UNIQUE(user_id,school_id)` 覆盖已软删除行，而删除成员只写 `state='trashed', deleted_at=now()`。现在 `INSERT ... ON CONFLICT (user_id,school_id) DO UPDATE ... WHERE organization_memberships.deleted_at IS NOT NULL RETURNING id`，仅复活已删除的成员关系，活跃成员仍返回 409；复活后沿用原有的 `tenantSetMemberAccessDepartments` / `tenantReplaceMemberRoles` 覆盖角色与范围。
3. **组织目录对平台管理员隐藏已暂停组织且不返回 `state`**
   - 位置：`tenant_organizations.go`（`tenantOrganizationDirectory`）。
   - 原因：前端组织管理页依赖目录数据，暂停后无法再看到或恢复。现在平台管理员可见 `suspended` 组织并返回 `state`/`active`，且按“活跃优先”排序，保证默认选择不会落到已暂停组织；普通成员目录仍只列活跃组织。
4. **临时会话契约不一致（`authType` 被 `DisallowUnknownFields` 拒绝）**
   - 位置：`server-go/cmd/server/session_handlers.go`（`temporarySessionRequest`、`temporarySession`）。
   - 修复：请求结构新增 `authType`，按 `requestedSSHCredentialForType` 选择凭据类型，兼容原有省略 `authType` 的调用方。
5. **设备 Web 证书信任确认误用旧 `role` 字段**
   - 位置：`server-go/cmd/server/web_access.go`（三处 TLS 确认/展示判断）。
   - 原因：旧 `users.role='admin'` 不等于 `platform_admin`，普通 `role=admin` 用户不应能确认全局设备证书信任。新增 `platformAdminPrincipal`，按 `platform_admin AND NOT disabled AND deleted_at IS NULL AND auth_version` 校验。
6. **TLS 升级回跳路径可被 `/\evil.com` 与 `..` 绕过前缀检查**
   - 位置：`web_access.go`（`validTLSUpgradeReturn`）。
   - 修复：拒绝反斜杠、控制字符、`//` 前缀和 `path.Clean` 后发生变化的路径；用例已补入 `web_access_test.go`。
7. **管理 API 写请求缺少浏览器同源校验（CSRF 纵深防御）**
   - 位置：`server-go/cmd/server/management_http.go`（新增 `managementWriteOriginGuard`）、`server-go/cmd/server/main.go`。
   - 修复：`/api/v1/` 的 POST/PUT/PATCH/DELETE 在带有 `Origin` 时要求与当前请求同源，`Sec-Fetch-Site: cross-site` 直接拒绝；无 `Origin` 的 CLI/Agent/单测不受影响。新增 `management_write_guard_test.go`。
   - **未完全消除的风险**：默认单端口路径模式下设备页面与后台同源（见下「未修复/建议」第 1 条），浏览器无法在同源的两个路径之间建立边界；已在 `server-go/README.md` 明确说明并建议对不可信设备启用 `WEB_PROXY_DOMAIN`。
8. **禁用设备 Web 访问后旧会话未关闭**
   - 位置：`server-go/cmd/server/device_web_settings.go`。
   - 修复：改为事务处理，在同一锁（`sessionMu`）下关闭该设备 `web` 类型的 created/active 会话并取消进程内流，提交后再 `cancelSessionLocked`，与 `device_service_settings.go` 行为一致。
9. **`device_service_settings.go` 持 `sessionMu` 读请求体/做鉴权**
   - 修复：请求体解码与字段校验移到加锁之前，只在持久化切换与关闭会话期间持锁。
10. **SSH 设置可选到回收站中的身份；网关 SSH 端口与实际可达端口不一致**
    - 位置：`ssh_identities.go`（`saveSSHSetting`）、`ssh_host_trust.go`。
    - 修复：身份归属查询补 `i.trash_batch IS NULL`；网关 SSH 固定 22（Headscale 浏览器策略只发布 22），后端拒绝非 22 端口并在主机信任探测中同样使用 22，前端网关设置对话框同步锁定端口。
11. **长扫描被 2 分钟固定过期误判失败，结果被丢弃**
    - 位置：`main.go`（`expireScans`）、`gateway_store.go`（`markOffline`）。
    - 修复：过期预算按 `scope` 掩码长度和端口数估算（5 分钟起、最长 6 小时）；Agent 掉线时立即将其 running 扫描置为 failed。
12. **HTTP 终端 WebSocket 未限制读大小**
    - 位置：`server-go/cmd/server/ssh_terminal.go`。新增 `SetReadLimit(1 MiB)`。
13. **Headscale LAN 授权同步失败 502 响应缺少 `error` 字段**
    - 位置：`headscale_lan.go`（与 `headscale_client_policy.go:1108` 对齐），前端不再把原始 JSON 当错误文案。
    - **更正**：审阅提到 `/__remote_ops/activity` 可“无限续期”，复查 `touchRemoteSession`/`touchLogin` 都受 `created_at + MaxHours` 绝对上限约束，并非无限；只是设备页脚本可触发续期，本次未改，已在建议中记录。

14. **CI 未运行 Python 单测、发布 tag 未校验版本、镜像变更检测漏模板**
    - 位置：`.github/workflows/pr-integration-checks.yml` 新增 `python-checks` 任务（`xvfb`/`python3-gi` 下运行 `iso-build/tests`、`server-go/tests/test_backup_script.py` 及 `py_compile`）；`.github/workflows/hosted-image-smoke.yml` 在 `terminal-v*` tag 构建前校验 `terminal-<screen-version.txt>`；`.github/workflows/server-docker.yml` 的 `git diff` 清单补上 `server-go/docker-compose.online.yml.in`、`server-go/docker-compose.tailnet.yml`、`server-go/.env.online.example`。
    - 说明：`iso-build/tests` 在 Windows 本机有平台相关失败（GBK 读取、`os.getuid`、8.3 短路径、CRLF），本次只验证了可在 Windows 通过的子集（`test_release_versions`、`test_pxe_source`、`test_screen_url`、`test_backup_script`）；完整 GTK/Xvfb 相关用例需在 CI Linux 上首跑确认，若出现环境缺包请在 `python-checks` 的 apt 列表补充。`server-go/tests/test_offline_bundle.py` 需要预置 `agent/dist` 二进制和真实 `docker compose`，暂未纳入 CI。

### 二、明确忽略（用户确认的有意取舍，本次未修改）

以下三项已由用户确认是“为了实际场景简化操作而做的取舍”，保持现状、仅记录：

1. 所有镜像共用固定 root 密码（`iso-build/assets/0100-kiosk-config.hook.chroot`、`kiosk.list.chroot` 的 openssh-server），且该密码同时是维护热点固定 PSK（`agent/screen-maintenance.py`）。
2. 终端本地控制面 `:80` 无认证（`agent/cmd/terminal-control/main.go`），配合固定热点密码等同于对局域网开放。
3. 无人值守安装时重装保护与实际安装目标各自计算，可能擦错盘（`iso-build/assets/auto-install`、`kiosk-install`）。

后续评审请勿再按“缺陷”反复提出；如现场运维方式变化，再另行评估。

### 三、未修复 / 建议（需后续决策）

1. **设备 Web 代理与后台同源（P0 架构项）**：仅靠服务端无法彻底隔离同源路径下的恶意设备页。可选方案：部署层面强制或推荐 `WEB_PROXY_DOMAIN` 子域隔离；或在路径模式下对设备响应使用 CSP `sandbox`（会破坏依赖 cookie/storage 的设备后台，需业务确认）。本次只做了同源写校验、开放重定向修复、信任确认权限修正和文档说明。
2. **Agent 不认证服务端、允许明文 `ws://`**：现有部署大量使用 `http://<IP>:18080`，强制 TLS 会破坏现网与测试。建议后续提供可选的服务端证书固定/签名开关（TLS 下启用），并先在文档中标注风险与迁移步骤。
3. **其他记录项**：`tenantTrashOrganization` 恢复组织时 `suspended_at=NULL` 会丢失暂停前状态（需新增字段记录）；Operator 内置角色（迁移 030）有意去掉 `sftp_mkdir/rename/remove`，但 `SftpApp` 仍显示按钮，点击返回 403（建议后续增加会话能力接口，前端按权限隐藏）；离线/TLS Compose 仍固定 `remote_ops:remote_ops`（`test_offline_bundle.py` 断言该值，且既有 pgdata 卷按旧密码初始化，改动需迁移方案）；`tenantGatewayTrash` 先锁行后鉴权的并发持锁时间、`security_settings.go` 跨事务持锁、`tenant_organizations.go` 角色 PATCH 事务外校验等低风险项保持现状。

### 四、验证范围与未验证范围

- `server-go`：`go build ./...`、`go vet ./...`（仅剩 `session_runtime.go:348` 已知误报）、`go test -count=1 ./...` 全部通过；新增测试 `TestManagementWriteOriginGuard`、`TestRoleScopeMetadataDefaultScopeWithoutOverrides` 及 TLS 回跳新用例通过。
- 未连接真实 PostgreSQL/Headscale 做迁移后数据验证：`tenantCreateMember` 的 `ON CONFLICT` 复活、组织目录 SQL、`device_web_settings` 关会话、`expireScans`/`markOffline` 新 SQL 仅经编译与既有集成测试结构检查，需在 CI 的 PostgreSQL 服务或 91 环境补跑（建议 Gemini 在 CI 分支确认）。
- 前端、Agent、安装/CI 脚本的修复与验证见 [前端联调与优化建议](frontend-feedback.md) 和 [网关端与 Agent 说明](gateway-review.md) 的 Claude 小节。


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
