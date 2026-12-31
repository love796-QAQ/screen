# 大屏远程运维平台 · 管理端前端重构说明与后端对接文档

前端联调请先查看 [Jim 的前端优化建议与验证进度](docs/frontend-feedback.md)。

本次改造已将管理端静态前端从原生多脚本 monkey-patch 架构重构为现代化 React 工程，并已完成架构升级：**Vite 构建输出至 `frontend/dist/`**（不再直接覆盖清空旧目录），**TanStack Query 管理服务端缓存与取消在途请求**，**Radix UI Primitives 承载弹窗、菜单与下拉弹层**，同时保留现有 API 契约、Cookie 会话、WebSocket 终端协议、SFTP 下载预检与 RBAC 权限边界。

- **旧版静态资源备份**：`legacy-web-backup/`（可供回滚或迁移期间对照）
- **新版前端工程源码**：`frontend/`（含 `package-lock.json` 与 `public/THIRD_PARTY_LICENSES.txt`）
- **独立构建输出目录**：`frontend/dist/`（验收后再手动执行 `npm run sync:web` 同步至 `server-go/web/`）
- **本地只读预览**：`python preview.py`（自动优先读取 `frontend/dist/`）

---

## 一、技术方案与主要改进

| 维度 | 旧版 (`legacy-web-backup`) | 新版 (`frontend` → `frontend/dist`) |
| --- | --- | --- |
| 框架与语言 | 原生 HTML + 31 个内联 `<script>` + 11 个 `<style>` | **React 19 + TypeScript 5.7 + Vite 6 + Tailwind CSS v4** |
| 服务端数据管理 | 手写 `fetch` + 分散 state，切组织无法取消在途请求 | **TanStack Query v5**（`queryKey` 含账号/组织/资源，切组织自动 `cancelQueries`，登出 `queryClient.clear()`，写操作禁自动重试） |
| 交互浮层组件 | 原生 `<dialog>` + 手写坐标估算弹窗/下拉 | **Radix UI Primitives**（`Dialog`、`DropdownMenu`、`Select`），支持 Focus Trap、关闭后焦点恢复、边界碰撞避让与长中文下拉；手机端自动切换底部 ActionSheet |
| 路由与状态 | 全局变量 + 多处后置脚本覆盖函数 | 轻量 Hash Router（兼容全部既有 hash 与 `#join=...`）+ `AuthContext` / `OrgContext` / `ToastContext` / `ConfirmContext` |
| 视觉与主题 | 旧式表单/弹窗/CSS 隐藏列 | 现代运维控制台风格，支持 `auto` / `light` / `dark` 三态同步（`localStorage['ops-appearance']`），离线网关不展示过期实时指标 |
| 顶栏与移动端 | 控件尺寸不一、手机表格易溢出 | 手机端菜单/刷新/账号按钮统一 **44×44px**（图标 20×20px），桌面端选择器/刷新/账号按钮统一 **40px** 等高且保留账号角色文本；工作台手机端返回恢复原列表滚动位置 |
| SSH 终端 | 旧版 `xterm.js`，手写 `8.45`/`17.3` 估算行列 | **`@xterm/xterm` + `@xterm/addon-fit`** 自适应行列，保留独立 WebSocket 会话生命周期与断线指数退避重连 |
| SFTP 文件管理 | 原生 DOM 拼接 | 面包屑导航、多选工具栏、上传/重命名/新建/删除弹窗、隐藏 iframe 预检下载 |
| 第三方许可 | `vendor/xterm/LICENSE` | `public/THIRD_PARTY_LICENSES.txt`（随 `dist/` 一并发布） |

---

## 二、构建与部署说明

### 1. 本地开发与构建
```bash
cd frontend
npm ci
npm test
npm run build:sync   # 执行类型检查、构建、同步并回读校验三个 HTML 入口和第三方许可文件
```

仅预览时运行 `npm run build`，输出保留在 `frontend/dist/`。验收后可用 `npm run sync:web` 同步已有构建。CI 在构建后用 `node scripts/check-web-sync.mjs` 只读比对，产物不一致会报错。

### 2. 联调与部署

在 `codex/ui-integration` 协作。修改 `frontend/src`，构建并同步后一起提交源码与产物。保留原 Go 静态路由，三个 HTML 各自内嵌脚本和样式，无需增加 /assets/ 路由。不要清空 web 目录。

旧版 UI 和测试见 `efaa9fc`。旧 DOM 测试不能作为 React 版验收依据。联调时使用本分支 Go 服务，确认 Vite 代理目标端口与实际监听端口一致。

---

## 三、核心功能对照表

