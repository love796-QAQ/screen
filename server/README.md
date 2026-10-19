# 高校食堂设备远程运维平台

本目录是中心服务器端：管理学校、食堂、Gateway、设备、扫描任务和远程会话。食堂 Linux 端只运行独立的 `canteen-agent`。

当前实现基线：Node.js 24 + TypeScript 5 + PostgreSQL 16 + Redis 7；生产部署使用 Docker Compose。

## 本地启动

```text
cp .env.example .env
npm install
npm run dev
```

首次 Agent 注册进入 `pending` 状态，管理员绑定学校/食堂并设置允许网段后才获得扫描和 Tunnel 权限。
