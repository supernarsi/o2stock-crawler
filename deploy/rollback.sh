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

不传 release_id 时仅回滚到早于当前且已验证的完整版本。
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

lock_release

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
  if [[ ! -f "$RELEASE_ROOT/$rel_name/.pending" ]] && complete_release "$RELEASE_ROOT/$rel_name"; then
    RELEASES+=("$rel_name")
  fi
done < <(find "$RELEASE_ROOT" -mindepth 1 -maxdepth 1 -type d ! -name '.staging_*' -exec basename {} \; | sort -r)

if [[ ${#RELEASES[@]} -eq 0 ]]; then
  log_error "未找到任何可用历史版本"
  exit 1
fi

if [[ "$LIST_ONLY" == true ]]; then
  echo "可用版本列表 (${RELEASE_ROOT}):"
  for r in "${RELEASES[@]}"; do
    if [[ ! -f "$RELEASE_ROOT/$r/.verified" ]]; then
      echo "    $r  (未验证，仅可显式指定)"
    elif [[ "$r" == "$CURRENT_NAME" ]]; then
      echo "  * ${r}  (current)"
    else
      echo "    ${r}"
    fi
  done
  exit 0
fi

if [[ -z "$TARGET_RELEASE" ]]; then
  for r in "${RELEASES[@]}"; do
    if [[ "$r" < "$CURRENT_NAME" && -f "$RELEASE_ROOT/$r/.verified" ]]; then
      TARGET_RELEASE="$r"
      break
    fi
  done
fi

if [[ -z "$TARGET_RELEASE" ]]; then
  log_error "没有更早且验证通过的完整版本（当前 ${CURRENT_NAME}）"
  exit 1
fi

TARGET_DIR="${RELEASE_ROOT}/${TARGET_RELEASE}"
if [[ ! "$TARGET_RELEASE" =~ ^[a-zA-Z0-9_-][a-zA-Z0-9._-]*$ || -L "$TARGET_DIR" || -f "$TARGET_DIR/.pending" ]] || ! complete_release "$TARGET_DIR"; then
  log_error "指定版本不存在: ${TARGET_DIR}"
  exit 1
fi

if [[ "$TARGET_RELEASE" == "$CURRENT_NAME" ]]; then
  log_warn "目标版本 ${TARGET_RELEASE} 已经是当前生效版本"
  exit 0
fi

log_info "正在回滚: ${CURRENT_NAME:-<none>} -> ${TARGET_RELEASE}"
restart=true
if [[ "$SKIP_RESTART" == true ]]; then restart=false; fi
activate_release "$TARGET_DIR" "$restart" false rollback

log_info "回滚完成，当前版本: ${TARGET_RELEASE}"
