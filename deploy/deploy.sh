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
GIT_REMOTE="${DEPLOY_GIT_REMOTE:-}"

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

lock_release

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
if [[ "$NO_PULL" == false ]]; then
  if [[ -z "$GIT_REMOTE" ]]; then
    GIT_REMOTE="$(git config --get "branch.$GIT_BRANCH.remote" || echo origin)"
  fi
  log_info "拉取最新代码 ($GIT_REMOTE/$GIT_BRANCH)..."
  git pull --ff-only "$GIT_REMOTE" "$GIT_BRANCH"
fi
NEW_REV="$(git rev-parse HEAD 2>/dev/null || echo unknown)"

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

if [[ -n "$ONLY_APPS" ]] && ! complete_release "$CURRENT_LINK"; then
  log_error "首次发版或当前版本不完整，请先全量发布"
  exit 1
fi

# 比较生效版本每个组件的提交。失败后即使 HEAD 未变也会重试。
if [[ "$FORCE_UPDATE" == false && "$SYNC_SYSTEMD" == false && "$NEW_REV" != unknown ]]; then
  if [[ -f "$ROLLBACK_HOLD" && "$(cat "$ROLLBACK_HOLD")" == "$NEW_REV" ]]; then
    log_info "人工回滚后暂停当前提交自动发版，使用 -f 恢复"
    exit 0
  fi
  if [[ -f "$CURRENT_LINK/.verified" ]] && complete_release "$CURRENT_LINK"; then
    unchanged=true
    for app in "${BUILD_APPS[@]}"; do
      grep -Fqx "COMMIT_$app=$NEW_REV" "$CURRENT_LINK/RELEASE_INFO" || unchanged=false
    done
    if [[ "$unchanged" == true ]]; then
      log_info "指定组件已经发布，跳过构建"
      exit 0
    fi
  fi
fi

# 4. 构造版本目录并在临时目录构建
APP_VERSION="dev"
if [[ -f "${PROJECT_DIR}/VERSION" ]]; then
  APP_VERSION="$(tr -d '[:space:]' < "${PROJECT_DIR}/VERSION")"
fi
SHORT_SHA="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
TIMESTAMP="$(date '+%Y%m%d_%H%M%S')"
# 序号放在版本和 SHA 前，保证同秒连续发布时也能按目录名回退。
seq=0
while compgen -G "$RELEASE_ROOT/${TIMESTAMP}_$(printf '%06d' "$seq")_*" >/dev/null; do
  seq=$((seq+1))
done
RELEASE_ID="${TIMESTAMP}_$(printf '%06d' "$seq")_v${APP_VERSION}_${SHORT_SHA}"
RELEASE_DIR="${RELEASE_ROOT}/${RELEASE_ID}"
STAGING_DIR="$(mktemp -d "$RELEASE_ROOT/.staging_XXXXXXXX")"
cleanup_staging() {
  rm -rf "$STAGING_DIR"
  # 连续发布失败时也要释放失败产物，不能删除仍被 current 引用的目录。
  if [[ -f "$RELEASE_DIR/.pending" && ! "$RELEASE_DIR" -ef "$CURRENT_LINK" ]]; then
    rm -rf "$RELEASE_DIR"
  fi
  unlock_release
}
trap cleanup_staging EXIT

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

for app in "${ALL_APPS[@]}"; do
  if [[ " ${BUILD_APPS[*]} " == *" $app "* ]]; then
    rev="$NEW_REV"
  else
    rev="$(read_env_value "$CURRENT_LINK/RELEASE_INFO" "COMMIT_$app")"
  fi
  echo "COMMIT_$app=${rev:-unknown}" >> "$STAGING_DIR/RELEASE_INFO"
done
complete_release "$STAGING_DIR" || { log_error "缺少可执行组件"; exit 1; }
chmod 0755 "$STAGING_DIR"
touch "$STAGING_DIR/.pending"
mv "$STAGING_DIR" "$RELEASE_DIR"

NEED_RESTART_API=false
if [[ "$SKIP_RESTART" == false && ( " ${BUILD_APPS[*]} " == *" o2stock-api "* || "$SYNC_SYSTEMD" == true ) ]]; then
  NEED_RESTART_API=true
fi

# 不在 if / || 中调用，避免 Bash 禁用函数内的 errexit。
activate_release "$RELEASE_DIR" "$NEED_RESTART_API" "$SYNC_SYSTEMD" deploy

# 验证通过的版本单独计数，未验证的发布不挤占可回滚版本。
if [[ "$KEEP_RELEASES" =~ ^[0-9]+$ && "$KEEP_RELEASES" -gt 0 ]]; then
  good=0
  other=0
  while IFS= read -r dir; do
    if [[ -f "$dir/.verified" ]]; then
      good=$((good+1))
      if (( good <= KEEP_RELEASES )); then continue; fi
    elif [[ -f "$dir/.unverified" || -f "$dir/.pending" ]]; then
      other=$((other+1))
      if (( other <= KEEP_RELEASES )); then continue; fi
    else
      continue  # 不自动删除迁移前缺少发布标记的目录
    fi
    if [[ "$dir" -ef "$CURRENT_LINK" ]]; then continue; fi
    log_info "清理过期版本: $dir"
    rm -rf "$dir"
  done < <(find "$RELEASE_ROOT" -mindepth 1 -maxdepth 1 -type d ! -name '.staging_*' | LC_ALL=C sort -r)
fi

log_info "=== 发版成功: ${RELEASE_ID} ==="
