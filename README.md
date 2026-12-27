# O2Stock-Crawler

A Go 1.25 backend suite for NBA2K Online2 player & item market price crawling, IPI (Investment Potential Index) scoring, daily NBA AI lineup recommendation, and HTTP Web APIs.

> 中文文档请查看 [README_zh.md](README_zh.md)；服务器发版与运维手册请查看 [deploy/README.md](deploy/README.md)。

## Binaries Overview

The repository follows a layered architecture (`Controller -> Service -> Repository`) with 6 binaries under `cmd/`:

| Binary | Entrypoint | Purpose |
| --- | --- | --- |
| `o2stock-api` | `cmd/o2stock-api` | Long-running HTTP API server (players/items, holdings, favorites, IPI ranking, NBA lineups & subscriptions) |
| `o2stock-crawler-ol2` | `cmd/o2stock-crawler-ol2` | OL2 player & item price crawler, price change & power sync, WeChat price alerts |
| `o2stock-crawler-tx` | `cmd/o2stock-crawler-tx` | Tencent Sports NBA daily game stats, season averages, and player age sync |
| `o2stock-player-ipi` | `cmd/o2stock-player-ipi` | Batch IPI score calculation and persistence |
| `o2stock-player-extra` | `cmd/o2stock-player-extra` | Player extra attributes, badges sync, and `detail_json` import |
| `nba-lineup` | `cmd/nba-lineup` | Official NBA schedule/injury ingestion, AI lineup optimization, backtesting, and daily notifications |

## Architecture

```text
cmd/                        # 6 executable entrypoints
internal/
  config/                   # Runtime .env loader, IPI & WeChat config
  consts/                   # Shared domain constants
  controller/               # HTTP handlers, validation, JWT auth middleware
  crawler/                  # OL2 / Tencent NBA / NBA Schedule / ESPN Injury clients
  db/                       # MySQL pool, GORM slog logger adapter, repositories/
  dto/                      # API data transfer objects
  entity/                   # GORM database models
  logger/                   # log/slog + native Linux systemd journald writer
  middleware/               # Recovery / RequestID / Client / CORS / Logging / Signature / Router
  model/                    # IPI scoring models
  service/                  # Core business logic
  utils/                    # Shared utilities
  version/                  # Build metadata injected via -ldflags
  wechat/                   # WeChat mini-program login & subscribe message client
api/                        # Public API response & request contracts
deploy/                     # Build, versioned release, rollback scripts & systemd unit
```

## Local Development

### Prerequisites

- Go 1.25.0+
- MySQL 8.0+

### Setup & Run

```bash
cp .env.example .env
go mod tidy

# Set DB credentials and replace JWT_SECRET and SIGNATURE_SECRET in .env before starting.
# Run API server on 127.0.0.1:8080 by default
go run ./cmd/o2stock-api

# Run crawlers / jobs
go run ./cmd/o2stock-crawler-ol2 run-once
go run ./cmd/o2stock-crawler-tx tx-nba
go run ./cmd/o2stock-player-ipi
go run ./cmd/nba-lineup recommend
go run ./cmd/o2stock-player-extra sync
```

### Checks & Tests

```bash
gofmt -w .
go vet ./...
go test ./...
go test -race -shuffle=on -count=3 ./...
bash deploy/release_test.sh
```

## Logging (`journalctl`)

All components use Go's `log/slog` via `internal/logger`:
- On Linux with systemd, logs are sent natively to `/run/systemd/journal/socket` with syslog `PRIORITY`, `SYSLOG_IDENTIFIER` (binary name), `REQUEST_ID`, and structured fields—covering both systemd services and crontab jobs.
- On macOS or non-systemd environments, logs fall back cleanly to structured stdout/stderr (`LOG_LEVEL`, `LOG_SINK=auto|journald|stdout`, `LOG_FORMAT=text|json`).

```bash
journalctl -u o2stock-api -f
journalctl -t o2stock-crawler-ol2 --since today
```

## Build & Deployment

Production binaries are deployed under `/app/o2stock/` with runtime config at `/app/o2stock/configs/.env`, immutable releases under `/app/o2stock/release/`, and atomic cutover via `/app/o2stock/current`:

```bash
# Local build to ./dist (never embeds .env secrets)
./deploy/build.sh

# First migration to configs/.env after updating the checkout
sudo ./deploy/deploy.sh -f --sync-systemd

# Server one-click versioned deploy with healthcheck & auto-rollback
sudo ./deploy/deploy.sh -f

# List releases / rollback
./deploy/rollback.sh --list
sudo ./deploy/rollback.sh
```

See [deploy/README.md](deploy/README.md) for full server migration, systemd installation, and troubleshooting instructions.
