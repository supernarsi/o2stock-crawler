# O2Stock 服务器部署、发版与运维手册

本文档说明 `o2stock-crawler` 全部 6 个程序在 Linux（CentOS 7+ / Ubuntu / Debian）上的标准化部署结构、一键平滑发版、快速回滚及 `journalctl` 日志排障操作。

---

## 一、服务器目录规范

```text
/data/www/o2stock-crawler/                 # Git 源码目录
└── deploy/                                # 版本化发版与运维脚本

/app/o2stock/                              # 运行部署目录
├── configs/                               # 生产配置目录，独立于版本
│   └── .env                               # 权限 600，发版不覆盖
├── current -> /app/o2stock/release/<ver>  # 原子软链，始终指向当前生效版本
├── o2stock-api -> current/o2stock-api     # 顶层兼容软链（兼容旧 crontab / 旧 service 路径）
├── o2stock-crawler-ol2 -> current/o2stock-crawler-ol2
├── o2stock-crawler-tx -> current/o2stock-crawler-tx
├── o2stock-player-ipi -> current/o2stock-player-ipi
├── o2stock-player-extra -> current/o2stock-player-extra
├── nba-lineup -> current/nba-lineup
├── backup/                                # 首次迁移前自动备份的旧实体二进制
└── release/
    └── 20261227_120000_000000_v1.2.1_afbc23f/    # 不可变版本目录（默认自动保留最近 5 个版本）
        ├── o2stock-api
        ├── o2stock-crawler-ol2
        ├── o2stock-crawler-tx
        ├── o2stock-player-ipi
        ├── o2stock-player-extra
        ├── nba-lineup
        └── RELEASE_INFO                   # 版本元信息（version / commit / branch / build_time）
```

### 配置文件加载优先级

所有 6 个二进制均不再内嵌 `.env` 密钥，运行时按以下优先级加载配置（已设置的系统环境变量永远优先，不会被覆盖）：

1. 系统环境变量（含 systemd `EnvironmentFile=/app/o2stock/configs/.env`）
2. 环境变量 `ENV_FILE` 显式指定的路径
3. 部署程序按可执行文件的实际路径读取部署根目录下的 `configs/.env`。通过 `current` 或顶层软链启动时也使用同一文件。文件缺失或不可读会停止启动，避免误读旧配置或开发配置。
4. 本地开发读取当前工作目录的 `./.env`，找不到时尝试 `/app/o2stock/configs/.env`。

---

## 二、首次从旧方式平滑迁移（操作步骤）

### 第 1 步：拉取最新代码

```bash
cd /data/www/o2stock-crawler
git pull --ff-only
```

### 第 2 步：核对生产配置文件 `/app/o2stock/configs/.env`

发版脚本自动创建 `/app/o2stock/configs/`。已有 `configs/.env` 时保留原文件。首次初始化时，优先复制旧生产配置 `/app/o2stock/.env`，旧文件不存在时才从 `/data/www/o2stock-crawler/.env` 复制。新文件权限为 `600`。如果两处都没有配置，需先根据 `.env.example` 创建生产配置。

如启用了定时发版，请在首次迁移前暂停，避免旧脚本拉取新代码后直接切换版本。更新服务器源码后按第 3 步全量发布并同步 systemd，验证成功后再恢复定时发版。若 crontab、systemd 覆盖配置或其他启动脚本显式设置了 `ENV_FILE`，请移除旧路径或改为新路径。旧文件会留给历史版本回滚使用，后续修改只维护 `configs/.env`。跨迁移版本回滚前需检查旧配置是否仍适用。

请重点核对以下配置项。

- `DEBUG=false`（生产务必关闭；关闭后 `x-debug` 跳过签名自动失效）
- `JWT_SECRET` 与 `SIGNATURE_SECRET`（确保为强随机密钥，不要使用默认值）
- `LOG_LEVEL=info`、`LOG_SINK=auto`（默认自动直写 `journald`）

### 第 3 步：执行一键发版（首次强制构建全部 6 个组件并同步 systemd unit）

```bash
cd /data/www/o2stock-crawler
sudo ./deploy/deploy.sh -f --sync-systemd
```

该命令会自动完成：
1. 构建全部 6 个程序到 `/app/o2stock/release/<ver>/`
2. 备份 `/app/o2stock/` 原有旧实体二进制至 `/app/o2stock/backup/pre_release_<随机后缀>/`
3. 原子切换 `/app/o2stock/current` 及顶层兼容软链 `/app/o2stock/<app>`
4. 更新 `/etc/systemd/system/o2stock-api.service` 并 `systemctl daemon-reload`
5. 重启 `o2stock-api` 并自动探测 `/healthz`（同步、重启或探活失败会恢复切换前的版本、兼容路径及本次更改的 unit，请通过 journalctl 查看详情）

### 第 4 步（可选，整机仅配一次）：检查 `/etc/systemd/journald.conf`

