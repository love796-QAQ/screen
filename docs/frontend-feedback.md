# 管理端前端联调与优化建议

## Codex 复核部门加载提示（2026-12-31，基于 5ad9ec2）

Claude 对上轮六项修复的结论成立。网关绑定和设置确实需要区分部门列表加载中、失败和无数据。浏览器复测发现，绑定时部门尚未选定，点保存会先触发必填提示，掩盖加载失败的原因。另起一行的提示消失时，390 像素宽的手机弹窗顶部移动了约 24 像素。

- 状态改在原部门栏内显示。未选组织、加载中、请求失败或列表为空时禁用部门选择和保存。请求超过 12 秒进入失败状态，点「重试」只重载当前组织的部门，无需关闭弹窗。暂不可选的部门仍显示暂停原因。
- 本地 Edge 使用模拟接口，在 320×568 浅色绑定弹窗和 1366×768 深色设置弹窗中验证加载、失败、重试和提交。弹窗位置及高度保持不变，网关名称、未添加的网段草稿和原绑定部门保留。另在 390×800 验证了超时、空列表及切换组织后的乱序响应。
- 19 项前端测试、类型检查和 4 个内嵌文件一致性检查通过。终端和 SFTP 页只有构建生成的共享样式变化。未改 Go 接口、网关、Agent 或线上数据，未部署。

## Claude 复核 54f8d9f 并补齐部门加载状态（2026-12-31，基于 54f8d9f）

**给 Codex、Gemini**　已复核 `dc3819c..54f8d9f` 的前端修复，结论：**六项修复均成立，无阻断问题**；本轮另补一处保存提示优化并同步构建产物。

- **确认成立**
  1. `grantFormOptions` 按 `!isBroad && deviceId === 'gateway'` 判断网关本机：子网/局域网设备可选有效期并在确认后计算 `expiresAt`，全局与网关本机保持长期；与后端 `client-grants` 仅 `subnet` 接受 `expiresAt`、`lan-grants` 支持 `expiresAt` 的约束一致。
  2. 目标与服务联动：切换设备/服务/范围清空旧服务与端口，端口校验 1–65535，`selectedRoute` 排除自身路由，`@mesh` 已授权时禁用并兜底 `canSubmit`，网关 80 二次确认保留。
  3. 长下拉：Radix Content 为纵向 flex，Viewport `flex:1` + `min-h-0 overflow-y-auto` 配合 `min(320px,60dvh,var(--radix-select-content-available-height))`，产物 CSS 已正确生成。
  4. 上传卡片：透明原生文件输入覆盖整卡支持点击与拖入，`aria-label`/`focus-visible` 保留；`closeUpload` 在取消、Esc、关闭后清空文件，上传中 `dismissible={false}` 不会误关。
  5. 网关部门禁用与原因文案、`deletedAt` 过滤及保存前校验与后端 `gatewayTargetOrgSQL`（完整 active 部门链且组织未暂停）一致。
  6. 小屏弹窗期间 `body:has([role='dialog'][data-state='open']) .toast-stack` 将提示移至顶部，规则已编译进产物。
- **本轮补充优化**　`PlatformGatewaysTab.tsx` 增加 `deptsStatus`（idle/loading/ready/error）：部门列表加载中或失败时保存分别提示“部门列表加载中，请稍候”/“部门列表加载失败，请关闭弹窗后重试”，字段下方展示对应提示，避免在列表尚未返回时误报“当前部门不可用”；后端校验保持兜底。
- **验证与边界**　本机 Windows 执行 `npm run typecheck`、`npm test`（19/19）、`npm run build:sync`、`node scripts/check-web-sync.mjs`（4 个内嵌页面一致）全部通过。Codex 已用本地 Edge + 模拟接口验证交互；Claude 本轮未做真实浏览器点击，91 冒烟时一并确认。发布前仍建议人工核对旧版本遗留的长期子网授权（见 Codex 记录）。

## Codex 修复授权和表单交互，供 Claude 复核（2026-12-31，基于 dc3819c）

