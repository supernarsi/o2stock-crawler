# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with this repository.

## 项目概述

O2Stock-Crawler 是使用 Go 1.25.0 实现的 NBA2K Online2 球员/道具价格抓取、IPI 投资潜力评分、NBA 今日推荐阵容计算与 HTTP API 服务。

## 常用命令

### 构建与发版

```bash
go mod tidy

# 本地构建全部 6 个组件到 ./dist（不内嵌 .env）
./deploy/build.sh
./deploy/build.sh --only o2stock-api

# 服务器一键版本化发版（/app/o2stock/release/ + /app/o2stock/configs/.env）
sudo ./deploy/deploy.sh -f

# 查看历史版本与回滚
./deploy/rollback.sh --list
sudo ./deploy/rollback.sh
```

### 运行各程序

```bash
go run ./cmd/o2stock-api                  # HTTP API 服务
go run ./cmd/o2stock-crawler-ol2 run-once # OL2 球员与道具价格抓取
go run ./cmd/o2stock-crawler-tx tx-nba    # 腾讯 NBA 数据抓取
go run ./cmd/o2stock-player-ipi           # IPI 评分批量计算
go run ./cmd/o2stock-player-extra sync    # 球员扩展信息与徽章同步
go run ./cmd/nba-lineup recommend         # NBA 推荐阵容计算
```

### 测试与静态检查

```bash
gofmt -w .
go vet ./...
go test -short ./...
GOOS=linux GOARCH=amd64 go build ./...
```

## 架构概览

```text
cmd/                          # 6 个程序入口（仅做配置/日志装配、信号监听与启动）
internal/
  config/                     # 统一运行时 .env 加载、IPI & 微信配置
  logger/                     # 基于 log/slog 的统一日志（Linux 原生直写 journald socket）
  version/                    # 构建版本信息（-ldflags 注入）
  controller/                 # HTTP 层（路由、参数校验、鉴权、响应）
  service/                    # 业务逻辑层
  db/                         # DB 连接池、GORM slog 适配器与 repositories/
  middleware/                 # Recovery -> RequestID -> Client -> CORS -> Logging -> Signature
  crawler/                    # OL2 / 腾讯 NBA / NBA 赛程 / ESPN 伤病客户端
  wechat/                     # 微信登录与订阅消息客户端
  entity/ dto/ consts/ model/ utils/
api/                          # API 契约定义
deploy/                       # 构建、发版、回滚脚本、systemd unit 与运维手册
```

## 配置与环境变量

程序统一调用 `config.LoadEnv()` 加载运行时配置（不再内嵌 `.env`），优先级：
系统环境变量优先，其次为显式指定的 `ENV_FILE`。部署程序默认只读 `/app/o2stock/configs/.env`，本地开发优先读取 `./.env`。

核心环境变量（完整清单见 `.env.example`）：
- **运行与日志**：`DEBUG`, `API_ADDR`, `LOG_LEVEL`, `LOG_SINK`, `LOG_FORMAT`, `LOG_ADD_SOURCE`, `ENV_FILE`
- **数据库**：`DB_HOST`, `DB_PORT`, `DB_USER`, `DB_PASS`, `DB_NAME`
- **鉴权与签名**：`JWT_SECRET`, `ENABLE_SIGNATURE`, `SIGNATURE_SECRET`, `SIGNATURE_DEBUG_KEY`
- **微信**：`WX_APP_ID`, `WX_APP_SECRET`, `WX_SUBSCRIBE_TEMPLATE_ID`, `WX_LINEUP_SUBSCRIBE_TEMPLATE_ID`
- **OL2 & 腾讯 NBA**：`OL2_OPENID`, `OL2_ACCESS_TOKEN`, `OL2_BASE_URL`, `OL2_ITEM_LIST_URL`, `TX_NBA_*`, `NBA_SEASON`

## 日志与运维

- 全仓统一使用 `log/slog`（禁止新增裸 `log.Print*` / `log.Fatal*`）
- Linux 生产环境通过 `journalctl -u o2stock-api -f` 与 `journalctl -t <app>` 查看所有服务与定时任务日志
- 详细部署、迁移、回滚手册见 `deploy/README.md`

## 重要约定

- **Go 版本**：`go 1.25.0`（不引入非必要第三方依赖）
- **测试规范**：数据库写入/修改/删除操作必须使用 mock
- **安全约束**：禁止提交 `.env` 或打印密钥/明文 OpenID/签名串到日志
- **回复语言**：默认使用简体中文
