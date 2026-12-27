#!/usr/bin/env bash
# deploy/deploy.sh - 服务器一键版本化发版脚本
#
# 目录规范:
#   /app/o2stock/.env                        运行时配置（独立于版本，绝不覆盖）
#   /app/o2stock/release/<version_id>/       不可变历史版本目录
#   /app/o2stock/current -> release/<ver>    原子软链，指向当前生效版本
#   /app/o2stock/<app>   -> current/<app>    顶层兼容软链（保障旧 crontab/unit 零改动过渡）
#
# 用法:
#   ./deploy/deploy.sh [-f] [--no-pull] [--branch main] [--only app1,app2] [--keep 5] [--skip-restart] [--sync-systemd]

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=deploy/common.sh
source "${SCRIPT_DIR}/common.sh"

FORCE_UPDATE=false
NO_PULL=false
GIT_BRANCH="main"
ONLY_APPS=""
SKIP_RESTART=false
SYNC_SYSTEMD=false
LOCK_FILE="${DEPLOY_LOCK_FILE:-/tmp/o2stock-deploy.lock}"

usage() {
  cat <<EOF
用法: $0 [选项]

选项:
  -f, --force            即使代码无新提交也强制构建并发布
  --no-pull              跳过 git pull，直接基于当前工作目录构建发布
  --branch <branch>      git pull 目标分支（默认: main）
  --only <app1,app2>     仅重新编译指定组件，其余组件自动从 current 复制以保持版本目录完整
  --keep <N>             保留最近 N 个历史版本（默认: ${KEEP_RELEASES}）
  --skip-restart         仅发布文件与切换软链，不重启 ${API_SERVICE_NAME}
  --sync-systemd         同步 deploy/systemd/${API_SERVICE_NAME}.service 并 daemon-reload
  -h, --help             显示帮助信息
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    -f|--force)
      FORCE_UPDATE=true
      shift
      ;;
    --no-pull)
      NO_PULL=true
      shift
      ;;
    --branch)
      GIT_BRANCH="$2"
      shift 2
      ;;
    --only)
      ONLY_APPS="$2"
      shift 2
      ;;
    --keep)
      KEEP_RELEASES="$2"
      shift 2
      ;;
    --skip-restart)
      SKIP_RESTART=true
      shift
      ;;
    --sync-systemd)
      SYNC_SYSTEMD=true
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      log_error "未知参数: $1"
      usage
      exit 1
      ;;
  esac
done

# 并发锁（Linux 上优先使用 flock，避免定时任务与手动发版并发踩踏）
if command -v flock >/dev/null 2>&1; then
  exec 9>"$LOCK_FILE"
  if ! flock -n 9; then
    log_error "已有发版任务正在运行 (${LOCK_FILE})，请稍后重试"
    exit 1
  fi
fi

ensure_go_in_path
cd "$PROJECT_DIR"

log_info "=== 开始发版流程 (project=${PROJECT_DIR}, target=${DEPLOY_ROOT}) ==="

# 1. 初始化目录并检查 /app/o2stock/.env
mkdir -p "$DEPLOY_ROOT" "$RELEASE_ROOT" "$BACKUP_ROOT"

if [[ ! -f "$ENV_FILE_PATH" ]]; then
  if [[ -f "${PROJECT_DIR}/.env" ]]; then
    log_warn "首次迁移：未找到 ${ENV_FILE_PATH}，正在从 ${PROJECT_DIR}/.env 自动复制（权限 600）"
    cp -a "${PROJECT_DIR}/.env" "$ENV_FILE_PATH"
    chmod 0600 "$ENV_FILE_PATH"
  else
    log_error "未找到生产配置文件 ${ENV_FILE_PATH}（且源码目录无 .env）"
    log_error "请先基于 .env.example 创建 ${ENV_FILE_PATH} 并设置权限 chmod 600"
    exit 1
  fi
else
  # 校验 .env 权限（提醒非 600）
  env_perm="$(stat -c '%a' "$ENV_FILE_PATH" 2>/dev/null || stat -f '%Lp' "$ENV_FILE_PATH" 2>/dev/null || echo '')"
  if [[ -n "$env_perm" && "$env_perm" != "600" ]]; then
    log_warn "${ENV_FILE_PATH} 当前权限为 ${env_perm}，建议执行: chmod 600 ${ENV_FILE_PATH}"
  fi
