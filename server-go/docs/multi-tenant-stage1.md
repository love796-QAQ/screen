# 多组织与部门树：阶段 1 基线

状态：设计和隔离测试基线；**不得**作为生产升级或数据操作说明执行。

## 当前本地交付与上线边界

本地实现已覆盖迁移 `021`--`027`，但不表示已经生产上线。上线前必须先完成数据库备份，并对目标库只读执行 `scripts/tenant-preflight.sql`：它列出没有有效 membership 的旧 operator、其旧 grant 与候选组织/部门、未归属 SSH identity 和多组织账号。预检不自动映射、更不自动扩权，所有结果均需人工审核。

回退应整体恢复迁移前数据库备份和上一版服务二进制；不要在运行中的库上手动删除 tenant 表。当前服务与完成 `021`--`027` 后的 schema 兼容，包含 action/scope 门禁、部门批次回收、物理网关 presence，以及对已失权活动会话的即时取消。

## 已定兼容原则

1. `schools` 保留主键和历史名称，作为组织的兼容载体；旧 API 在迁移期继续返回 `schoolId`。
2. `canteens` 保留主键，后续追加 `parent_id`、状态、软删除时间与排序；树只能在同一组织内移动，拒绝环。
3. `users` 保持全局账号；用 `organization_memberships` 表达一个账号在多个组织、多个部门和多个角色中的成员关系。
4. 旧 `admin` 映射为 platform admin。旧 operator 的四类显式资源授权不能自动变为组织级、部门树级或角色级授权。
5. 权限计算必须按一条角色授权的 `(action, scope)` 同时成立后求并集。禁止把某角色的 action 与另一角色的 scope 交叉组合。
6. SSH identity、直接 SSH 凭据、会话和审计查询都必须有组织约束；未绑定 gateway 没有运维权限。共享 SSH identity 的跨组织语义尚未批准，迁移不得自动共享。

## 分阶段清单

### 1. 仅基础与隔离测试（本阶段）

- 固化本文档、生产前 preflight 与独立 PG 测试 DSN 护栏。
- 不增加自动执行 migration，不改变路由、授权结果、注册心跳或生产数据。

### 2. 追加式 schema 与历史映射

- 仅新增表/可空列/索引：成员关系、角色及角色 action-scope、部门树/状态/回收站、组织归属和绑定 generation。
- 先创建旧角色映射和旧 operator 的精确资源快照，再提供只读比对报告；无比对通过不得启用新授权器。
- 所有迁移须幂等、逐版本记录，禁止重写已有审计的组织归属。

### 3. 双读授权器与资源隔离

- 新授权器先以 shadow mode 对比旧授权器；任何新允许而旧拒绝的结果均为失败。
- 对 gateway/device/session/audit/identity/direct credential 的每个读取和写入增加组织过滤。
- registry 身份与组织绑定 generation 分离：heartbeat 只能更新已验证的物理 registry；解绑后不恢复旧运维数据；重新绑定需显式选择组织和部门。

### 4. API/UI 与回收站

- 组织/部门、账号、角色、SSH、回收站五个管理页签；单组织自动进入，多组织选择器写入路由状态。
- 部门 CRUD、同组织树移动、暂停和 30 天软删除；恢复不得夺回已经重新绑定到其他组织的 gateway。
- platform admin 可跨组织；org admin 只能本组织并保护最后一个有效 org admin；普通成员只按角色 action-scope 操作。

### 5. 切换与清理

- 逐组织启用新授权；观察期内保留旧 grant 表和只读对照。
- 仅在全量对照、隔离 PG、API/UI、回滚演练全部通过后再移除旧路径。

## 生产前检查、备份与回滚

1. 先停止自动发布，记录应用镜像 digest、`schema_migrations`、行计数和授权矩阵快照。
2. 做可恢复 PostgreSQL 逻辑备份并在独立实例完成 restore 校验；密钥仍由现有安全渠道保管，不输出到日志或备份清单。
3. 在只读 preflight 中拒绝：跨组织 grant、孤儿 gateway/device、共享 identity 未决、部门环、最后 org admin 缺失、活动 session 指向错误组织。
4. migration 框架按单事务记录版本，已提交 migration 不应通过删除 SQL 回滚。回滚顺序是暂停新开关、回退应用镜像、使用前述备份恢复；追加式列/表在观察期内保留。

## 隔离 PostgreSQL 测试契约

- 仅接受 `TEST_TENANT_DATABASE_URL`；为空时测试跳过；该值不得等于 `DATABASE_URL`。
- 测试库名称/主机须带独立标识，测试结束清理仅限创建的 schema 或显式测试库。
- 最小场景：两个组织、一个多组织账号、相同动作不同 scope、旧 operator 精确 grant、跨组织 gateway/device/session/audit/identity、部门移动/暂停/软删除/恢复、绑定 generation 变化。
- 每个跨组织 API 查询及写入必须断言 `0 rows / 404 / forbidden`，并测试 role-action-scope 配对不会发生交叉提权。

## 端点授权覆盖清单与切换门槛

在新授权器覆盖前，不能用旧 `admin`、旧四类 grant 或前端选择的组织作为租户旁路。新 API 仅允许在每一项都有组织过滤后注册；尚未迁移的端点在 tenant mode 必须返回 `503 tenant authorization pending`，而不是回退旧授权。

| 范围 | 当前端点/实现 | 切换要求 |
| --- | --- | --- |
| 组织/部门 | `/schools`、`/canteens` | membership + role action/scope，树祖先检查，删除/恢复状态过滤 |
| 身份与授权 | `/users`、`/users/{id}/permissions` | platform admin 或本组织 org admin；成员、角色与旧 grant 均有组织边界 |
| 网关/设备 | `/gateways`、`/devices`、scan、diagnostics | gateway 归属组织、部门 relation、assignment generation；未绑定一律拒绝运维 |
| 会话/代理/SFTP/终端 | `/sessions`、temporary/self SSH、web proxy | 创建、续期、关闭和流量授权均用 session 的组织快照，不从 URL 或客户端选择推断 |
| SSH 身份与设置 | `/ssh-identities`、gateway/device SSH settings | identity/direct credential 必须同组织；跨组织未知 ownership 返回冲突/拒绝 |
| 审计/操作历史 | `/audits`、canteen operations | 依据不可变组织快照筛选；软删资源仍可按原组织审计 |
| Agent registry | `/agent/connect`、register、heartbeat | 只按已验证公钥 registry 身份；heartbeat 不得重新绑定或解除删除状态，已认证 registry 可将已删未绑定记录重现为 pending |

实现审计还必须逐项覆盖：session create/close、gateway self SSH、temporary session、diagnostic、scan、固定设备创建与设备清单/详情；SSH/Web 设置和 identity CRUD；Web proxy 的所有 session access；session runtime 的 SFTP/Web 流、presence/activity；audit 与 scan results；Agent WS register/heartbeat/ACK。所有这些路径都先解析 `target → gateway/device/session → organization`，再运行同一 action-scope gate；列表同样过滤，长连接在权限变化后持续撤权。
