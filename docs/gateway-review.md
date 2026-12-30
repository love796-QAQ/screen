# 网关端与 Agent 视觉统一及工程优化说明（给 Codex）

## Codex 复核及 110 试用结果（基于 8f40524）

- 本次提交没有新增管理端问题清单，未更改管理端及 canteen-agent。仅在 110 试用设置窗口和 screen-terminal-control，未制作系统正式包、ISO 或 PXE。
- 修复手机顶部容器的 backdrop-filter 导致固定底栏上移、裁切和遮盖设备信息的问题。给 360、390 宽度增加真实位置断言。修复桌面远程页左右卡片底部不齐。未手动选色时跟随运行中的系统主题变化。去掉已不再读写的任务内存表，保留磁盘任务查询。
- 浏览器模拟接口 39 项通过，涵盖有线、无线、热点、提交确认、远程输入和更新。GTK/Xvfb 三组 41 项通过，订正旧导航顺序及旧版本文案断言。Linux 控制服务 Go 包测试通过。测试中未注册的 GTK Application 模拟对象仍会产生启动顺序警告，独立注册启动检查未见该警告。
- 110 实机验证本机 GTK 首页、网络菜单、设备维护下的系统信息和返回。直接访问 Web 检查 360/1440 宽度、系统主题变化、四个页面、实时桌面连接，桌面端全屏进出、截图及恢复实时画面通过。gzip 和条件请求 304 正常。未在实机改网卡、切断网络、实际升级系统、清缓存或发送远程键鼠输入。未验证 91 登录后的反代操作。
- 实机只重启控制服务，原播放、维护、Agent 和 Chromium 进程保留。系统 v1.1.7 和 Agent 1.1.13 不变。旧文件和回退脚本保存在 110 的 /var/backups/screen-ui-8f40524/。

### 留给 Gemini 的建议

保持手机首屏紧凑，暂不新增单独的主题按钮。后续有明确图标缺字问题再替换 GTK 字形。现有网络功能可用，暂不扩大 Socket 重构范围，也不为本次页面调整引入构建框架。下一次正式终端发版再统一更新镜像。以后更改导航容器的 filter、transform、contain 等样式时，需核对底栏的实际位置及滚动后是否仍可用。


## 协作说明

- **基准分支与提交**：`codex/ui-integration` @ `28e289d`
- **改动范围**：
  - 外部 Web 配置台：`agent/cmd/terminal-control/web/index.html`、`style.css`、`app.js`
  - 本机 GTK 设置中心：`iso-build/assets/screen-settings-gtk.py`
  - 网关控制服务：`agent/cmd/terminal-control/handlers.go`、`asset_test.go`
- **未改动范围**：未修改管理端前端、后端 `server-go/`、Agent 协议、数据库结构或 `main` 分支。

---

## 一、核心改动内容

### 1. 外部 Web 配置台（`agent/cmd/terminal-control/web/`）

- **导航顺序与本机 GTK 完全对齐**：`index.html` 左侧导航与手机底栏顺序统一为 **`大屏设置 → 网络设置 → 设备维护 → 远程大屏`**，减少在设备本机屏幕与外部浏览器之间切换的学习成本。
- **统一 2026 管理端设计语言（浅色/深色双主题）**：
  - 重写 `style.css`，完整对齐管理端 `frontend/src/styles/globals.css` 的珠白（`#f5f5f7` / `#ffffff` / `#111113` / `#0071e3`）与深曜石（`#09090b` / `#121216` / `#f5f5f7` / `#3898ff`）色板、圆角、细边框与阴影层级。
  - 顶部 `.topbar` 由原本 140px 大标题栏收敛为 62px 紧凑吸顶毛玻璃栏；IP、版本号、时钟与 URL 统一使用等宽数字字体（`tabular-nums`）。
  - 手机端（`<=700px`）改为与管理端同源的**悬浮毛玻璃底部导航栏**（4 项），并预留安全区与底部留白防止遮挡内容。
  - `<head>` 新增零闪白主题初始化脚本，`.topbar` 新增 `#themeToggle` 按钮；`app.js` **未修改任何现有业务逻辑**，仅在末尾追加一段独立的深浅色切换 IIFE（持久化到 `localStorage['terminal-control.theme']`）。
- **契约保持**：保留全部现有 DOM ID、`data-page`、`data-key`、`<dialog>`、全屏远程桌面工具栏、网络确认横幅及进度条样式钩子，继续使用 `embed.FS` 零 Node 构建部署。

### 2. 本机 GTK 设置中心（`iso-build/assets/screen-settings-gtk.py`）