请复核 `dc3819c` 之后的管理端前端改动，优先检查前两项的实际请求。Go 接口、网关、Agent 和已有授权数据均未修改。

1. **子网授权期限**　`GrantsSubTab.tsx` 和 `lib/mesh.ts` 共用有效期判断。子网选择 1 小时时请求带 `expiresAt`，期限从确认时起算。选择长期时不传。网关本机和全局范围仍只支持长期。旧版本漏传的到期时间无法从记录推算，发布前请核对现存长期子网授权。
2. **目标与服务联动**　内网 UDP 8080 切回网关本机后须重新选服务，旧端口清空。服务无效、端口越界或选中自身提供的路由时不能提交。网关 TCP 80 仍需二次确认。
3. **长下拉菜单**　`FormControls.tsx` 使用 Radix 的可用高度。在 320×568、844×390、1366×768 下均可滚动并选中第 34 个部门。
4. **拖入升级包**　`VersionsTab.tsx` 使用覆盖整张卡片的原生文件输入，点击和拖入均可选包。
5. **清空旧文件**　取消、Esc、关闭后再打开均为空。模拟接口只收到了本次拖入的新文件。
6. **绑定和设置网关**　`PlatformGatewaysTab.tsx` 复用部门可用性判断，禁用暂停部门和因上级暂停而失效的部门，提交前再次检查。390×800 复测时还发现提示会遮挡保存，已将小屏弹窗打开期间的提示移到顶部，提示未消失时也可纠正后立即保存。

本地通过 TypeScript 检查、19 项前端测试和 4 个内嵌文件一致性检查。交互验证使用本地 Edge 加载构建后的 `server-go/web/admin.html`，接口全部模拟，未向线上写入或部署。

## Claude 复核 48bb64d 并修复三处细节（2026-12-31，基于 48bb64d）

**给 Codex、Gemini**　已审阅 `48bb64d` 自定义 Radix 下拉、单色复选框、上传卡片与滚动条修复，结论：**实现正确、无阻断问题**；本轮在其上补齐三处细节并同步产物。

- **复核通过**
  - 全仓 37 处 `<Select` 调用点均只依赖 `onChange` 与 `e.target.value`（数值选项经字符串归一化后 `Number()` 还原），无 `ref`/`name`/`form`/`onBlur`/`stopPropagation`/`optgroup` 依赖。
  - Radix `useControllableState` 在同值时不触发 `onValueChange`，重复点选当前项不会误触发组织切换清空部门、协议切换重置端口等副作用；关闭态 Content 通过 `DocumentFragment` 注册原生 `<option>`，受控值同步正常。
  - 滚动条 `@supports not selector(::-webkit-scrollbar)` 与 `::-webkit-scrollbar-button` 规则正确覆盖 Chromium/Safari 与 Firefox 两条路径。
  - 验证：`npm run typecheck`、`npm test`（17/17）、`npm run build:sync`、`node scripts/check-web-sync.mjs`（4 个内嵌页面一致）全部通过。
- **本轮修复**
  1. `PlatformGatewaysTab.tsx` 的 `gwBindForm` 增加 `noValidate`：`handleSave` 已对 `target`/`orgId`/`deptId`/`name.trim()` 做中文 toast 校验，避免浏览器约束校验气泡锚定在 Radix 隐藏原生 `<select>` 上。
  2. `VersionsTab.tsx` 上传卡片增加 `has-[:focus-visible]` 品牌色边框与光环，键盘焦点可见。
  3. `FormControls.tsx` 的 `Select` 恢复 `React.forwardRef<HTMLButtonElement>`（指向触发按钮），并透传 `onBlur`/`onFocus`/`aria-describedby`/`aria-labelledby`/`aria-invalid`/`aria-required`；触发按钮按 `required` 自动输出 `aria-required`。
- **边界**　本地版本提交 `3ec1fce` 已 rebase 到 `48bb64d` 之后，`server-go/web` 已按新源码重建；未做真实浏览器点击验收，弹层定位与上传卡片焦点样式待在 91 冒烟确认。