`journald` 是整机共享的系统级守护进程，**无需为单个项目创建 `/etc/systemd/journald.conf.d/*.conf`**。直接在主机统一的 `/etc/systemd/journald.conf` 中设置即可（2C2G 多服务共用参考）：

```ini
[Journal]
Storage=persistent
Compress=yes
SystemMaxUse=300M
SystemMaxFileSize=32M
SystemKeepFree=1G
SystemMaxFiles=20
RuntimeMaxUse=32M
MaxRetentionSec=14day
```

修改后执行：

```bash
sudo systemctl restart systemd-journald
journalctl --disk-usage
```

### 第 5 步：验证服务与版本

```bash
/app/o2stock/current/o2stock-api --version
systemctl status o2stock-api
systemctl show o2stock-api -p EnvironmentFiles
curl -i http://127.0.0.1:8080/healthz
journalctl -u o2stock-api -n 30 --no-pager
```

### 第 6 步：收敛旧发版脚本与 crontab

1. 若有旧发版脚本（如 `/data/shell/o2stock_api_auto_build.sh`、`/data/shell/deploy_crawler_ol2.sh`），建议直接改为转发调用：
   ```bash
   #!/usr/bin/env bash
   exec /data/www/o2stock-crawler/deploy/deploy.sh "$@"
   ```
2. 现有 `crontab` 中 `/app/o2stock/o2stock-crawler-ol2` 等路径已通过顶层软链兼容，**无需立即修改即可正常运行**；后续可按需逐步统一改为 `/app/o2stock/current/<app>`（参考 `deploy/systemd/crontab.example`），并去掉无用的 `>> xxx.log` 重定向。

---

## 三、日常发版与回滚命令

### 版本选择与失败恢复

- 初次部署必须全量构建。单组件发布会复用其余二进制，只有六个组件都可执行时才允许切换。默认使用目标分支跟踪的 Git 远程，可用 `DEPLOY_GIT_REMOTE` 覆盖。
- 自动发版按当前版本各组件的提交判断是否需要构建。失败时下次会重试。人工回滚后，同一提交暂停自动发布，出现新提交或用 `-f` 强制发布即可恢复。
- 默认回滚只选择早于当前且有 `.verified` 标记的完整版本。旧版目录及 `--skip-restart` 生成的未验证版本只能显式指定。首次发布没有可回滚的历史目录时，失败会自动还原旧程序和软链。
- 正常发布 API 需要 systemctl 及 curl 或 wget。仅更新文件可显式使用 `--skip-restart`。部署与回滚共用一把锁。可在源码目录运行 `bash deploy/release_test.sh` 离线验证故障路径。
- API 默认监听 `127.0.0.1:8080`。非调试模式下，默认或示例 JWT 密钥会阻止启动，启用签名时签名密钥也需替换。上线前按实际赛季设置 `NBA_SEASON`，只在分析赛季需要单独指定时设置 `IPI_SEASON`。两者都省略时沿用 `2025-26`。

### 日常发版

```bash
# 拉取代码，有新提交才自动构建发布并重启 API
/data/www/o2stock-crawler/deploy/deploy.sh

# 强制重新构建并发布全部组件
/data/www/o2stock-crawler/deploy/deploy.sh -f

# 仅更新单个或多个组件（其余组件自动从 current 复用，保持 release 目录完整）
/data/www/o2stock-crawler/deploy/deploy.sh -f --only o2stock-api
/data/www/o2stock-crawler/deploy/deploy.sh -f --only o2stock-crawler-ol2,o2stock-crawler-tx

# 跳过 git pull，直接发布本地当前提交
/data/www/o2stock-crawler/deploy/deploy.sh --no-pull -f

# 修改 /app/o2stock/configs/.env 后，常驻 API 需手动重启生效（定时任务下次触发自动生效）
sudo systemctl restart o2stock-api
```

### 查看历史版本与一键回滚

```bash
# 查看所有可用历史版本
/data/www/o2stock-crawler/deploy/rollback.sh --list

# 自动回滚到上一个版本并重启探活
sudo /data/www/o2stock-crawler/deploy/rollback.sh

# 回滚到指定版本
sudo /data/www/o2stock-crawler/deploy/rollback.sh 20261227_120000_000000_v1.2.1_afbc23f
```

---

## 四、`journalctl` 日志查询速查

全仓 6 个程序均基于 `log/slog` 原生直写 systemd journald（`/run/systemd/journal/socket`），无论是 systemd 服务还是 crontab 定时任务，日志全部统一汇入 `journalctl`。

### 按组件查看

```bash
# API 服务实时日志
journalctl -u o2stock-api -f

# 各爬虫与离线任务（按 SYSLOG_IDENTIFIER 过滤）
journalctl -t o2stock-crawler-ol2 --since today
journalctl -t o2stock-crawler-tx -n 100
journalctl -t o2stock-player-ipi -n 100
journalctl -t o2stock-player-extra -n 100
journalctl -t nba-lineup --since "2 hours ago"
```

