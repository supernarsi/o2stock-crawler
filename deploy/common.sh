#!/usr/bin/env bash
# deploy/common.sh - 发版脚本公共常量与工具函数

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="${PROJECT_DIR:-$(cd "${SCRIPT_DIR}/.." && pwd)}"

DEPLOY_ROOT="${DEPLOY_ROOT:-/app/o2stock}"
RELEASE_ROOT="${DEPLOY_ROOT}/release"
CURRENT_LINK="${DEPLOY_ROOT}/current"
BACKUP_ROOT="${DEPLOY_ROOT}/backup"
CONFIG_DIR="${DEPLOY_ROOT}/configs"
ENV_FILE_PATH="${CONFIG_DIR}/.env"
LEGACY_ENV_FILE="${DEPLOY_ROOT}/.env"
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

# 首次迁移优先使用旧生产配置。保留原件供旧版本回滚，不覆盖已有配置。
prepare_deploy_env() {
  local src tmp
  mkdir -p "$CONFIG_DIR"
  if [[ -f "$ENV_FILE_PATH" ]]; then
    return 0
  fi
  if [[ -e "$ENV_FILE_PATH" || -L "$ENV_FILE_PATH" ]]; then
    log_error "配置路径异常: $ENV_FILE_PATH"
    return 1
  fi
  if [[ -f "$LEGACY_ENV_FILE" ]]; then
    src="$LEGACY_ENV_FILE"
  elif [[ -f "$PROJECT_DIR/.env" ]]; then
    src="$PROJECT_DIR/.env"
  else
    log_error "请先基于 .env.example 创建 $ENV_FILE_PATH 并设置权限 600"
    return 1
  fi

  # 在同一目录准备好完整文件，再以硬链接发布，目标已存在时不会覆盖。
  tmp="$(mktemp "$CONFIG_DIR/.env.XXXXXXXX")"
  if ! install -m 0600 "$src" "$tmp" || ! ln "$tmp" "$ENV_FILE_PATH"; then
    rm -f "$tmp"
    log_error "初始化 $ENV_FILE_PATH 失败"
    return 1
  fi
  rm -f "$tmp"
  log_info "已从 $src 初始化 ${ENV_FILE_PATH}（权限 600）"
}

