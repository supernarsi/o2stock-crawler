#!/usr/bin/env bash
# deploy/build.sh - 统一构建脚本（不内嵌 .env，仅通过 ldflags 注入版本元信息）
#
# 用法:
#   ./deploy/build.sh [--out-dir <dir>] [--only <app1,app2>]
#
# 示例:
#   ./deploy/build.sh
#   ./deploy/build.sh --out-dir ./dist --only o2stock-api,o2stock-crawler-ol2
#   GOOS=linux GOARCH=amd64 ./deploy/build.sh --out-dir ./dist-linux

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=deploy/common.sh
source "${SCRIPT_DIR}/common.sh"

OUT_DIR="${PROJECT_DIR}/dist"
ONLY_APPS=""

usage() {
  cat <<EOF
用法: $0 [选项]

选项:
  --out-dir <dir>        输出目录（默认: ${PROJECT_DIR}/dist）
  --only <app1,app2>     仅编译指定组件，逗号分隔（默认编译全部 6 个组件）
  -h, --help             显示帮助信息

支持组件:
  ${ALL_APPS[*]}
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --out-dir)
      OUT_DIR="$2"
      shift 2
      ;;
    --only)
      ONLY_APPS="$2"
      shift 2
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

ensure_go_in_path
cd "$PROJECT_DIR"

TARGETS=()
if [[ -n "$ONLY_APPS" ]]; then
  IFS=',' read -r -a TARGETS <<< "$ONLY_APPS"
  for app in "${TARGETS[@]}"; do
    if ! is_valid_app "$app"; then
      log_error "非法组件名: ${app}（可选: ${ALL_APPS[*]}）"
      exit 1
    fi
  done
else
  TARGETS=("${ALL_APPS[@]}")
fi

APP_VERSION="dev"
if [[ -f "${PROJECT_DIR}/VERSION" ]]; then
  APP_VERSION="$(tr -d '[:space:]' < "${PROJECT_DIR}/VERSION")"
fi
GIT_COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
BUILD_TIME="$(date -u '+%Y-%m-%dT%H:%M:%SZ')"

LDFLAGS="-s -w \
  -X 'o2stock-crawler/internal/version.Version=${APP_VERSION}' \
  -X 'o2stock-crawler/internal/version.GitCommit=${GIT_COMMIT}' \
  -X 'o2stock-crawler/internal/version.BuildTime=${BUILD_TIME}'"

mkdir -p "$OUT_DIR"

log_info "开始构建 (version=${APP_VERSION}, commit=${GIT_COMMIT}, out=${OUT_DIR})"
for app in "${TARGETS[@]}"; do
  log_info "  -> 编译 ${app}"
  go build -trimpath -ldflags "$LDFLAGS" -o "${OUT_DIR}/${app}" "./cmd/${app}"
  chmod 0755 "${OUT_DIR}/${app}"
done

log_info "构建完成，产物位于: ${OUT_DIR}"