### 按级别、时间与结构化字段排障

```bash
# 查看今天全部 6 个程序的 Error 及以上日志
journalctl -t o2stock-api -t o2stock-crawler-ol2 -t o2stock-crawler-tx \
  -t o2stock-player-ipi -t o2stock-player-extra -t nba-lineup \
  -p err --since today

# 按请求追踪 ID 查整条链路（含 HTTP 日志、鉴权与慢 SQL/报错 SQL）
journalctl -u o2stock-api REQUEST_ID=9f3a1c2d4e5b6a70 -o cat

# 配合 jq 实时高亮/筛选 JSON 日志（与 hikemap-api 排障体验完全一致）
journalctl -t o2stock-api -f -o cat | jq .
journalctl -t o2stock-api --since today -o cat | jq 'select(.msg == "http_request" and .status >= 400)'
journalctl -t o2stock-api --since today -o cat | jq 'select(.msg == "http_request" and .latency_ms > 200)'

# 查看 GORM 慢 SQL（>200ms）与数据库错误
journalctl -u o2stock-api MODULE=gorm -p warning --since "24 hours ago"

# 查看价格通知模块日志
journalctl -t o2stock-crawler-ol2 MODULE=price_notify -n 50
```

---

## 五、Nginx 反向代理配置

仓库内置参考配置：[deploy/nginx/o2stock-api.themars.top.conf](./nginx/o2stock-api.themars.top.conf)（对应服务器路径 `/etc/nginx/sites-enabled/o2stock-api.themars.top.conf`）。

### 更新与重载命令

```bash
# 确保日志目录存在
sudo mkdir -p /data/log/nginx/o2stock

# 同步配置后务必先测试语法再重载
sudo cp /data/www/o2stock-crawler/deploy/nginx/o2stock-api.themars.top.conf \
  /etc/nginx/sites-enabled/o2stock-api.themars.top.conf
sudo nginx -t && sudo systemctl reload nginx
```

### 关键配置说明

1. **`client_max_body_size 2m`**：与后端 `SignatureMiddleware` / `DecodeJSONBody` 的 2MB 上限对齐，直接在边缘挡掉异常大包。
2. **`location ^~ /debug/ { return 404; }`**：公网层禁止访问调试接口，与后端 `DEBUG=true` 校验形成双保险。
3. **`proxy_set_header X-Request-Id $request_id`**：透传 Nginx 请求 ID 给 Go `RequestIDMiddleware`，便于串联 Nginx 日志与 `journalctl -u o2stock-api REQUEST_ID=...`。
4. **`X-Forwarded-For` 防伪造**：若服务器直连公网（前方无 CDN/SLB），设为 `proxy_set_header X-Forwarded-For $remote_addr;` 可防止客户端伪造请求头骗过 `ClientMiddleware`；若前方接入了 CDN/SLB，则使用 `$proxy_add_x_forwarded_for`。
5. **Nginx 自定义路径日志轮转（2C2G 必查）**：系统默认 `/etc/logrotate.d/nginx` 通常只轮转 `/var/log/nginx/*.log`，**不会**自动轮转 `/data/log/nginx/o2stock/*.log`！请确认已添加类似 `/etc/logrotate.d/nginx-custom`：
   ```text
   /data/log/nginx/*/*.log {
       daily
       missingok
       rotate 14
       compress
       delaycompress
       notifempty
       create 0640 nginx adm
       sharedscripts
       postrotate
           [ -s /run/nginx.pid ] && kill -USR1 $(cat /run/nginx.pid)
       endscript
   }
   ```

---

## 六、生产注意事项

1. **修改 `.env` 后的生效时机**：定时任务（`crawler-*`、`ipi`、`nba-lineup`）下次运行自动读取最新 `/app/o2stock/configs/.env`；常驻服务 `o2stock-api` 必须执行 `sudo systemctl restart o2stock-api` 后生效。
2. **回滚不回滚 `.env`**：`rollback.sh` 仅原子切回二进制版本目录，不改动 `/app/o2stock/configs/.env`；若版本间变更了环境变量格式，回滚前请核对 `.env`。
3. **权限与安全**：保持 `/app/o2stock/configs/.env` 权限为 `600`；发版完成后可清理源码目录 `/data/www/o2stock-crawler/.env` 中不再需要的明文副本（保留 `.env.example` 即可）。
4. **验证 `DEBUG=false`**：本次加固后，`x-debug` 跳过签名与 `/debug/wechat/breakeven` 仅在 `DEBUG=true` 时生效；若生产 `.env` 之前误保留了 `DEBUG=true`，务必改为 `false`。
5. **并发防踩踏**：`deploy.sh` 使用 `/tmp/o2stock-deploy.lock`（`flock`）互斥锁，若同时存在定时发版与人工发版，后者会直接提示退出，不会损坏 `current` 或 `release`。