uses_legacy_unit() {
  [[ -f "$UNIT_DST" ]] && grep -Eq '^[[:space:]]*EnvironmentFile[[:space:]]*=[[:space:]]*-?/app/o2stock/\.env[[:space:]]*$' "$UNIT_DST"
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

  ln -sfn "$target" "$tmp_link" || return 1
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
  local env_file="$ENV_FILE_PATH"
  # 迁移失败恢复旧 unit 或迁移前手动回滚时，探测旧服务的实际端口。
  if uses_legacy_unit; then env_file="$LEGACY_ENV_FILE"; fi
  local timeout_sec="${1:-15}"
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
      log_error "未检测到 curl 或 wget，无法探活"
      return 1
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

UNIT_DST="${SYSTEMD_UNIT_DIR:-/etc/systemd/system}/${API_SERVICE_NAME}.service"
ROLLBACK_HOLD="${DEPLOY_ROOT}/.rollback-hold"

# 发版与回滚必须使用同一把锁。
unlock_release() {
  if [[ -n "${LOCK_DIR:-}" ]]; then rmdir "$LOCK_DIR"; fi
}

lock_release() {
  LOCK_DIR=""
  local lock="${DEPLOY_LOCK_FILE:-/tmp/o2stock-deploy.lock}"
  if command -v flock >/dev/null 2>&1; then
    exec 9>"$lock"
    flock -n 9 || { log_error "发版或回滚正在进行"; exit 1; }
  else
    mkdir "$lock.d" || { log_error "无法获取发布锁 $lock.d"; exit 1; }
    LOCK_DIR="$lock.d"
    trap unlock_release EXIT
  fi
}

complete_release() {
  local dir="$1" app
  [[ -f "$dir/RELEASE_INFO" ]] || return 1
  for app in "${ALL_APPS[@]}"; do
    [[ -f "$dir/$app" && -x "$dir/$app" && ! -L "$dir/$app" ]] || return 1
  done
}

# 调用方在独立子 shell 内执行 activate_release，任何失败都由 EXIT 统一恢复。
restore_release() {
  local app failed=0
  log_warn "切换未完成，恢复本次操作前的文件和服务"
  if [[ -L "$backup/current" ]]; then
    atomic_symlink "$(readlink "$backup/current")" "$CURRENT_LINK" || failed=1
  else
    rm -f "$CURRENT_LINK" || failed=1
  fi
  for app in "${ALL_APPS[@]}"; do
    if [[ -L "$backup/$app" ]]; then
      atomic_symlink "$(readlink "$backup/$app")" "$DEPLOY_ROOT/$app" || failed=1
    elif [[ -f "$backup/$app" ]]; then
      rm -f "$DEPLOY_ROOT/$app" && cp -a "$backup/$app" "$DEPLOY_ROOT/$app" || failed=1
    else
      rm -f "$DEPLOY_ROOT/$app" || failed=1
    fi
  done

  if [[ "$unit_changed" == true ]]; then
    if [[ "$was_enabled" == false ]]; then
      systemctl disable "$API_SERVICE_NAME" || failed=1
    fi
    if [[ "$had_unit" == false ]]; then
      systemctl stop "$API_SERVICE_NAME" || failed=1
    fi
    rm -f "$UNIT_DST" || failed=1
    if [[ -e "$backup/unit" || -L "$backup/unit" ]]; then
      cp -a "$backup/unit" "$UNIT_DST" || failed=1
    fi
    systemctl daemon-reload || failed=1
    if [[ "$was_enabled" == true ]]; then
      systemctl enable "$API_SERVICE_NAME" || failed=1
    fi
  fi
  if [[ "$restart_attempted" == true && "$had_unit" == true ]]; then
    if [[ "$was_active" == true ]]; then
      systemctl restart "$API_SERVICE_NAME" && healthcheck_api 15 || failed=1
    else
      systemctl stop "$API_SERVICE_NAME" || failed=1
    fi
  fi
  if [[ "$failed" != 0 ]]; then
    log_error "恢复或探活失败，请立即检查服务，备份位于 $backup"
  else
    rm -rf "$backup"
    log_warn "已恢复切换前状态"
  fi
}

activate_release() (
  set -e
  local target="$1" restart="$2" sync_unit="$3" mode="$4"
  local app backup had_unit=false was_enabled=false unit_changed=false restart_attempted=false was_active=false
  local verified=false keep_backup=false
  complete_release "$target" || { log_error "目标版本不完整"; exit 1; }
  if [[ -e "$CURRENT_LINK" && ! -L "$CURRENT_LINK" ]]; then
    log_error "current 必须是软链接"
    exit 1
  fi
  if [[ "$restart" == true || "$sync_unit" == true ]]; then
    command -v systemctl >/dev/null || { log_error "缺少 systemctl，文件发布请显式指定 --skip-restart"; exit 1; }
    local units
    units="$(systemctl list-unit-files "${API_SERVICE_NAME}.service" --no-legend)"
    if [[ "$units" == *"${API_SERVICE_NAME}.service"* ]]; then
      had_unit=true
      if systemctl is-active --quiet "$API_SERVICE_NAME"; then was_active=true; fi
    elif [[ "$sync_unit" != true ]]; then
      log_error "未安装服务，请先使用 --sync-systemd"
      exit 1
    fi
  elif [[ "$mode" == deploy && "$SKIP_RESTART" == false && -f "$CURRENT_LINK/.verified" ]]; then
    # 仅更新离线任务，API 沿用上次验证通过的二进制。
    verified=true
  fi

  mkdir -p "$BACKUP_ROOT"
  backup="$(mktemp -d "$BACKUP_ROOT/pre_release_XXXXXXXX")"
  if [[ -L "$CURRENT_LINK" ]]; then cp -a "$CURRENT_LINK" "$backup/current"; fi
  for app in "${ALL_APPS[@]}"; do
    if [[ -L "$DEPLOY_ROOT/$app" || -f "$DEPLOY_ROOT/$app" ]]; then
      cp -a "$DEPLOY_ROOT/$app" "$backup/$app"
      if [[ ! -L "$DEPLOY_ROOT/$app" ]]; then keep_backup=true; fi
    elif [[ -e "$DEPLOY_ROOT/$app" ]]; then
      log_error "拒绝覆盖异常路径 $DEPLOY_ROOT/$app"
      exit 1
    fi
  done
  if [[ "$sync_unit" == true ]]; then
    if [[ -e "$UNIT_DST" || -L "$UNIT_DST" ]]; then cp -a "$UNIT_DST" "$backup/unit"; fi
    if systemctl is-enabled --quiet "$API_SERVICE_NAME"; then was_enabled=true; fi
  fi

  trap 'rc=$?; trap - EXIT; set +e; restore_release; exit "$rc"' EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM HUP
  atomic_symlink "$target" "$CURRENT_LINK"
  for app in "${ALL_APPS[@]}"; do
    atomic_symlink "current/$app" "$DEPLOY_ROOT/$app"
  done
  if [[ "$sync_unit" == true ]]; then
    unit_changed=true
    "${SCRIPT_DIR}/install-systemd.sh" --no-restart
  fi
  if [[ "$restart" == true ]]; then
    restart_attempted=true
    systemctl restart "$API_SERVICE_NAME"
    healthcheck_api 15
    verified=true
  fi
  if [[ "$mode" == rollback ]]; then
    # 防止下一次定时发版立即覆盖人工回滚。新提交或 -f 可解除。
    git -C "$PROJECT_DIR" rev-parse HEAD > "$backup/hold" 2>/dev/null || echo unknown > "$backup/hold"
    mv -f "$backup/hold" "$ROLLBACK_HOLD"
  else
    rm -f "$ROLLBACK_HOLD"
    if [[ "$verified" == true ]]; then
      mv "$target/.pending" "$target/.verified"
    else
      mv "$target/.pending" "$target/.unverified"
    fi
  fi
  trap - EXIT INT TERM HUP
  if [[ "$keep_backup" == true ]]; then
    log_info "旧实体程序已备份至 $backup"
  else
    rm -rf "$backup"
  fi
)
