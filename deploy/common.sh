#!/usr/bin/env bash
# deploy/common.sh - 发版脚本公共常量与工具函数

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="${PROJECT_DIR:-$(cd "${SCRIPT_DIR}/.." && pwd)}"

DEPLOY_ROOT="${DEPLOY_ROOT:-/app/o2stock}"
RELEASE_ROOT="${DEPLOY_ROOT}/release"
CURRENT_LINK="${DEPLOY_ROOT}/current"
BACKUP_ROOT="${DEPLOY_ROOT}/backup"
ENV_FILE_PATH="${DEPLOY_ROOT}/.env"
API_SERVICE_NAME="${API_SERVICE_NAME:-o2stock-api}"
KEEP_RELEASES="${KEEP_RELEASES:-5}"

ALL_APPS=(
  "o2stock-api"
  "o2stock-crawler-ol2"
  "o2stock-crawler-tx"
  "o2stock-player-ipi"
  "o2stock-player-extra"
  "nba-lineup"
)

log_info() {
  printf '[%s] [INFO] %s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$*"
}

log_warn() {
  printf '[%s] [WARN] %s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$*" >&2
}

log_error() {
  printf '[%s] [ERROR] %s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$*" >&2
}

is_valid_app() {
  local target="$1"
  local app
  for app in "${ALL_APPS[@]}"; do
    if [[ "$app" == "$target" ]]; then
      return 0
    fi
  done
  return 1
}

# 原子更新软链接（Linux 下使用 mv -Tf 原子替换；macOS 等非 GNU 环境回退 ln -sfn）
atomic_symlink() {
  local target="$1"
  local link_path="$2"
  local link_dir tmp_link
  link_dir="$(dirname "$link_path")"
  tmp_link="${link_dir}/.$(basename "$link_path").tmp.$$"

  ln -sfn "$target" "$tmp_link"
  if mv -Tf "$tmp_link" "$link_path" 2>/dev/null; then
    return 0
  fi
  rm -f "$tmp_link"
  ln -sfn "$target" "$link_path"
}

# 安全读取 .env 中指定 KEY 的值（不 source 执行，避免副作用；兼容 CRLF 与行尾空白）
read_env_value() {
  local env_file="$1"
  local key="$2"
  [[ -f "$env_file" ]] || return 0
  local line
  line="$(grep -E "^[[:space:]]*${key}=" "$env_file" | tail -n 1 || true)"
  [[ -n "$line" ]] || return 0
  local val="${line#*=}"
  val="${val%$'\r'}"
  val="${val%%#*}"
  # 去除首尾空白
  val="${val#"${val%%[![:space:]]*}"}"
  val="${val%"${val##*[![:space:]]}"}"
  val="${val%\"}"
  val="${val#\"}"
  val="${val%\'}"
  val="${val#\'}"
  printf '%s' "$val"
}

# 探测 o2stock-api /healthz 就绪状态
healthcheck_api() {
  local env_file="$1"
  local timeout_sec="${2:-15}"
  local addr host port url
  addr="$(read_env_value "$env_file" "API_ADDR")"
  [[ -n "$addr" ]] || addr="127.0.0.1:8080"

  if [[ "$addr" == :* ]]; then
    host="127.0.0.1"
    port="${addr#:}"
  else
    host="${addr%:*}"
    port="${addr##*:}"
    if [[ "$host" == "0.0.0.0" || -z "$host" ]]; then
      host="127.0.0.1"
    fi
  fi

  url="http://${host}:${port}/healthz"
  log_info "执行 API 健康检查: ${url} (超时 ${timeout_sec}s)"

  local i
  for ((i = 1; i <= timeout_sec; i++)); do
    if command -v curl >/dev/null 2>&1; then
      if curl -fsS --max-time 2 "$url" >/dev/null 2>&1; then
        log_info "API 健康检查通过 (${i}s)"
        return 0
      fi
    elif command -v wget >/dev/null 2>&1; then
      if wget -qO- --timeout=2 "$url" >/dev/null 2>&1; then
        log_info "API 健康检查通过 (${i}s)"
        return 0
      fi
    else
      log_warn "未检测到 curl 或 wget，跳过 HTTP 探活"
      return 0
    fi
    sleep 1
  done

  log_error "API 健康检查超时失败: ${url}"
  return 1
}

ensure_go_in_path() {
  if command -v go >/dev/null 2>&1; then
    return 0
  fi
  # 非交互 shell（如 cron）下安全加载系统 PATH
  if [[ -f /etc/profile ]]; then
    set +u
    # shellcheck disable=SC1091
    source /etc/profile >/dev/null 2>&1 || true
    set -u
  fi
  export PATH="/usr/local/go/bin:${HOME}/go/bin:${PATH}"
  if ! command -v go >/dev/null 2>&1; then
    log_error "未找到 go 命令，请检查 PATH 配置"
    return 1
  fi
}
