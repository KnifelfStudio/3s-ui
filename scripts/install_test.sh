#!/bin/sh
# install.sh 的冒烟测试：用桩命令（id、useradd、systemctl、journalctl、dnf……）在临时目录里把脚本跑一遍，
# 检查文件落点、权限、升级时不覆盖用户数据，以及校验失败时拒绝安装。不需要 root，也不碰真实的 systemd。
# 跑法：sh scripts/install_test.sh（macOS 与 Linux 都行）。真机上的 systemd 行为不在这里验证。
set -eu

here=$(cd "$(dirname "$0")" && pwd)
t=$(mktemp -d)
trap 'rm -rf "$t"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

# --- 桩命令 ---
stubs=$t/stubs
mkdir -p "$stubs"
stub() { printf '#!/bin/sh\n%s\n' "$2" >"$stubs/$1"; chmod +x "$stubs/$1"; }
stub id 'if [ "${1:-}" = -u ]; then echo "${FAKE_UID:-0}"; else [ -e "'"$t"'/user-created" ]; fi'
stub useradd 'touch "'"$t"'/user-created"'
stub chown 'exit 0'
stub uname 'echo x86_64'
stub dnf 'echo "dnf $*" >>"'"$t"'/calls"'
stub systemctl 'echo "systemctl $*" >>"'"$t"'/calls"'
stub journalctl 'echo "level=INFO msg=\"initial admin created; this password is shown only once, save it now\" panel_path=/abc/ username=admin password=secret"'
stub runuser 'exit 0'
command -v sha256sum >/dev/null 2>&1 || stub sha256sum 'shasum -a 256 "$@"'
PATH=$stubs:$PATH

# --- 一个假的发布包 ---
pkg=$t/pkg
mkdir -p "$pkg"
echo panel-v1 >"$pkg/cantabox"
echo core-bundled >"$pkg/sing-box"
echo '[Service]' >"$pkg/cantabox.service"
tar -czf "$t/cantabox-linux-amd64.tar.gz" -C "$pkg" cantabox sing-box cantabox.service
(cd "$t" && sha256sum cantabox-linux-amd64.tar.gz >cantabox-linux-amd64.tar.gz.sha256)

export BIN_DIR=$t/bin STATE_DIR=$t/state CONF_DIR=$t/etc UNIT_DIR=$t/units
run() { sh "$here/install.sh" "$@"; }

# 1. 首次安装
out=$(run --tarball "$t/cantabox-linux-amd64.tar.gz" 2>&1) || fail "first install: $out"
echo "$out" | grep -q 'password=secret' || fail "credentials not printed: $out"
[ "$(cat "$BIN_DIR/cantabox")" = panel-v1 ] || fail "panel binary not installed"
[ -x "$BIN_DIR/cantabox" ] || fail "panel binary not executable"
[ -f "$UNIT_DIR/cantabox.service" ] || fail "unit not installed"
[ "$(cat "$STATE_DIR/core/sing-box")" = core-bundled ] || fail "bundled core not seeded"
grep -q '^#PANEL_LISTEN=' "$CONF_DIR/cantabox.env" || fail "env file not created"
[ ! -e "$BIN_DIR/.cantabox.new" ] || fail "temp binary left behind"
case $(ls -ld "$STATE_DIR" | cut -c1-10) in drwx------) ;; *) fail "state dir is not 0700" ;; esac
grep -q 'systemctl restart cantabox' "$t/calls" || fail "service not restarted"

# 2. 升级：库已存在，用户改过的核心与配置都要原样保留，不再打印凭据
touch "$STATE_DIR/panel.db"
echo core-upgraded >"$STATE_DIR/core/sing-box"
echo 'PANEL_LISTEN=0.0.0.0:9999' >"$CONF_DIR/cantabox.env"
mkdir -p "$STATE_DIR/selfupdate" && echo panel-self-updated >"$STATE_DIR/selfupdate/cantabox"
echo panel-v2 >"$pkg/cantabox"
tar -czf "$t/v2.tar.gz" -C "$pkg" cantabox sing-box cantabox.service
out=$(run --tarball "$t/v2.tar.gz" 2>&1) || fail "upgrade: $out"
[ "$(cat "$BIN_DIR/cantabox")" = panel-v2 ] || fail "panel not upgraded"
[ ! -e "$STATE_DIR/selfupdate" ] || fail "upgrade kept the self-updated binary, which would shadow the new one"
[ -e "$STATE_DIR/panel.db" ] || fail "upgrade removed the database"
[ "$(cat "$STATE_DIR/core/sing-box")" = core-upgraded ] || fail "upgrade overwrote the upgraded core"
[ "$(cat "$CONF_DIR/cantabox.env")" = 'PANEL_LISTEN=0.0.0.0:9999' ] || fail "upgrade overwrote the env file"
if echo "$out" | grep -q 'password='; then fail "upgrade printed credentials"; fi
echo "$out" | grep -q upgraded || fail "upgrade not reported"

# 3. 下载路径：校验通过则安装，包被改动则拒绝
mkdir "$t/srv" && cp "$t"/cantabox-linux-amd64.tar.gz* "$t/srv/"
INSTALL_BASE_URL=file://$t/srv run >/dev/null 2>&1 || fail "download install failed"
echo tampered >>"$t/srv/cantabox-linux-amd64.tar.gz"
if INSTALL_BASE_URL=file://$t/srv run >/dev/null 2>&1; then fail "tampered package was installed"; fi
if run >/dev/null 2>&1; then fail "ran without a package source"; fi
if INSTALL_BASE_URL=http://example.invalid/srv run >/dev/null 2>&1; then fail "downloaded over plain http"; fi

# 4. 其他拒绝：非 root、包缺文件
if FAKE_UID=1000 run --tarball "$t/v2.tar.gz" >/dev/null 2>&1; then fail "ran as non-root"; fi
tar -czf "$t/bad.tar.gz" -C "$pkg" cantabox
if run --tarball "$t/bad.tar.gz" >/dev/null 2>&1; then fail "installed an incomplete package"; fi

echo "install.sh: all checks passed"
