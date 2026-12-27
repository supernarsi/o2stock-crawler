#!/usr/bin/env bash
# 根目录兼容构建入口：委托给 deploy/build.sh（不再将 .env 密钥内嵌进二进制）
#
# 用法兼容:
#   ./build.sh                               # 编译全部组件到 ./dist（或指定单组件到当前目录）
#   ./build.sh o2stock-api o2stock-api       # 兼容旧参数：编译 cmd/o2stock-api 到 ./o2stock-api

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

if [[ $# -eq 0 ]]; then
  echo "[INFO] 推荐使用 ./deploy/build.sh 或 ./deploy/deploy.sh 进行版本化构建与发版"
  exec "${SCRIPT_DIR}/deploy/build.sh" --out-dir "${SCRIPT_DIR}/dist"
fi

OUTPUT_NAME="${1}"
TARGET_CMD="${2:-${1}}"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

"${SCRIPT_DIR}/deploy/build.sh" --out-dir "$TMP_DIR" --only "$TARGET_CMD"
mv -f "${TMP_DIR}/${TARGET_CMD}" "${SCRIPT_DIR}/${OUTPUT_NAME}"
echo "Build complete: ${OUTPUT_NAME} (runtime config loaded from .env / /app/o2stock/configs/.env)"
