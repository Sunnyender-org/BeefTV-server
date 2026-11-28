# BeefTV Server

BeefTV 服务端与账户控制台开源仓库（Go 后端 + React/Vite 控制台），为开源桌面创作工作台 [BeefTV](https://github.com/glanderness/BeefTV) 及兼容客户端提供统一的多模态模型路由、受管媒体任务、账户余额计费、设备授权与 SkillHub 服务。

> **许可证 / License**: 本仓库全部代码（含 `server/` 与 `console/`）遵循 **[GNU Affero General Public License v3.0 (AGPL-3.0)](./LICENSE)** 开源发布。

---

## 上游致谢与开源署名 / Upstream Attribution

本项目是 **[New API](https://github.com/QuantumNous/new-api)** 的衍生作品，特此向以下上游项目与贡献者致谢：

- **[QuantumNous/new-api](https://github.com/QuantumNous/new-api)** — 由 **QuantumNous** 团队及社区贡献者开发维护（AGPL-3.0）。本项目核心网关架构、路由与管理控制台基础均衍生自 New API。
- **[songquanpeng/one-api](https://github.com/songquanpeng/one-api)** — 由 **JustSong** 及社区贡献者开发维护（MIT），New API 的原始上游底座。

### 版权与合规说明

1. 本仓库完整保留了上游的 [LICENSE](./LICENSE)（GNU AGPL v3.0 全文）、[NOTICE](./NOTICE) 归属声明、各源码文件头的 `Copyright (C) QuantumNous` 版权声明，以及 `server/go.mod` 中的 `github.com/QuantumNous/new-api` 模块路径，以清晰保留上游出处。
2. 按照 **AGPL-3.0 第 13 条**（Remote Network Interaction）要求：
   - 凡通过网络向用户提供本软件（或其修改版本）的在线服务，必须在界面显著位置提供对应完整源代码（Corresponding Source）的公开获取方式；
   - BeefTV 线上服务（`https://beeftv.cn` / `https://beeftv.app`）在控制台与公开页面页脚保留了 QuantumNous 署名及指向本仓库的开源代码链接，并随服务端版本持续同步更新。
3. 如需基于上游 New API 进行闭源商用或去除署名，请直接联系上游团队获取商业授权（`support@quantumnous.com`）。

---

## 核心特性 / Features

- **统一多模态受管媒体协议（`/v1/media/tasks`）**：将图片、视频、音频、视频画质增强/超分等异步长任务的提交、幂等防重（`task_ref`）、后台轮询、供应商签名 Webhook 回调唤醒、成片转存与统一结算收口在服务端。
- **仅保留标准官方/企业协议上游**：支持 OpenAI、Anthropic、Google Gemini / Vertex AI、腾讯云 VOD / TokenHub / MPS、火山方舟 / BytePlus Ark、豆包 Seedance、fal、Higgsfield、Midjourney 等标准官方或企业 API 渠道，不包含任何非官方逆向渠道或共享账号池实现。
- **账户与计费体系**：支持邮箱验证码、Google OAuth、Passkey（WebAuthn）、2FA、桌面客户端一键设备授权（`/desktop-auth`）、精细化模型/分辨率分档计费、余额预警与 API Key 独立限额/IP 白名单管理。
- **默认安全的独立服务端模式**：
  - `BEEFTV_DEDICATED_SERVER=true` 下默认采用 fail-closed 策略：仅监听回环地址 `127.0.0.1`（可通过 `LISTEN_HOST` 显式覆盖），拒绝未授权 `Host` 请求（返回 HTTP `421`）；
  - 外链参考素材抓取与模型同步统一经过防 DNS Rebinding（TOCTOU）的 IP 钉死拨号器（`server/common/ssrf_protection.go` + `ssrf_dialer.go`），拦截私网与云元数据地址；
  - 内置 `scripts/check-compliance.sh` 自动化门禁，校验 AGPL-3.0 协议与上游署名文件完整、防止非官方逆向模块或本地 `.env` 文件误入。

---

## 目录结构 / Repository Layout

| 目录 / 文件 | 说明 |
| --- | --- |
| `server/` | Go 服务端主程序（API 网关、账户与计费、媒体任务调度、Webhook 与 SkillHub） |
| `server/cmd/reference-validator/` | 独立的参考素材安全校验与对象存储回存服务 |
| `server/ops/r2-image-delivery-worker/` | 可选的边缘媒体签名交付与流式回存 Cloudflare Worker |
| `console/` | React + Vite 账户工作台与管理员后台前端（AGPL-3.0） |
| `scripts/check-compliance.sh` | AGPL-3.0 许可、上游署名与仓库卫生检查脚本 |
| `LICENSE` / `NOTICE` | GNU AGPL v3.0 协议原文与完整上游归属声明 |

---

## 快速开始 / Quick Start

### 环境要求

- **Go** 1.26+
- **Node.js** 22+ 与 **Bun** 1.4.2+
- **PostgreSQL** 16+（主数据库）
- **Redis** 7+（缓存、会话与限流）

### 1. 配置环境变量

复制示例配置文件并替换所有占位密钥与数据库连接串：

```bash
cp server/.env.example server/.env
```

关键配置项说明（完整列表见 [`server/.env.example`](./server/.env.example)）：

| 变量 | 说明 |
| --- | --- |
| `BEEFTV_DEDICATED_SERVER` | 独立服务端模式，默认 `true`（未知 Host 返回 `421`，默认仅绑 `127.0.0.1`） |
| `LISTEN_HOST` / `PORT` | 监听地址与端口，默认 `127.0.0.1:18300`（建议前置 Nginx / Caddy 反代 TLS） |
| `BEEFTV_ALLOWED_HOSTS` | 逗号分隔的允许访问域名（如 `example.com,www.example.com`） |
| `SQL_DSN` | PostgreSQL 16 连接串 |
| `REDIS_CONN_STRING` | Redis 连接串 |
| `SESSION_SECRET` / `CRYPTO_SECRET` | 至少 32 字节的高熵随机密钥 |

### 2. 编译并启动 Go 服务端

```bash
cd server
go build -o ./bin/beeftv-server .
go build -o ./bin/reference-validator ./cmd/reference-validator
./bin/beeftv-server
```

### 3. 安装并构建控制台前端

```bash
cd console
bun install --frozen-lockfile
bun test src
bun run build
```

构建产物默认输出至 `../dist/account-ui`（即仓库根目录下的 `dist/account-ui/`），供静态文件服务或 Nginx / Caddy 反向代理托管，并将 API 请求（`/api/*`、`/v1/*`）转发至 Go 服务端监听端口即可。

### 4. 运行测试与合规检查

```bash
# AGPL-3.0 许可、署名与仓库合规检查
./scripts/check-compliance.sh

# Go 服务端核心测试
cd server && go test . ./common ./pkg/imagefetch ./model ./router ./middleware ./relay/helper ./relay/common

# 控制台前端测试
cd console && bun test src
```

---

## 相关项目 / Related Projects

- **BeefTV 桌面工作台（开源客户端）**: [https://github.com/glanderness/BeefTV](https://github.com/glanderness/BeefTV)
- **BeefTV 插件生态**: [https://github.com/Sunnyender-org/beeftv-plugins](https://github.com/Sunnyender-org/beeftv-plugins)
- **上游项目 New API**: [https://github.com/QuantumNous/new-api](https://github.com/QuantumNous/new-api)

---

## 许可证 / License

Copyright (C) 2026 BeefTV Contributors  
Based on [New API](https://github.com/QuantumNous/new-api) Copyright (C) QuantumNous.

This program is free software: you can redistribute it and/or modify it under the terms of the **GNU Affero General Public License** as published by the Free Software Foundation, either version 3 of the License, or (at your option) any later version.

See [LICENSE](./LICENSE) and [NOTICE](./NOTICE) for full details.