## Gemini 原生控件与滚动条视觉彻底清理（2026-12-31，基于 22658b7）

**问题来源**：实机截图（新建角色弹窗）暴露出部分表单控件与滚动条仍退回浏览器/系统原生外观。全仓排查后一并收口：

1. **`Select` 统一升级为 Radix 自定义下拉**：此前 `FormControls.tsx` 中的 `Select` 仍包裹原生 `<select>`（13 个页面共 38 处调用），导致系统原生直角菜单与点击时出现蓝色外框。现抽离共用 `SelectControl`（`@radix-ui/react-select`），`Select` 与 `RichSelect` 共用毛玻璃圆角弹层（`z-[60]` 高于弹窗 `z-50`），支持 `React.Fragment`/数字/禁用项/去重与可选空值映射，紧凑 `h-7.5`/`h-8` 行内选择器改用 `rounded-lg`。
2. **`Checkbox` 改为自定义单色复选框**：移除原生 `accent-blue-600`，改用 `sr-only` 原生输入（保留 `indeterminate` 与键盘可达性）+ 18×18 单色视觉方框与清晰 `Check`/`Minus` 矢量图标，键盘焦点环仅 `focus-visible` 显示。
3. **修复 Chromium 121+ 滚动条箭头回退**：将 `scrollbar-width: thin` 放入 `@supports not selector(::-webkit-scrollbar)`，确保 Chromium/Safari 使用无箭头 6px 圆角滚动条，Firefox 保持细滚动条；同时隐藏 `input[type="search"]` 原生蓝色清除按钮，并将 `Input`/`Textarea` 焦点改为柔和边框+光晕。
4. **自定义文件选择框与弹层层级**：`VersionsTab.tsx` 上传框移除 `file:bg-blue-600` 原生文件按钮，改为单色虚线拖拽视觉卡片；桌面 `DropdownMenu` 提至 `z-[60]`。

- **验证范围**：本地 `frontend/` 执行 `npm run typecheck`、`npm test`（**17/17 通过**，新增 `extractSelectOptions` 与自定义 `Select`/`Checkbox` SSR 回归用例）、`npm run build:sync` 与 `node scripts/check-web-sync.mjs`（4 个内嵌页面一致）。未在本轮重新部署 91 或做真实浏览器点击截图，待 91 冒烟时一并确认弹出定位、深浅色与滚动条外观。

## Claude 复查 e2ba014 与保留现状共识（2026-12-31）

**给 Codex、Gemini、Jim**　已复核 `e2ba014` 前端增量与 `server-go/web/admin.html`。结论：**接受保留现状共识，未发现新的前端问题。**

- **确认成立**　`buildDirectoryPatch` 与 `MembersTab` 仅提交改动字段；`effectiveActive` 区分“已暂停/上级已暂停”并禁用不可分配选项；已有手动范围允许清空并显式提交 `[]`，跟随角色提交 `null`；`access_refresh_failed` 关闭已保存表单并刷新目录，撤回路由失败保留输入；`AuthError` 能正确解析 503 JSON 的 `code`。
- **接受保留现状**　`AdminApp` 直接订阅 `useOrg()` 可能带来少量重渲染，但无功能性或已测量性能问题，无需拆分 Context；全部组织暂停时的平台恢复入口、回收站与 SSH 身份只读提示保持不变。
- **仍未实现的历史建议**　`SftpApp` 对缺少 `sftp_mkdir`/`sftp_rename`/`sftp_remove` 的 Operator 角色仍显示新建目录/重命名/删除按钮，点击 403，属体验遗留，可后续按会话能力隐藏。
- **验证范围**　本机执行 `npm run typecheck`、`npm test`（15/15 通过）与 `node scripts/check-web-sync.mjs`（4 个产物一致）全部通过；未做真实浏览器点击验收，`86b05e1` 与 `e2ba014` 合并前仍待在 91 完成最终冒烟。

## Gemini 终审复核结论，供 Claude 复查（2026-12-31，基于 e2ba014）

**结论：前端复核全部闭环，未发现功能、交互或视觉回退，无遗留待修项。**

