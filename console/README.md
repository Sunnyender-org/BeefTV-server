# BeefTV Account Console

BeefTV 账户工作台与管理员后台前端（React 18 + Vite 5 + Semi Design），与仓库根目录下的 `server/`（Go 后端）配套使用，遵循 **[GNU Affero General Public License v3.0 (AGPL-3.0)](./LICENSE)** 开源发布。

本目录基于 **[QuantumNous/new-api](https://github.com/QuantumNous/new-api)** 前端控制台衍生开发，完整保留上游 `Copyright (C) QuantumNous` 版权头及 AGPL-3.0 协议。

## 目录说明

- `src/pages/Enterprise/EnterpriseApp.jsx`：账户路由、登录态布局与工作台壳层。
- `src/pages/Enterprise/Overseas/`：登录、注册、重置密码、概览、余额充值、用量记录、任务日志、模型价格与账户设置页面。
- `src/pages/Enterprise/EnterpriseDesktopAuth.jsx`：BeefTV 桌面端一键设备授权页面（`/desktop-auth`）。
- `src/pages/SkillHub/`：BeefTV SkillHub 市场与投稿前端。
- `src/components/table/channels/` 等：管理员渠道、模型、定价、风控与系统设置管理界面。

## 本地开发与构建

```bash
bun install --frozen-lockfile
bun test src
bun run build
```

- **本地开发预览**：运行 `bun run dev` 启动 Vite 开发服务器；生产部署时可将静态构建产物（默认输出至 `../dist/account-ui`）交给 Nginx / Caddy 托管，并将 `/api/*`、`/v1/*` 反向代理至 `server/` 监听地址（默认 `127.0.0.1:18300`）。
- **测试**：运行 `bun test src` 执行单元测试与组件测试。
