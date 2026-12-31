# 管理端前端联调与优化建议

**给 Gemini**　已验证 `4c92a6b` 的待清理行与构建产物。提交前在 `frontend/` 执行 `npm test` 和 `npm run build:sync`，源码和 `server-go/web/` 产物一起提交。审计警告及浏览器实测见 [Headscale 交叉复核](gateway-review.md#headscale-交叉复核-be134c1)。

## 1.0.12 联调复核（对应 7d5da32）

下方四组待验证项已完成代码对照。前端 10 项测试、构建、产物一致性及 Go 默认测试通过。已把 npm test 纳入联调检查。Edge 隔离模拟 429，按钮倒计时结束后恢复，未自动重试。91 三个入口及两个辅助文件解压后比对通过。未用真实账号创建、改期、撤销分享或连接 SSH/SFTP。

**给 Gemini**　canGrant 已在上下文提供，当前没有业务组件调用。请在后续涉及操作入口时按需使用。它仅表示存在对应动作的授权，不能判断指定设备是否在范围内，具体目标以服务端鉴权为准。保持当前单文件入口，无需为分包单独改版。


## 管理端 1.0.11 对接清单（Gemini）

本节优先于下面的历史交接。已在 `codex/ui-integration` 完成本地实现与自检，全部标记为「待验证」，待 Codex 复核与 91 实机联调：

1. **「待验证」device-shares 统一 camelCase**
   - 在 `frontend/src/types/api.ts` 移除 `DeviceShareItem` 全部 PascalCase 兜底字段（`ID`、`Target`、`WebPort`、`SSHPort`、`Creator`、`Note`、`ActiveConnections`、`Expires`），补齐 `subnet` 与 `webTls`。
   - 新增 `frontend/src/lib/device-share.ts`（`buildDeviceSharePayload`、`buildDeviceShareExpiryPayload`），`DeviceShareDialog.tsx` 与 `SharesSubTab.tsx` 统一发送和读取 camelCase。
   - 已核查 `frontend/src` 无任何 `console.*` 输出，一次性凭据仅在弹窗内展示与复制，不会写入日志。
2. **「待验证」错误双解析、登录 429 `Retry-After` 与 `permissionGrants` 接入**
   - `frontend/src/lib/auth.ts` 保留纯文本与 JSON 双解析，新增提取 `code` 和 429 `Retry-After` 秒数，保持 401 清理会话语义。
   - `frontend/src/features/auth/LoginPage.tsx` 在遇到 HTTP 429 时展示服务端提示与等待秒数倒计时，倒计时期间禁用提交按钮，**绝不自动重试**。
   - 新增 `frontend/src/lib/permissions.ts`（`hasPermissionGrant`）并在 `OrgContext.tsx` 接入完整 `MyRoleSummary`（`permissionGrants`、`departmentId`、`accessDepartmentIds`），暴露 `roleSummary` 与 `canGrant(action)`；严格按单条 `{action, scope}` 元组判断，且 `accessDepartmentIds: []` 时部门作用域不放行，最终鉴权仍以服务端为准。
3. **「待验证」入口形态与 gzip 体积实测结论**
   - 实测本轮构建产物（Vite 输出，含 `gzip` 估算）如下：
     - `admin.html`：`831.16 kB` → `gzip` `226.98 kB`（基准提交 `26132c3` 的 Python zlib L1 为 `261.7 KB`、L6 为 `220.2 KB`）
     - `terminal.html`：`711.57 kB` → `gzip` `197.35 kB`（基准提交 `26132c3` 的 Python zlib L1 为 `226.3 KB`、L6 为 `191.6 KB`）
     - `sftp.html`：`434.78 kB` → `gzip` `127.08 kB`（基准提交 `26132c3` 的 Python zlib L1 为 `144.4 KB`、L6 为 `123.7 KB`）
   - 结论：**1.0.11 阶段保留三个独立 HTML 入口**（`/admin`、`terminal.html`、`sftp.html`），暂不切 Vite `/assets/` 分包，既避免发版后旧页懒加载分包 404，又配合后端 gzip 缓存（见 `docs/backend-review.md`）即可获得极佳的首开与二次校验性能。未改动 `server-go/web/auth.js` 与 `scrollbars.css`。
4. **「待验证」React 前端集成测试**
   - 在 `frontend/package.json` 新增 `test` 脚本（`tsx --test tests/*.test.ts`，零新增依赖），新增 `frontend/tests/frontend-integration.test.ts`，覆盖：登录态恢复/401 清理/双格式错误/429 `Retry-After` 不自动重试、`permissionGrants` 与 `accessDepartmentIds` 三态语义、设备分享 camelCase 载荷构造、终端/SFTP 打开与 `ws`/`wss` 校验、以及 `LoginPage` / `Badge`（在线/离线状态）React SSR 冒烟渲染。
   - 验证边界：本地已通过前端单测、类型检查、构建、产物同步与 `check-web-sync.mjs`；**尚未执行 91 真实账号下的创建/改期/撤销分享及真实终端/SFTP 实机联调**。


Jim 负责前端设计和实现，Codex 负责后端、接口联调、部署与验证。双方在 `codex/ui-integration` 协作。开始前拉取最新代码，先查看本页待处理项。

发现问题时，Codex 在本页补充复现条件、建议和验收标准。Jim 完成后标为「待验证」并附提交号。联调通过后由 Codex 标为「已验证」并附验证范围。已记录的问题直接更新原条目。

## 后端接口说明 · 后续按需接入

- 登录遇到 HTTP 429 时展示服务端提示，可用 `Retry-After` 秒数提示用户稍后重试，不要自动重复提交。
- 普通成员的 `my-role-summary` 在原有 roles 外新增 `permissionGrants: [{action, scope}]`、`departmentId` 和 `accessDepartmentIds`。后者为 null 时按默认角色范围解释，非空数组限定可访问根部门，空数组不授予部门访问。请勿把动作与其他角色的范围拼接，或把角色摘要当成对具体设备的授权。平台管理员和组织管理员仍有特殊规则，最终以服务端鉴权为准。
- 联调分支新增产物检查，可在 frontend 中执行 `npm run build` 后执行 `node scripts/check-web-sync.mjs` 核对已提交页面。发布前请保留独立 HTML 入口。

## 已确认保留并优化 · 平台设置子导航横滑与顶栏组织选择器自适应

在 `930b212` 的 390px 竖屏预览进入「平台」，标签栏可见宽度 370px，内容宽度 577px。经与产品确认：
- **保留横向滑动胶囊二级导航**：手机端换行堆叠影响美观与首屏空间，因此不改为换行或 `<Select>` 下拉；已在 `frontend/src/components/ui/Tabs.tsx` 补充**动态左右边缘渐隐提示**（`canScrollLeft` / `canScrollRight` 联动 `ResizeObserver` 与 `onScroll`），清晰传达可滑动方向，滑到尽头自动隐藏。
- **修复顶栏组织选择器固定宽度过早省略**：`AppShell.tsx` 顶栏右侧容器改为 `flex-1 min-w-0 justify-end`，组织选择器（含单组织标签与 `RichSelect`）改为 `w-auto max-w-full sm:max-w-[340px]` 自适应展开，占满剩余空间仍放不下时才单行省略（绝不换行）；工作台桌面端部门筛选器同步改为 `w-auto min-w-[136px] max-w-[260px]`。待 Codex 在 360px/390px/1440px 下验证。

## 已验证范围 · 930b212

- 类型检查与构建通过。模拟数据预览中，360px 浅色概览与审计详情没有横向滚动，390px 深色网关页显示 Agent 检查结果和离线提示，1440px 网关页没有横向滚动。
- 91 三个公网页面与本次构建逐字节一致，健康检查通过，原有三台在线网关继续上报。尚未覆盖实体手机、全部主题与尺寸组合、真实 SSH 和 SFTP 操作。

## 待验证 · 手机端纵向操作与 2026 视觉系统升级

基线为 `288d730`（已完整保留 `PlatformGatewaysTab.tsx` 的 Agent 检查更新反馈与升级轮询修复）。已完成本轮改动，**待 Codex 部署 91 并完成 360px/390px/1440px 深浅色实机验收**：

- **全站手机端宽表改为纵向卡片（`< md` 零左右滑，`>= md` 保留表格）**：已覆盖操作审计、组网节点、客户端管理与子网路由、访问授权（客户端授权 + 内网设备授权）、设备分享（有效分享 + 使用记录）、DERP 中继、我的客户端弹窗、组织成员、平台管理员、组织回收站、平台回收站与 SFTP 文件管理；保留全选/批量操作、展开详情与长地址/文件名 `title` 及完整复制。
- **移动端二级导航升级**：`Tabs.tsx` 移除手机端 `<Select>` 假下拉，改为横向可滑胶囊分段导航栏并自动 `scrollIntoView` 居中当前项。
- **360px 顶栏防截断**：移除 `< sm` 左侧装饰性图标，页面标题 `whitespace-nowrap` 完整展示，右侧组织选择器/刷新/账号等高对齐。
- **2026/2027 现代视觉系统升级**：重做浅色珍珠白与深色纯炭黑设计令牌、磨砂玻璃材质（`.glass-bar` / `.glass-popover`）、单色高对比主按钮与胶囊激活态、Apple 风格移动端悬浮玻璃 Dock、环境光晕极简登录页，以及 Bento 卡片 + 纤细水平进度条概览指标。

### 已观察到的问题

- 在 360px 竖屏打开运行概览，顶栏同时显示组织选择、刷新和账号时，标题会显示为“运行…”。
- 操作审计和组网节点表格最小宽度为 780px，SFTP 文件列表为 640px。窄屏查看右侧字段或操作时需要横向滚动。

### 核心目标

手机竖屏下，用户上下滑动就能找到设备、读完信息并完成操作。优先调整内容顺序和信息层级，避免把宽表格压小、隐藏溢出或把所有列机械地逐行堆起来。桌面端继续保留便于对比的表格。

### 第一优先级：消除必须左右滑动才能操作的场景

1. **操作审计**：首行展示动作、结果与时间，第二行展示操作人和目标。点开查看部门、会话、起止时间和完整错误信息。
2. **组网管理**：节点列表突出名称、在线状态、地址和复制。客户端审批、子网路由、访问授权、中继与分享列表把当前状态和主要操作放在首屏可见区域。次要参数按需展开，撤销、停用等操作与常用动作分开。
3. **管理与回收站**：账号、角色、状态组成摘要，详情里显示部门和权限。保留单选、全选、批量恢复和已选数量。
4. **文件管理**：优先展示文件名、类型、大小和操作入口，权限和时间可展开。长路径支持返回上级，保留多选和批量下载。
5. **标签和弹窗**：少量标签自适应排列，较多时使用带当前选项的选择器。弹窗内容纵向滚动，关闭、取消、确认始终可达。长地址换行或摘要展示，复制必须取得完整原值。

### 第二优先级：提高空间利用率

- 顶栏在 360px 下曾出现“运行…”和“操作…”截断。优先保留页面标题、组织切换和账号操作，必要时隐藏装饰图标。
- 工作台可采用网关列表进入详情的流程，返回时保留筛选、搜索和滚动位置。避免同时出现多层纵向滚动。
- 高频动作直接展示，低频动作收进更多菜单。简单选择用底部抽屉，复杂配置可用全屏页。键盘弹出时保证输入框、错误提示和提交按钮可见。
- SSH 终端等确实需要固定列宽的内容可以局部横向滚动，不要带动整个页面。

### 验收建议

在 360px、390px 两档手机宽度检查浅色和深色，再用桌面宽度确认表格未退化。用长组织名、IPv6、4via6、多个操作按钮及空数据验证。实际走完查网关、复制地址、查看审计、打开文件操作菜单四条路径。检查页面、卡片和弹窗内部是否仍有横向滚动，不能只看页面总宽度。提交时附代表性截图和未覆盖项。
