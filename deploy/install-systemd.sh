#!/usr/bin/env bash
# deploy/install-systemd.sh - 安装或更新 systemd unit 并配置 journald 日志配额建议
#
# 用法:
#   sudo ./deploy/install-systemd.sh [--no-restart] [--configure-journald]

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=deploy/common.sh
source "${SCRIPT_DIR}/common.sh"

NO_RESTART=false
CONFIGURE_JOURNALD=false

while [[ $# -gt 0 ]]; do
  case "$1" in
    --no-restart)
      NO_RESTART=true
      shift
      ;;
    --configure-journald)
      CONFIGURE_JOURNALD=true
      shift
      ;;
    -h|--help)
      echo "用法: sudo $0 [--no-restart] [--configure-journald]"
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

if [[ "$CONFIGURE_JOURNALD" == true ]]; then
  log_info "写入 journald 磁盘配额配置: /etc/systemd/journald.conf.d/o2stock.conf"
  mkdir -p /etc/systemd/journald.conf.d
  cat > /etc/systemd/journald.conf.d/o2stock.conf <<'EOF'
[Journal]
Storage=persistent
SystemMaxUse=1G
MaxRetentionSec=30day
Compress=yes
EOF
  systemctl restart systemd-journald
fi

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
