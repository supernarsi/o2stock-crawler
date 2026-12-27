# AGENTS.md - o2stock-crawler 开发指南

## 项目概述

这是一个使用 Go 1.25.0 实现的 NBA2K Online2 球员与道具价格抓取、IPI 评分、NBA 推荐阵容与 Web API 工具。项目采用分层架构（Controller → Service → Repository）。

---

## 1. 构建与测试命令

### 常用命令

```bash
# 安装依赖
go mod tidy

# 本地统一构建全部组件到 ./dist（不内嵌 .env）
./deploy/build.sh

# 仅构建单个组件
./deploy/build.sh --only o2stock-api

# 服务器一键版本化发版（/app/o2stock/release/ + /app/o2stock/configs/.env）
sudo ./deploy/deploy.sh -f

# 运行各程序
go run ./cmd/o2stock-api
go run ./cmd/o2stock-crawler-ol2 run-once
go run ./cmd/o2stock-crawler-ol2 loop 1h
go run ./cmd/o2stock-crawler-tx tx-nba
go run ./cmd/o2stock-player-ipi
go run ./cmd/o2stock-player-extra sync
go run ./cmd/nba-lineup recommend
```

### 测试命令

```bash
# 运行所有测试
go test ./...

# 跳过需要数据库的测试（短模式）
go test -short ./...

# 运行特定包的测试
go test -v ./internal/logger/... ./internal/config/... ./internal/middleware/... ./internal/controller/... ./internal/service/...
```

### 代码检查

```bash
# 格式化代码（必须执行）
gofmt -w .

# 静态检查与编译检查
go vet ./...
go build ./...
GOOS=linux GOARCH=amd64 go build ./...
```

---

## 2. 代码风格指南

### 基本原则

- 使用 **简体中文** 回复（除非用户明确要求其他语言）
- Prefer **small, reviewable diffs**；避免 drive-by refactors
- Keep **public APIs stable**：避免重命名导出标识符
- 若变更行为，在可行时添加或更新 **tests**

### 格式化与命名

- 代码必须保持 `gofmt` 清洁；Prefer early returns；保持函数小而可读
- import 分组用空行分隔（标准库、项目内包、第三方库）
- **变量/函数**：camelCase；**结构体/接口**：PascalCase；**缩写词保持一致**（`API`、`ID`、`URL`、`IPI`、`NBA`）

### 错误处理与 Context

- 使用 `fmt.Errorf("do X: %w", err)` 包装错误；优先使用 sentinel errors 或 `errors.Is/As`
- Return errors up the stack；避免在非入口处 `log.Fatal*` / `os.Exit`
- 避免向客户端泄露内部错误详情；服务端通过 `slog.ErrorContext` 记录脱敏后的真实错误，响应返回 sanitized messages
- Service/Repository/外部 HTTP 调用必须传递 `context.Context` 并设置明确超时

### 日志规范（`log/slog` + `journalctl`）

- 禁止新增裸 `log.Printf` / `log.Println` / `log.Fatalf`；统一使用标准库 `log/slog`（入口调用 `logger.Init(logger.LoadConfigFromEnv(appName, version.Version))`）
- 优先使用 `slog.InfoContext` / `slog.WarnContext` / `slog.ErrorContext` / `slog.DebugContext`，并附带 `slog.String("module", "...")` 及结构化键值
- 严禁记录敏感字段（密码、JWT/签名密钥、完整 OpenID/AccessToken、HMAC 签名原始串）；必要时使用 `logger.MaskSecret` 脱敏

### 数据库 / Gorm

- Repository 方法放在 `internal/db/repositories/*`
- 保持查询 explicit；列表查询注意省略大字段（如 `Omit("detail_json")`）
- 使用事务处理必须原子的多步写入；更新时注意零值覆盖问题
- GORM 日志已统一接入 `internal/db/gorm_logger.go`（慢 SQL >200ms 记 Warn、真实错误记 Error）

### 测试规范

- 使用 table-driven tests；保持 deterministic，避免真实网络调用
- **数据库操作测试**：写入/修改/删除必须使用 mock，不要真实执行数据库变更；查询操作可按需跳过（`-short`）

### API / HTTP

- 使用 `middleware.Router` 注册路由与显式 HTTP 方法常量
- 全局中间件顺序：`Recovery -> RequestID -> Client -> CORS -> Logging -> Signature -> Auth/OptionalAuth`
- 返回一致的 JSON 错误 payloads：使用 `api.Error(...)` 与正确的 HTTP 状态码（`401`、`403`、`405`、`413`、`500`）

### 项目结构

```text
cmd/                    # 6 个可执行程序入口
internal/
  config/               # 统一运行时 .env 加载与配置
  logger/               # slog + Linux journald 原生日志
  version/              # 构建版本信息
  controller/           # HTTP 层
  service/              # 业务逻辑层
  db/repositories/      # 数据访问层
  middleware/           # 中间件
  crawler/              # 外部数据抓取客户端
  wechat/               # 微信 API 客户端
  consts/ dto/ entity/ model/ utils/
api/                    # API 公共契约
deploy/                 # 构建、发版、回滚脚本与 systemd 配置
docs/                   # 需求/设计/技术文档（外部软链）
```

### 配置与安全

- **禁止提交** `.env` 或任何 secrets；**禁止将 `.env` 内嵌进二进制**
- 生产统一读取 `/app/o2stock/configs/.env`（权限 `600`），本地开发读取 `./.env`
- 临时构建产物（如 `./dist` 或单测临时文件）使用后删除

---

## 3. 开发注意事项

- 兼容 `go.mod`（Go 1.25.0）和现有依赖，不引入非必要第三方依赖
- 新增/修改接口优先补齐对应 controller/service/repo 分层与回归测试