fi

# 2. 拉取代码并判断是否需要构建
OLD_REV="$(git rev-parse HEAD 2>/dev/null || echo unknown)"
if [[ "$NO_PULL" == false ]]; then
  log_info "拉取最新代码 (origin/${GIT_BRANCH})..."
  git pull --ff-only origin "$GIT_BRANCH"
fi
NEW_REV="$(git rev-parse HEAD 2>/dev/null || echo unknown)"

if [[ "$OLD_REV" == "$NEW_REV" && "$FORCE_UPDATE" == false && -L "$CURRENT_LINK" ]]; then
  log_info "代码无更新 (${NEW_REV})，跳过构建。如需强制发布请使用 -f。"
  exit 0
fi

# 3. 解析目标组件
BUILD_APPS=()
if [[ -n "$ONLY_APPS" ]]; then
  IFS=',' read -r -a BUILD_APPS <<< "$ONLY_APPS"
  for app in "${BUILD_APPS[@]}"; do
    if ! is_valid_app "$app"; then
      log_error "非法组件名: ${app}（可选: ${ALL_APPS[*]}）"
      exit 1
    fi
  done
else
  BUILD_APPS=("${ALL_APPS[@]}")
fi

# 4. 构造版本目录并在临时目录构建
APP_VERSION="dev"
if [[ -f "${PROJECT_DIR}/VERSION" ]]; then
  APP_VERSION="$(tr -d '[:space:]' < "${PROJECT_DIR}/VERSION")"
fi
SHORT_SHA="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
TIMESTAMP="$(date '+%Y%m%d_%H%M%S')"
# 时间戳置前，确保 release 目录按字典序倒排始终严格等价于时间倒排
RELEASE_ID="${TIMESTAMP}_v${APP_VERSION}_${SHORT_SHA}"
STAGING_DIR="${RELEASE_ROOT}/.staging_${RELEASE_ID}"
RELEASE_DIR="${RELEASE_ROOT}/${RELEASE_ID}"

cleanup_staging() {
  if [[ -d "$STAGING_DIR" ]]; then
    rm -rf "$STAGING_DIR"
  fi
}
trap cleanup_staging EXIT

mkdir -p "$STAGING_DIR"

# 若仅构建部分组件，从当前版本复用其余二进制以保证每个 release 目录自包含
if [[ -n "$ONLY_APPS" && -d "$CURRENT_LINK" ]]; then
  for app in "${ALL_APPS[@]}"; do
    if [[ -f "${CURRENT_LINK}/${app}" ]]; then
      cp -a "${CURRENT_LINK}/${app}" "${STAGING_DIR}/${app}"
    fi
  done
fi

BUILD_ARGS=(--out-dir "$STAGING_DIR")
if [[ -n "$ONLY_APPS" ]]; then
  BUILD_ARGS+=(--only "$ONLY_APPS")
fi
"${SCRIPT_DIR}/build.sh" "${BUILD_ARGS[@]}"

# 写入版本元信息
cat > "${STAGING_DIR}/RELEASE_INFO" <<EOF
RELEASE_ID=${RELEASE_ID}
APP_VERSION=${APP_VERSION}
GIT_COMMIT=${NEW_REV}
GIT_BRANCH=$(git rev-parse --abbrev-ref HEAD 2>/dev/null || echo unknown)
BUILD_TIME=$(date -u '+%Y-%m-%dT%H:%M:%SZ')
GO_VERSION=$(go version)
BUILT_APPS=${BUILD_APPS[*]}
EOF

mv "$STAGING_DIR" "$RELEASE_DIR"
log_info "版本目录已生成: ${RELEASE_DIR}"

# 5. 记录旧版本 & 首次迁移备份旧实体二进制
PREV_TARGET=""
if [[ -L "$CURRENT_LINK" ]]; then
  PREV_TARGET="$(readlink "$CURRENT_LINK")"
fi