- **视觉与外部 Web 同源**：升级 `CSS` 为同一套珠白 2026 设计规范（`#f5f5f7` 背景、`#ffffff` 卡片、`#e6e8ed` 细边框、`#111113` 主按钮、`#0071e3` 激活态与进度条、`16px` Bento 卡片圆角）。全部规则保持为严格合法的 **GTK3 CSS**（不使用 `var()`、`backdrop-filter`、`grid` 或 `gap`）。
- **导航位置优化**：将 `self.back_button`（返回上一级）从内容区右下角移到顶部 `header` 左侧（紧邻窗口标题），更符合现代桌面与触摸操作直觉；保持原有属性名、信号绑定、可见性/焦点切换逻辑与窗口尺寸不变。

### 3. `terminal-control` 静态资源与任务表优化（`agent/cmd/terminal-control/`）

- **嵌入式资源内存 gzip + ETag 缓存与安全响应头**（`handlers.go`）：
  - `loadCachedAsset` 使用 `sync.Map` 缓存原始字节、gzip 字节（>=1024 字节且压缩有效时）及弱 `ETag`（SHA-256 前 16 字节），支持 `If-None-Match` 返回 `304 Not Modified`。
  - 响应头统一为 `Cache-Control: no-cache`、`X-Content-Type-Options: nosniff`、`Vary: Accept-Encoding`，HTML 页面补充 `X-Frame-Options: DENY`。
- **修复 `/` 兜底路由**：仅对 `/` 与 `/index.html` 返回首页，其他未知路径返回 `404 Not Found`。
- **移除无效的 `s.jobs` 只写不读缓存**：经独立代码审阅发现，`s.jobs` 原先仅在 `cacheClear` 写入 `Status: "accepted"`，从未在任务结束时更新，且 `getJob` 始终从磁盘 `readJob(id)` 读取，会导致已受理任务长期滞留内存。现已移除 `s.jobs[id] = j` 写入，彻底避免内存无界增长（保留 `service.jobs` 字段以维持结构体兼容）。
- **新增单测**（`asset_test.go`）：覆盖 `/` 与 `/index.html` 的 gzip、`ETag` 304、`HEAD`、安全响应头，`/style.css` 与 `/app.js` 的 `gzip;q=0` / `q=0, q=1` 协商以及未知路径 404。

---

## 二、本地验证与待 Codex 复核项

### 本地已验证
- `node --check agent/cmd/terminal-control/web/app.js` 通过。
- `python -m py_compile iso-build/assets/screen-settings-gtk.py` 通过。
- `agent/` 中新增 `TestAssetCachingGzipAndHeaders` 通过；除 Windows 临时文件占用导致的 `TestDesktopPasswordFileIsPrivateAndCompatible` 外，其余 `cmd/terminal-control` Go 测试全部通过。

### 待 Codex 在 Linux / 实机环境验证
1. **浏览器端到端检查**：运行 `agent/tests/terminal_web_browser_test.py`，并在 360px / 390px / 1440px 下检查浅色/深色主题对比度、悬浮底栏是否遮挡表单、以及「远程大屏」全屏模式工具栏。
2. **GTK/Xvfb 回归**：运行 `iso-build/tests/test_settings_window_lifecycle.py`、`test_settings_scaling.py`、`test_system_update_page.py`，重点确认 `CSS` 在 Debian 13 GTK3 下无解析警告、`self.back_button` 移至顶部左侧后布局/焦点/截图正常。
3. **Linux Go 全量测试与打包**：在 Linux 环境执行 `go test ./cmd/terminal-control/...`（验证 `TestDesktopPasswordFileIsPrivateAndCompatible` 与完整包构建）。

---

## 三、供 Codex 评估的后续架构建议（本次未改动）

1. **手机端主题切换入口**：当前 `#themeToggle` 放在桌面 `.topbar` 内，手机端（`<=700px`）自动跟随系统深浅色；如有必要，可在手机顶部 `.brand` 右侧加一个极简图标开关。
2. **本机 GTK 图标替换**：`screen-settings-gtk.py` 卡片目前仍使用 Unicode 字符（`↕`、`⌁`、`⚙`、`↑`），长期可替换为内置 SVG/Pixbuf 线条图标，视觉一致性会进一步提升。
3. **本机 GTK 逐步复用 `terminal-control` Unix Socket**：目前本机 GTK 仍有部分逻辑直接调本地命令，长期可逐步收敛到本机 Socket 接口，减少双端状态文案和边界漂移。
4. **`app.js` 长期模块化**：当前 `app.js` 约 121 KB，本次为保证零回归未动业务代码；后续若新增较多交互，再评估是否切到轻量 TypeScript 构建并继续保持 `embed.FS` 输出。
5. **ISO/PXE 重新打包节奏**：由于本次涉及 `agent/` 与 `iso-build/`，是否并入下一版终端镜像发布由 Codex 与产品确认。
