#!/usr/bin/env bash
# deploy/rollback.sh - 查看历史版本与一键原子回滚
#
# 用法:
#   ./deploy/rollback.sh --list                列出 /app/o2stock/release/ 下全部版本
#   ./deploy/rollback.sh                       自动回滚到上一个版本
#   ./deploy/rollback.sh <release_id>          回滚到指定版本目录名

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=deploy/common.sh
source "${SCRIPT_DIR}/common.sh"

LIST_ONLY=false
SKIP_RESTART=false
TARGET_RELEASE=""

usage() {
  cat <<EOF
用法: $0 [选项] [release_id]

选项:
  -l, --list          列出所有可用历史版本
  --skip-restart      仅回滚软链，不重启 ${API_SERVICE_NAME}
  -h, --help          显示帮助信息

不传 release_id 时默认回滚到按时间排序的上一版本。
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    -l|--list)
      LIST_ONLY=true
      shift
      ;;
    --skip-restart)
      SKIP_RESTART=true
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      TARGET_RELEASE="$1"
      shift
      ;;
  esac
done

if [[ ! -d "$RELEASE_ROOT" ]]; then
  log_error "版本目录不存在: ${RELEASE_ROOT}"
  exit 1
fi

CURRENT_NAME=""
if [[ -L "$CURRENT_LINK" ]]; then
  CURRENT_NAME="$(basename "$(readlink "$CURRENT_LINK")")"
fi

RELEASES=()
while IFS= read -r rel_name; do
  [[ -n "$rel_name" ]] && RELEASES+=("$rel_name")
done < <(find "$RELEASE_ROOT" -mindepth 1 -maxdepth 1 -type d ! -name '.staging_*' -exec basename {} \; | sort -r)

if [[ ${#RELEASES[@]} -eq 0 ]]; then
  log_error "未找到任何可用历史版本"
  exit 1
fi

if [[ "$LIST_ONLY" == true ]]; then
  echo "可用版本列表 (${RELEASE_ROOT}):"
  for r in "${RELEASES[@]}"; do
    if [[ "$r" == "$CURRENT_NAME" ]]; then
      echo "  * ${r}  (current)"
    else
      echo "    ${r}"
    fi
  done
  exit 0
fi

if [[ -z "$TARGET_RELEASE" ]]; then
  for r in "${RELEASES[@]}"; do
    if [[ "$r" != "$CURRENT_NAME" ]]; then
      TARGET_RELEASE="$r"
      break
    fi
  done
fi

if [[ -z "$TARGET_RELEASE" ]]; then
  log_error "没有可回滚的上一版本（当前仅有 ${CURRENT_NAME}）"
  exit 1
fi

TARGET_DIR="${RELEASE_ROOT}/${TARGET_RELEASE}"
if [[ ! -d "$TARGET_DIR" ]]; then
  log_error "指定版本不存在: ${TARGET_DIR}"
  exit 1
fi

if [[ "$TARGET_RELEASE" == "$CURRENT_NAME" ]]; then
  log_warn "目标版本 ${TARGET_RELEASE} 已经是当前生效版本"
  exit 0
fi

log_info "正在回滚: ${CURRENT_NAME:-<none>} -> ${TARGET_RELEASE}"
atomic_symlink "$TARGET_DIR" "$CURRENT_LINK"

for app in "${ALL_APPS[@]}"; do
  if [[ -f "${TARGET_DIR}/${app}" ]]; then
    atomic_symlink "current/${app}" "${DEPLOY_ROOT}/${app}"
  fi
done

if [[ "$SKIP_RESTART" == false ]] && command -v systemctl >/dev/null 2>&1; then
  if systemctl list-unit-files "${API_SERVICE_NAME}.service" --no-legend 2>/dev/null | grep -q "${API_SERVICE_NAME}"; then
    log_info "重启服务 ${API_SERVICE_NAME}..."
    systemctl restart "$API_SERVICE_NAME"
    healthcheck_api "$ENV_FILE_PATH" 15
  fi
fi

log_info "回滚完成，当前版本: ${TARGET_RELEASE}"
