# O2Stock-Crawler

一个使用 Go 1.25 实现的 NBA2K Online2 球员与道具价格抓取、IPI 投资潜力评分、NBA 今日推荐阵容计算与 HTTP API 服务。

## 功能与组件概览

项目采用分层架构（`Controller -> Service -> Repository`），`cmd/` 下包含 6 个独立可执行程序：

| 组件 | 路径 | 用途 |
| --- | --- | --- |
| `o2stock-api` | `cmd/o2stock-api` | 常驻 HTTP API 服务（球员/道具行情、持仓与收藏、IPI 排行、NBA 阵容推荐与订阅） |
| `o2stock-crawler-ol2` | `cmd/o2stock-crawler-ol2` | OL2 球员与道具价格抓取、涨跌幅/战力同步及微信回本/盈利订阅通知 |
| `o2stock-crawler-tx` | `cmd/o2stock-crawler-tx` | 腾讯体育 NBA 每日比赛统计、赛季场均与球员年龄同步 |
| `o2stock-player-ipi` | `cmd/o2stock-player-ipi` | IPI 球员投资潜力指数批量计算与持久化 |
| `o2stock-player-extra` | `cmd/o2stock-player-extra` | 球员扩展属性、徽章同步及 `detail_json` 导入 |
| `nba-lineup` | `cmd/nba-lineup` | NBA 官方赛程拉取、伤病报告抓取、AI 推荐阵容求解、历史回测与每日订阅推送 |

## 项目结构

```text
cmd/                        # 6 个可执行程序入口
internal/
  config/                   # 统一运行时 .env 加载、IPI 与微信配置
  consts/                   # 业务常量定义
  controller/               # HTTP 控制器、参数校验与鉴权中间件
  crawler/                  # OL2 / 腾讯 NBA / NBA 官方赛程 / ESPN 伤病客户端
  db/                       # MySQL 连接池、GORM slog 日志适配器与 repositories/
  dto/                      # 接口传输对象
  entity/                   # GORM 实体模型
  logger/                   # 基于 log/slog 的统一日志模块（原生对接 Linux journald/journalctl）
  middleware/               # Recovery / RequestID / Client / CORS / Logging / Signature / Router
  model/                    # IPI 等计算模型结构
  service/                  # 核心业务逻辑层
  utils/                    # 公共工具函数
  version/                  # 构建版本元信息（由 -ldflags 注入）
  wechat/                   # 微信小程序登录与订阅消息客户端
api/                        # API 请求/响应契约
deploy/                     # 服务器构建、版本化发版、回滚脚本与 systemd 配置
```

## 快速开始（本地开发）

### 环境要求

- Go 1.25.0+
- MySQL 8.0+

### 1. 准备配置

```bash
cp .env.example .env
# 填写数据库连接、OL2 接口和微信配置。非调试模式须替换 JWT_SECRET 和启用签名时的 SIGNATURE_SECRET
```

### 2. 安装依赖并运行

```bash
go mod tidy

# 启动 API 服务（API_ADDR 默认 127.0.0.1:8080）
go run ./cmd/o2stock-api

# 抓取 OL2 球员与道具数据（一次性 / 仅道具 / 循环模式）
go run ./cmd/o2stock-crawler-ol2 run-once
go run ./cmd/o2stock-crawler-ol2 item
go run ./cmd/o2stock-crawler-ol2 loop 1h

# 抓取腾讯 NBA 数据
go run ./cmd/o2stock-crawler-tx tx-nba

# 批量计算 IPI
go run ./cmd/o2stock-player-ipi

# NBA 推荐阵容 / 回测 / 推送
go run ./cmd/nba-lineup recommend
go run ./cmd/nba-lineup backtest 2026-03-04
go run ./cmd/nba-lineup notify

# 球员扩展信息与徽章同步
go run ./cmd/o2stock-player-extra sync
```

### 3. 测试与静态检查

```bash
gofmt -w .
go vet ./...
go test ./...
go test -race -shuffle=on -count=3 ./...
bash deploy/release_test.sh
```

## 日志系统（`journalctl`）

全仓统一使用标准库 `log/slog` + `internal/logger`：
- **Linux 生产环境**：默认直写 `/run/systemd/journal/socket`，自动携带 `PRIORITY`（支持 `-p err` / `-p warning`）、`SYSLOG_IDENTIFIER`（各程序名）、`REQUEST_ID`、`MODULE` 等结构化字段；无论是 systemd 服务还是 crontab 定时任务均可通过 `journalctl` 统一检索。
- **本地开发（macOS / TTY）**：自动输出可读的终端结构化日志（支持 `LOG_LEVEL`、`LOG_SINK=auto|journald|stdout`、`LOG_FORMAT=text|json`）。

常用查询示例：

```bash
journalctl -u o2stock-api -f
journalctl -t o2stock-crawler-ol2 --since today
journalctl -t o2stock-api -t o2stock-crawler-ol2 -p err --since today
```

## 构建与生产发版

生产服务器固定部署在 `/app/o2stock/`，运行时配置独立存放在 `/app/o2stock/configs/.env`，历史版本存放在 `/app/o2stock/release/` 并通过 `/app/o2stock/current` 原子切换（带健康检查与失败自动回滚）。

```bash
# 本地构建全部组件至 ./dist（不内嵌 .env）
./deploy/build.sh

# 首次迁移至 configs/.env 时，先更新服务器源码，再全量发版并同步 systemd
sudo ./deploy/deploy.sh -f --sync-systemd

# 服务器一键发版（拉取代码 -> 构建到 release/<ver> -> 原子切换 -> 重启 API 并探活）
sudo ./deploy/deploy.sh -f

# 查看历史版本 / 一键回滚
./deploy/rollback.sh --list
sudo ./deploy/rollback.sh
```

完整首次迁移、systemd 安装、crontab 示例与运维注意事项请见 [deploy/README.md](deploy/README.md)。

## Maintainer

Maintained by @supernarsi.