| 模块 | 旧入口 | 新入口 | 可用角色 | 核心接口 |
| --- | --- | --- | --- | --- |
| 登录 / 注销 / 改密 | `admin.html` (`#loginForm`, `#changePasswordDialog`) | `LoginPage.tsx` / `ChangePasswordDialog.tsx` | 全部用户 | `/api/v1/auth/login`, `me`, `activity`, `logout`, `change-password` |
| 运行概览 | `admin.html` (`data-page="overview"`) | `OverviewPage.tsx` (`#overview`) | 已登录成员（按组织隔离） | `/api/v1/gateways`, `/api/v1/devices`, `/api/v1/audits?organizationId=` |
| 运维工作台 | `admin.html` (`#canteenOpsSection`) | `WorkspacePage.tsx` / `GatewayDetail.tsx` (`#canteen`) | 已登录成员（按钮按角色/状态区分） | `/api/v1/gateways`, `/api/v1/devices`, `/api/v1/scans`, `self-ssh`, `temporary-sessions`, `diagnostics`, `terminal-config/*` |
| 设备操作与设置 | `admin.html` 内联弹窗 | `DeviceModals.tsx` | 详情/Web/SSH/SFTP 按授权；固定/编辑/设置限管理员 | `/api/v1/devices/*`, `/api/v1/sessions`, `web-launch`, `ssh-settings`, `ssh-host-trust` |
| 操作审计 | `admin.html` (`data-page="audits"`) | `AuditsPage.tsx` (`#audits`) | 拥有审计权限成员 | `/api/v1/audits?organizationId=` |
| 部门管理 | `admin.html` (`settings?tab=organization`) | `DepartmentsTab.tsx` (`#settings?tab=organization`) | 查看全员；增改删限平台管理员 | `/api/v1/organizations/{id}/departments`, `/api/v1/departments/{id}` |
| 组织成员 | `admin.html` (`settings?tab=members`) | `MembersTab.tsx` (`#settings?tab=members`) | 组织/平台管理员 | `/api/v1/organizations/{id}/members/*` |
| 角色与权限矩阵 | `admin.html` (`settings?tab=roles`) | `RolesTab.tsx` (`#settings?tab=roles`) | 组织/平台管理员 | `/api/v1/organizations/{id}/roles/*`（完整 28 项权限与范围覆盖） |
| SSH 身份库 | `admin.html` (`settings?tab=identities`) | `SshIdentitiesTab.tsx` (`#settings?tab=identities`) | 组织/平台管理员 | `/api/v1/ssh-identities` |
| 组织回收站 | `admin.html` (`settings?tab=trash`) | `OrgTrashTab.tsx` (`#settings?tab=trash`) | 查看全员；恢复/彻底删除限平台管理员 | `/api/v1/organizations/{id}/trash/*` |
| 平台组织 / 管理员 / 回收站 | `admin.html` (`platform*`) | `OrganizationsTab.tsx` / `PlatformAdminsTab.tsx` / `PlatformTrashTab.tsx` | 仅平台管理员 | `/api/v1/organizations/*`, `/api/v1/platform-administrators/*`, `/api/v1/trash/organizations` |
| 平台网关与升级 | `admin.html` (`platformGateways`) | `PlatformGatewaysTab.tsx` | 仅平台管理员 | `/api/v1/gateways`, `/pending`, `/bind`, `/unbind`, `/settings`, `/api/v1/admin/agent-update`, `terminal/updates/*` |
| 版本管理 | `admin.html` (`platformVersions`) | `VersionsTab.tsx` | 仅平台管理员 | `/api/v1/admin/terminal-updates/*`（含 256MB `application/gzip` 上传） |
| 安全设置 | `admin.html` (`platformSecurity`) | `SecurityTab.tsx` | 仅平台管理员 | `/api/v1/admin/security-settings` |
| 组网管理 (Headscale) | `headscale*.js` (`platformHeadscale`) | `NetworkSettingsTab.tsx` 及 4 个子标签 | 仅平台管理员 | `/api/v1/admin/headscale/{status,nodes,clients,client-grants,lan-grants,derp}`, `/api/v1/device-shares` |
| 我的客户端 / 入网申请 | `headscale-clients.js` (`#join=...`) | `MyClientsDialog.tsx` | 已登录用户 | `/api/v1/me/headscale/clients` |
| 设备分享创建弹窗 | `device-share.js` | `DeviceShareDialog.tsx` | 平台管理员 | `/api/v1/device-shares`（保留 PascalCase 请求体） |
| SSH 终端 | `terminal.html` / `terminal-session.js` | `TerminalApp.tsx` (`/terminal.html?session=`) | 持有有效会话用户 | `ws(s):///api/v1/sessions/{id}/terminal`, `/api/v1/ssh-host-trust/*` |
| SFTP 文件管理 | `sftp.html` / `sftp-session.js` | `SftpApp.tsx` (`/sftp.html?session=`) | 持有有效会话用户 | `/api/v1/sessions/{id}/{attach,detach,activity,sftp/*}`, `/api/v1/ssh-host-trust/*` |

---

## 四、验收状态与边界声明

### 联调基线

91 同版 Go 服务配独立数据库已验证登录、刷新保持会话、概览、工作台、审计和平台设置。生产环境核对了三个页面内容及网关心跳。

### 待验证
- **真实后端端到端流程**：SSH WebSocket 终端交互与断线恢复、SFTP 上传/下载/批量 ZIP 预检、SSH 主机密钥信任确认（含 `409` 密钥变更）、局域网扫描轮询、客户端入网审批与子网路由策略同步、设备分享真实跳板连接、大屏应用与 Agent 远程升级、真实多组织权限隔离。
- **真实浏览器多宽度截图检查**：建议在目标浏览器中重点验收 `320px`、`390px`、`768px`、`1440px` 四档宽度下的浅色/深色主题、长中文组织名、IPv6 与 4via6 复制、展开的下拉/菜单/弹窗及顶栏图标对齐。

---

## 五、给后端的可选接口优化建议（非阻断）

前端已完全适配当前后端所有既有接口，后续迭代可考虑：

1. **统一 `/api/v1/device-shares` 字段命名**：目前 `POST` 使用 PascalCase，列表响应混用 PascalCase 与 camelCase；建议后续统一 camelCase。
2. **审计日志服务端分页与筛选**：`GET /api/v1/audits?organizationId=...` 建议增加 `page`, `pageSize`, `q`, `action`, `outcome` 参数与 `{ items, total }` 响应。
3. **统一错误响应格式**：统一返回 JSON `{ "error": "...", "code": "..." }`（前端 `auth.request` 已兼容纯文本与 JSON）。
4. **细粒度权限下发**：建议 `GET /api/v1/organizations/{orgId}/my-role-summary` 附带 `permissions: string[]`，便于前端精确控制单点按钮显隐。
5. **待绑定网关合并查询**：`/api/v1/gateways` 可选支持 `?includePending=1`。