LEGACY_BACKUP_DIR=""
for app in "${ALL_APPS[@]}"; do
  legacy_path="${DEPLOY_ROOT}/${app}"
  if [[ -f "$legacy_path" && ! -L "$legacy_path" ]]; then
    if [[ -z "$LEGACY_BACKUP_DIR" ]]; then
      LEGACY_BACKUP_DIR="${BACKUP_ROOT}/pre_release_${TIMESTAMP}"
      mkdir -p "$LEGACY_BACKUP_DIR"
    fi
    log_warn "检测到旧实体二进制 ${legacy_path}，备份至 ${LEGACY_BACKUP_DIR}/"
    cp -a "$legacy_path" "${LEGACY_BACKUP_DIR}/${app}"
  fi
done

# 6. 原子切换 current 软链与顶层兼容软链
atomic_symlink "$RELEASE_DIR" "$CURRENT_LINK"
log_info "已原子切换 ${CURRENT_LINK} -> ${RELEASE_DIR}"

for app in "${ALL_APPS[@]}"; do
  if [[ -f "${RELEASE_DIR}/${app}" ]]; then
    atomic_symlink "current/${app}" "${DEPLOY_ROOT}/${app}"
  fi
done

# 7. 可选同步 systemd unit
if [[ "$SYNC_SYSTEMD" == true ]]; then
  "${SCRIPT_DIR}/install-systemd.sh" --no-restart
fi

# 8. 重启 API 服务 + 健康检查 + 失败自动回滚
NEED_RESTART_API=false
for app in "${BUILD_APPS[@]}"; do
  if [[ "$app" == "$API_SERVICE_NAME" ]]; then
    NEED_RESTART_API=true
    break
  fi
done

if [[ "$NEED_RESTART_API" == true && "$SKIP_RESTART" == false ]]; then
  if command -v systemctl >/dev/null 2>&1 && systemctl list-unit-files "${API_SERVICE_NAME}.service" --no-legend 2>/dev/null | grep -q "${API_SERVICE_NAME}"; then
    log_info "正在重启服务 ${API_SERVICE_NAME}..."
    systemctl restart "$API_SERVICE_NAME"

    if ! healthcheck_api "$ENV_FILE_PATH" 15; then
      log_error "新版本 ${RELEASE_ID} 启动或探活失败！"
      if command -v journalctl >/dev/null 2>&1; then
        log_error "最近 50 行服务日志:"
        journalctl -u "$API_SERVICE_NAME" -n 50 --no-pager || true
      fi
      if [[ -n "$PREV_TARGET" && -d "$PREV_TARGET" ]]; then
        log_warn "正在自动回滚至上一版本: ${PREV_TARGET}"
        atomic_symlink "$PREV_TARGET" "$CURRENT_LINK"
        systemctl restart "$API_SERVICE_NAME" || true
        healthcheck_api "$ENV_FILE_PATH" 15 || log_error "回滚后探活仍失败，请立即人工介入！"
      elif [[ -n "$LEGACY_BACKUP_DIR" ]]; then
        log_warn "本次为首次迁移，原旧版二进制已备份于: ${LEGACY_BACKUP_DIR}"
      fi
      exit 1
    fi
  else
    log_warn "未检测到 systemd 服务 ${API_SERVICE_NAME}.service，跳过重启（可执行 deploy/install-systemd.sh 安装）"
  fi
fi

# 9. 清理超出保留数量的旧版本（永不删除 current 指向的版本）
CURRENT_RESOLVED="$(readlink -f "$CURRENT_LINK" 2>/dev/null || readlink "$CURRENT_LINK")"
if [[ "$KEEP_RELEASES" =~ ^[0-9]+$ && "$KEEP_RELEASES" -gt 0 ]]; then
  RELEASES=()
  while IFS= read -r dir; do
    [[ -n "$dir" ]] && RELEASES+=("$dir")
  done < <(find "$RELEASE_ROOT" -mindepth 1 -maxdepth 1 -type d ! -name '.staging_*' | sort -r)

  if (( ${#RELEASES[@]} > KEEP_RELEASES )); then
    for old_dir in "${RELEASES[@]:KEEP_RELEASES}"; do
      old_resolved="$(readlink -f "$old_dir" 2>/dev/null || echo "$old_dir")"
      if [[ "$old_resolved" == "$CURRENT_RESOLVED" ]]; then
        continue
      fi
      log_info "清理过期版本: ${old_dir}"
      rm -rf "$old_dir"
    done
  fi
fi

log_info "=== 发版成功: ${RELEASE_ID} ==="
