#!/usr/bin/env bash
# 只操作临时目录。模拟编译、systemd、探活及 Git 提交，不读取真实配置。
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
export DEPLOY_ROOT="$tmp/app" SYSTEMD_UNIT_DIR="$tmp/unit" PROJECT_DIR="$tmp/project"
export DEPLOY_LOCK_FILE="$tmp/lock" PATH="$tmp/bin:$PATH" REV=aaaa
mkdir -p "$DEPLOY_ROOT" "$SYSTEMD_UNIT_DIR" "$PROJECT_DIR" "$tmp/bin"
cp -R "$here" "$PROJECT_DIR/deploy"
cd "$PROJECT_DIR"
printf 'API_ADDR=:18080\n' > "$DEPLOY_ROOT/.env"
chmod 600 "$DEPLOY_ROOT/.env"
legacy_unit='EnvironmentFile=/app/o2stock/.env'
echo "$legacy_unit" > "$SYSTEMD_UNIT_DIR/o2stock-api.service"
echo old-bin > "$DEPLOY_ROOT/o2stock-api"
chmod +x "$DEPLOY_ROOT/o2stock-api"
ln -s old-target "$DEPLOY_ROOT/nba-lineup"
cat > "$tmp/bin/git" <<'SH'
#!/usr/bin/env bash
echo "$REV"
SH
cat > "$tmp/bin/go" <<'SH'
#!/usr/bin/env bash
if [[ "$1" == version ]]; then echo go-test; exit 0; fi
if [[ -n "${FAIL_BUILD:-}" ]]; then exit 9; fi
while [[ "$1" != -o ]]; do shift; done
echo "$REV" > "$2"
SH
cat > "$tmp/bin/systemctl" <<'SH'
#!/usr/bin/env bash
case "$1" in
 list-unit-files) echo 'o2stock-api.service enabled' ;;
 restart|daemon-reload)
  echo "$1" >> "$DEPLOY_ROOT/events"
  if [[ -e "$DEPLOY_ROOT/fail-$1" ]]; then rm "$DEPLOY_ROOT/fail-$1"; exit 7; fi ;;
 is-active|is-enabled|enable|disable|stop) exit 0 ;;
 *) exit 2 ;;
esac
SH
cat > "$tmp/bin/curl" <<'SH'
#!/usr/bin/env bash
port=18080
if grep -Fxq 'EnvironmentFile=/app/o2stock/.env' "$SYSTEMD_UNIT_DIR/o2stock-api.service"; then
  port=17070
fi
[[ "$*" == *"http://127.0.0.1:$port/healthz" ]] || exit 1
[[ -z "${REJECT:-}" || "$(cat "$DEPLOY_ROOT/o2stock-api")" != "$REJECT" ]]
SH
printf '#!/bin/sh\nexit 0\n' > "$tmp/bin/sleep"
chmod +x "$tmp/bin/"*
current() { readlink "$DEPLOY_ROOT/current"; }
publish() { ./deploy/deploy.sh --no-pull "$@"; }
rollback() { ./deploy/rollback.sh "$@"; }
expect_failure() {
  if "$@" > "$tmp/output" 2>&1; then
    cat "$tmp/output"
    echo "expected failure: $*" >&2
    exit 1
  fi
  cat "$tmp/output"
}
check_legacy() {
  [[ ! -L "$DEPLOY_ROOT/current" && ! -L "$DEPLOY_ROOT/o2stock-api" ]]
  [[ "$(cat "$DEPLOY_ROOT/o2stock-api")" == old-bin ]]
  [[ "$(readlink "$DEPLOY_ROOT/nba-lineup")" == old-target ]]
  [[ "$(cat "$SYSTEMD_UNIT_DIR/o2stock-api.service")" == "$legacy_unit" ]]
  [[ ! -L "$DEPLOY_ROOT/o2stock-player-ipi" ]]
}
# 新机器无配置时停止，有源码配置时可初始化。只使用测试文件。
(
  export DEPLOY_ROOT="$tmp/fresh"
  export SYSTEMD_UNIT_DIR="$tmp/fresh-unit"
  mkdir -p "$SYSTEMD_UNIT_DIR"
  expect_failure publish --skip-restart
  printf 'API_ADDR=:19090\n' > "$PROJECT_DIR/.env"
  expect_failure publish --only o2stock-api
  publish --skip-restart
  cmp "$PROJECT_DIR/.env" "$DEPLOY_ROOT/configs/.env"
)
expect_failure publish
grep -q -- '--sync-systemd' "$tmp/output"
expect_failure publish --sync-systemd --only o2stock-api
grep -q -- "全量迁移" "$tmp/output"
check_legacy
touch "$DEPLOY_ROOT/fail-daemon-reload"
expect_failure publish --sync-systemd
check_legacy
# 旧生产配置优先于源码配置，迁移后保持两者独立。
config="$DEPLOY_ROOT/configs/.env"
cmp "$DEPLOY_ROOT/.env" "$config"
[[ "$(stat -c '%a' "$config" 2>/dev/null || stat -f '%Lp' "$config")" == 600 ]]
printf 'API_ADDR=:17070\n' > "$DEPLOY_ROOT/.env"
REJECT=aaaa expect_failure publish --sync-systemd
grep -q "已恢复切换前状态" "$tmp/output"
check_legacy
[[ "$(grep -c ^restart "$DEPLOY_ROOT/events")" == 2 ]]
publish --sync-systemd
grep -Fxq 'EnvironmentFile=/app/o2stock/configs/.env' "$SYSTEMD_UNIT_DIR/o2stock-api.service"
a="$(current)"
[[ -f "$a/.verified" && -x "$a/nba-lineup" ]]
publish
[[ "$(current)" == "$a" ]]
export REV=bbbb
FAIL_BUILD=1 expect_failure publish
[[ "$(current)" == "$a" ]]
touch "$DEPLOY_ROOT/fail-restart"
expect_failure publish
[[ "$(current)" == "$a" ]]
REJECT=bbbb expect_failure publish
[[ "$(current)" == "$a" ]]
expect_failure rollback
publish --only o2stock-crawler-tx
b="$(current)"
[[ "$a" != "$b" && "$(cat "$b/o2stock-api")" == aaaa ]]
publish
c="$(current)"
[[ "$b" != "$c" && "$(cat "$c/o2stock-api")" == bbbb ]]
export REV=cccc
REJECT=cccc expect_failure publish
[[ "$(current)" == "$c" ]]
REJECT=aaaa expect_failure rollback
[[ "$(current)" == "$c" ]]
rollback
[[ "$(current)" == "$b" ]]
publish
[[ "$(current)" == "$b" ]]
publish -f --skip-restart
[[ -f "$DEPLOY_ROOT/current/.unverified" ]]
publish -f
[[ -f "$DEPLOY_ROOT/current/.verified" ]]
rollback
[[ "$(current)" == "$c" ]]
export REV=dddd
publish --keep 2
[[ -f "$DEPLOY_ROOT/current/.verified" && ! -d "$a" ]]
[[ "$(find "$DEPLOY_ROOT/release" -name .verified | wc -l)" -eq 2 ]]
[[ "$(cat "$config")" == 'API_ADDR=:18080' ]]
[[ "$(cat "$DEPLOY_ROOT/.env")" == 'API_ADDR=:17070' ]]
echo 'release tests passed'
