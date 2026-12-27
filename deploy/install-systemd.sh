#!/usr/bin/env bash
# deploy/install-systemd.sh - 安装或更新 o2stock-api.service systemd unit
#
# 用法:
#   sudo ./deploy/install-systemd.sh [--no-restart]

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=deploy/common.sh
source "${SCRIPT_DIR}/common.sh"

NO_RESTART=false

while [[ $# -gt 0 ]]; do
  case "$1" in
    --no-restart)
      NO_RESTART=true
      shift
      ;;
    -h|--help)
      echo "用法: sudo $0 [--no-restart]"
      exit 0
      ;;
    *)
      log_error "未知参数: $1"
      exit 1
      ;;
  esac
done

UNIT_SRC="${SCRIPT_DIR}/systemd/${API_SERVICE_NAME}.service"
UNIT_DST="/etc/systemd/system/${API_SERVICE_NAME}.service"

if [[ ! -f "$UNIT_SRC" ]]; then
  log_error "未找到 unit 模板: ${UNIT_SRC}"
  exit 1
fi

log_info "安装 systemd unit: ${UNIT_DST}"
cp -f "$UNIT_SRC" "$UNIT_DST"
chmod 0644 "$UNIT_DST"

systemctl daemon-reload
systemctl enable "$API_SERVICE_NAME"

if [[ "$NO_RESTART" == false ]]; then
  if [[ -x "${CURRENT_LINK}/${API_SERVICE_NAME}" ]]; then
    log_info "重启 ${API_SERVICE_NAME}..."
    systemctl restart "$API_SERVICE_NAME"
    healthcheck_api "$ENV_FILE_PATH" 15
  else
    log_warn "尚未部署 ${CURRENT_LINK}/${API_SERVICE_NAME}，请先执行 ./deploy/deploy.sh -f"
  fi
fi

log_info "systemd 配置完成"