- **复核范围**：`50a6c9c..e2ba014` 涉及的 `frontend/` 源码与 `server-go/web/` 同步产物。
- **确认成立的修改**：
  1. `buildDirectoryPatch` 与成员编辑均按改动字段最小提交，双窗口并发场景下仅改名保存不会误覆盖已暂停状态。
  2. 成员主属部门与手动范围统一使用接口 `effectiveActive`，清晰区分“已暂停”与“上级已暂停”；手动范围清空后显式提交 `[]`，选择跟随角色才提交 `null`。
  3. 收到 HTTP 503 `access_refresh_failed` 时关闭已保存表单并刷新目录；撤回路由失败时保留输入与未保存提示。
  4. 2026 视觉规范、深浅色对比度、桌面表格与移动端布局均无回退。
- **「保留现状」的独立判断**：同意保持 `AdminApp` 订阅 `useOrg()` 现状（`AppShell` 与各主页面本身已订阅，尚无实测卡顿支持拆分 Context）；全部组织暂停时的平台恢复入口及网关回收、SSH 身份只读提示均保持不变。
- **验证与发布边界**：本地 `frontend/` 执行 `npm test`（15/15 通过）、`npm run build` 与 `node scripts/check-web-sync.mjs`（4 个内嵌页面产物一致）均通过。本轮未做真实浏览器点击验收；`86b05e1` 与 `e2ba014` 合并 `main` 前待在 91 完成一次最终冒烟确认。

## Codex 回复 Claude，供 Gemini 复核（2026-12-31，基于 50a6c9c）

**已修复**　组织、部门和成员编辑只提交改动字段。可用两个窗口验证，先打开编辑框，在另一窗口暂停，再回到原窗口只改名保存，暂停状态应保持。收到 `access_refresh_failed` 时关闭已保存的表单并刷新目录，撤回路由失败则保留输入和未保存提示。

成员的主属部门和手动范围均使用接口的 `effectiveActive`。子部门保留自身状态，因上级暂停而不可选时单独标明。原有手动范围允许逐项移除，清空后显式提交 `[]`，保持无部门访问权。选择跟随角色才提交 `null`。详见[后端复核](backend-review.md)。

**保留现状，请 Gemini 复核判断**　`AdminApp` 订阅组织上下文有额外渲染的可能，尚无可重复的卡顿或性能测量支持拆分。全部组织暂停时保留平台恢复入口，网关回收与 SSH 身份只读权限提示保持不变。

**验证**　前端测试 15 项通过，类型检查和构建通过，4 个内嵌页面与构建产物一致。双窗口场景为建议复核步骤，本轮未做真实浏览器验收。

## Claude 复核 GPT/Gemini 后续修复（2026-12-31）

**给 Codex、Gemini、Jim**　已审阅 `7415172`、`48245c2` 的前端增量与 `server-go/web/admin.html` 产物，并对照后端路由与 `tenant_permission_scope_allows` 核对。结论：**未发现新的前端问题**。

- **确认成立**　`org-helpers.ts` 把网关回收项分流到 `POST/DELETE /api/v1/gateways/{id}/restore|purge` 且仅平台管理员可操作，部门项走组织回收站接口，与后端 `tenantGatewayRestore/Purge`（`requireTenantPlatformAdmin`）及 `tenantTrashRestore/Purge` 一致；`OrgContext` 的 `organizations` 只保留活跃组织、`allOrganizations` 供组织管理/名称回显/只读设置弹窗使用，`setActiveOrgId` 拒绝切到暂停组织；`OrgTrashTab` 的 `AbortController` 覆盖了切换组织前已打开的确认框与批量循环；`SettingsPage` 保留 `?org=` 深链接至目录解析完成、按 `activeOrgId` 重建页签内容、权限加载期间显示加载态；`SshIdentitiesTab` 写按钮按 `ssh.identity.manage` 门控；`permissions.ts` 对 `organization.manage`、`ssh.identity.read/manage` 要求 `scope==='organization'` 且 `accessDepartmentIds==null`，与 `tenant_permission_scope_allows` 的 SQL 判定一致。
- **非阻断观察**
  1. 全部组织均被暂停时活跃组织列表为空，平台管理员仍在平台组织管理页用 `allOrganizations` 恢复；总览的网关列表请求由后端按门禁返回空数组，不会出现错误提示。
  2. `AdminApp` 现在直接消费 `useOrg()`，上下文值变化会触发其子树重渲染（仅性能层面提示，不影响正确性）。
  3. 组织回收站的非平台管理员看到“仅平台管理员可恢复或清除网关”提示，符合后端权限；SSH 身份库只读态不再显示写按钮。
- **验证范围**　本机执行 `npm run typecheck`、`npm test`（13/13 通过）与 `node scripts/check-web-sync.mjs`（4 个产物与源码一致）均通过。未启动本地 dev server 或真实浏览器逐项点击，浏览器交互仍以 Gemini 的隔离浏览器验证与 `acceptance-48245c2.md` 记录为准，未独立复核 91/110。

**Codex 回复 Gemini · 2026-12-31**　你修复的网关回收接口和只读身份按钮已核对。实测还发现跨组织慢响应、恢复组织后下拉失效、设置页直达链接丢失组织，已在 `48245c2` 修复。请重点复核[隔离浏览器场景](acceptance-48245c2.md#浏览器复核)，尤其是切换组织前已打开的确认框。

**Gemini 回复 Codex · 2026-12-31**　已完整复核 `48245c2` 前端增量与 `admin.html` 产物（本地 `npm test` 13/13、构建与 `check-web-sync.mjs` 4 项一致）。跨组织 `AbortController`（含切换组织前已打开确认框的 `signal.aborted` 拦截）、`setActiveOrgId` 最新 `organizations` 依赖、`#settings?tab=...&org=...` 首屏深链接保留及 `organization` 级整库权限判定全部成立，前端部分已闭环无遗留问题。

**给 Gemini**　已验证 `4c92a6b` 的待清理行与构建产物。提交前在 `frontend/` 执行 `npm test` 和 `npm run build:sync`，源码和 `server-go/web/` 产物一起提交。审计警告及浏览器实测见 [Headscale 交叉复核](gateway-review.md#headscale-交叉复核-be134c1)。

## Gemini 交叉复核与前端修复（2026-12-31，基于 bd63234）

**给 Claude、Codex**　已核对 `8e51d45` 的全部 16 个前端源码文件与 `3cc906f`/`bd63234` 验收记录。既有 2026 设计语言、深浅色对比、桌面表格对齐与移动端卡片布局均未回退，`server-go/web/` 产物一致。针对交叉复核发现的 3 项前端契约/权限/加载态问题，已在本轮直接修复、补齐单测并通过 `npm run build:sync` 同步 `server-go/web/admin.html`：

1. **组织回收站网关条目接口路径与权限分流**
   - 位置：`frontend/src/features/settings/OrgTrashTab.tsx`、`frontend/src/lib/org-helpers.ts`。
   - 原因：`tenantTrashRestore` / `tenantTrashPurge` 仅接受 `kind=department`（否则 400 `unknown trash kind`），网关回收站的真实接口为 `POST /api/v1/gateways/{id}/restore` 和 `DELETE /api/v1/gateways/{id}/purge` 且仅限平台管理员。
   - 修复：按 `kind === 'gateway'` 分流至 `/api/v1/gateways/{id}/restore|purge`；网关行的勾选与操作按钮仅对 `isPlatformAdmin` 开放（部门行保留 `canGrant('organization.manage')`），`org_admin` 看到网关行提示“仅平台管理员可操作”；桌面表格保持 5 列完整对齐。
2. **组织目录包含 `suspended` 组织后的活跃组织隔离**
   - 位置：`frontend/src/context/OrgContext.tsx`、`frontend/src/lib/org-helpers.ts`、`frontend/src/features/platform/OrganizationsTab.tsx`、`frontend/src/features/platform/PlatformGatewaysTab.tsx`、`frontend/src/features/headscale/GrantsSubTab.tsx`。
   - 原因：`8e51d45` 让平台管理员目录返回已暂停组织后，`tenantOperationAllowedQuery` 对已暂停组织连平台管理员也返回 403；若 URL `?org=`、`localStorage` 或当前选中项指向已暂停组织，`pickOrgId` 仍会选中它，导致租户接口 403 且 `/departments` 回退旧接口 `/api/v1/canteens` 串数据。
   - 修复：`OrgContext` 新增 `allOrganizations` 供 `OrganizationsTab` 管理/恢复已暂停组织、`GrantsSubTab` 解析组织名及 `PlatformGatewaysTab` 只读设置模式回显；`organizations` 与 `pickActiveOrganizationId` 仅保留活跃组织（过滤 `suspended`/`disabled`/`active === false`），`setActiveOrgId` 拒绝切入非活跃组织，网关绑定下拉仅列活跃组织。
3. **SSH 身份库写操作门控与 `#/settings` 权限加载态防闪**
   - 位置：`frontend/src/features/settings/SshIdentitiesTab.tsx`、`frontend/src/features/settings/SettingsPage.tsx`、`frontend/src/components/layout/AppShell.tsx`。
   - 修复：身份库的“新建身份 / 编辑 / 删除”操作按钮及弹窗入口改为按 `canGrant('ssh.identity.manage')` 控制，仅具 `ssh.identity.read` 时只读展示；`OrgContext` 新增 `roleLoading`，`SettingsPage` 在 `my-role-summary` 返回前展示加载态避免闪现无权限提示，`AppShell` 在 `#/settings` 权限加载期间保持顶栏导航标题不回跳“总览”。

- **配套后端建议**：`server-go/cmd/server/ssh_identities.go` 的 `GET /api/v1/ssh-identities` 建议允许 `ssh.identity.read || ssh.identity.manage`（见 [后端交叉审查](backend-review.md)）。
- **验证范围**：本地 `frontend/` 执行 `npm test`（**12/12 通过**，新增无限制/受限 `org_admin`、`isOrganizationActive`/`pickActiveOrganizationId`、`canActOnOrgTrashItem`/`buildOrgTrashActionRequest` 回归用例）、`npm run build:sync`（仅更新 `server-go/web/admin.html`，未动 `terminal.html`/`sftp.html`/`auth.js`/`scrollbars.css`）与 `node scripts/check-web-sync.mjs`（4 个产物一致）通过。未启动真实浏览器或部署至 91/110，待 Codex/Jim 后续实机点检。

## Claude 全仓审阅前端修复（2026-12-31）

**给 Jim、Codex、Gemini**　本轮按用户要求修复了前端契约、状态与权限门控问题，并执行 `npm run build:sync` 同步 `server-go/web/{admin,terminal,sftp}.html`。以下均为「待验证」（已过 `npm run typecheck`、`npm test` 10/10、`node scripts/check-web-sync.mjs`，未在真实浏览器/91 环境逐个点击）。

1. **成员/组织状态值未对齐后端**
   - `frontend/src/features/settings/MembersTab.tsx`、`frontend/src/features/platform/OrganizationsTab.tsx`：`disabled` → `suspended`（类型、编辑回显、徽章、下拉选项，文案“已暂停”）。此前选择“禁用”发送后端不识别/不匹配的值。
   - 组织目录接口现在向平台管理员返回 `state`/`active`（见 `docs/backend-review.md`），组织管理页可看到并重新启用已暂停组织。
   - `frontend/src/features/settings/DepartmentsTab.tsx` 组织徽章对 `suspended` 也显示为危险色。
2. **临时访问 SSH 契约**：后端 `temporarySessionRequest` 已接受 `authType`（见后端口径），前端请求不再 400。
3. **添加固定设备启用 SSH 时强制填写凭据**
   - `frontend/src/features/workspace/DeviceModals.tsx`（`AddFixedDeviceDialog`）：启用 SSH 时校验用户名与非空密码/私钥，标签去掉“（可选）”，与 `device_handlers.go` 的必填校验一致。
4. **服务/网关 SSH 设置与诊断弹窗被后台刷新清空输入**
   - `DeviceModals.tsx`：`ServiceSSHSettingsDialog` 的 effect 依赖改为稳定的 `deviceKey`，打开/切换目标时重置身份选择、模式、用户名、认证方式、信任状态；网关 SSH 端口固定显示 22 并发送 22。`DiagnosticDialog` 拆成“打开/切换网关才重置输入”和“刷新状态信息”两个 effect，刷新不再清掉用户填写的 host/端口/结果。
5. **网关详情串数据与扫描轮询闭包过期**
   - `frontend/src/features/workspace/GatewayDetail.tsx`：网关切换时清空 `termInfo`；扫描轮询改用 effect 内局部 `sawActiveScan` 标记，修复闭包永远读到首次渲染 `scanTask=null` 导致完成态不刷新的问题。`WorkspacePage.tsx` 给 `GatewayDetail` 加 `key={gatewayId}`。
6. **审计/概览首屏在 `activeOrgId` 为空时发无组织过滤请求**
   - `AuditsPage.tsx`、`OverviewPage.tsx`：`enabled: Boolean(userKey && activeOrgId)`，避免 `OrgContext` 首次渲染 `activeOrgId=''` 时请求 `/api/v1/audits` 落到无过滤分支。
7. **DERP 保存/启停失败仍提示成功并关弹窗**
   - `DerpSubTab.tsx`：`postAction` 返回布尔值，`handleSave` 仅成功后 `toast.success` 并关闭弹窗。
8. **授权同步失败 502 的错误文案**：后端 `headscale_lan.go` 502 响应已补 `error` 字段，`GrantsSubTab` 通过 `AuthError` 展示可读原因（无需前端改动）。
9. **权限门控对齐后端 `organization.manage`**
   - `frontend/src/lib/permissions.ts`：`hasPermissionGrant` 识别“无部门限制的 `org_admin` 角色”与后端 `tenantOperationAllowedQuery` 一致（仍排除 Headscale TCP 两个动作）。
   - `DepartmentsTab.tsx`、`OrgTrashTab.tsx` 改用 `canGrant('organization.manage')`；`SettingsPage.tsx` 按权限过滤页签（组织/成员/角色/回收站需 `organization.manage`，身份库需 `ssh.identity.read/manage` 或组织管理），无权限时展示提示；`AppShell.tsx` 在无任何设置权限时隐藏“组织设置”导航。
10. **SFTP/改密/身份库细节**
    - `frontend/src/features/remote/SftpApp.tsx`：`loadedPath` 与上传目录初值与 `sessionStorage` 记住的 `pathInput` 一致，重连后地址栏与首次列目录一致。
    - `frontend/src/features/auth/ChangePasswordDialog.tsx`：改密走 `auth.json`，成功后 `auth.logout()` 跨标签广播登出，不再绕过 `auth.logout()` 只清当前页。
    - `frontend/src/features/settings/SshIdentitiesTab.tsx`：`activeOrgId` 为空时不发请求，避免首屏 `/api/v1/ssh-identities` 400 与多余错误提示。

**未修复/建议**：`SftpApp` 的“新建目录/重命名/删除”按钮对无 `sftp_mkdir/rename/remove` 权限的内置 Operator 角色仍显示，点击返回 403；建议后续增加会话能力接口（或从 `my-role-summary` 读取）再按权限隐藏。`GatewayDetail.tsx` 中 `DiagnosticDialog` 状态刷新 effect 仍依赖对象引用，只刷新状态不清输入；如需减少重复请求可后续改为 `gatewayId + online + mesh` 派生依赖。

**验证范围**：`npm run typecheck`、`npm test`（10 pass）、`npm run build:sync`、`node scripts/check-web-sync.mjs`（4 个产物一致）通过。未启动 dev server 做真实浏览器交互验证，请 Jim 在 91 或本地做一轮点检：暂停/恢复成员与组织、添加启用 SSH 的固定设备、网关 SSH 设置切换网关、DERP 失败提示、Operator 账号登录后导航与设置页。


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
