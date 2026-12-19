#!/bin/sh
# CantaBox 的非 Docker 安装脚本：Rocky Linux 9（dnf）与 Debian 系（apt），以 systemd 运行。
# 可重复执行：再跑一遍就是升级（换面板二进制与 unit、重启；数据、/etc/cantabox/cantabox.env 与数据卷里的核心都不动；
# 面板在页面上自更新留下的 $STATE_DIR/selfupdate/ 会删掉，以这次装的二进制为准）。
#
#   INSTALL_BASE_URL=https://例子/releases/latest sh install.sh   # 从该地址下载 cantabox-linux-<架构>.tar.gz 及其 .sha256
#   sh install.sh --tarball ./cantabox-linux-amd64.tar.gz            # 用本地的包（make release 的产物），不下载
#
# 压缩包里是 cantabox（面板）、sing-box（带 V2Ray API 的自编译核心）、cantabox.service。
set -eu

SERVICE_USER=cantabox
# 下面几个路径可被环境变量覆盖，只为了能在临时目录里测试；unit 里写死了默认值，生产环境不要改。
: "${BIN_DIR:=/usr/local/bin}"
: "${STATE_DIR:=/var/lib/cantabox}"
: "${CONF_DIR:=/etc/cantabox}"
: "${UNIT_DIR:=/etc/systemd/system}"
: "${INSTALL_BASE_URL:=}"
# apt 装包时不弹交互提示（tzdata 之类会卡住 curl | sh）。
export DEBIAN_FRONTEND=noninteractive

# 经管道（curl … | sh）运行时 $0 是 sh 而不是脚本文件，所以用法写在函数里，不从文件头抄。
usage() {
	cat <<'MSG'
Usage:
  INSTALL_BASE_URL=https://example/releases/latest sh install.sh   download cantabox-linux-<arch>.tar.gz and its .sha256 from that https URL
  sh install.sh --tarball ./cantabox-linux-amd64.tar.gz               use a local package (from make release), no download
Run it again to upgrade; data and /etc/cantabox/cantabox.env are kept.
MSG
}

log() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }

# 缺的基础工具用系统包管理器补上（Debian 最小安装常常没有 curl 和 CA 证书）。
ensure_prereqs() {
	pkgs=""
	command -v tar >/dev/null 2>&1 || pkgs="$pkgs tar"
	command -v sha256sum >/dev/null 2>&1 || pkgs="$pkgs coreutils"
	if [ -z "$tarball" ]; then
		command -v curl >/dev/null 2>&1 || pkgs="$pkgs curl"
		[ -e /etc/ssl/certs/ca-certificates.crt ] || [ -e /etc/pki/tls/certs/ca-bundle.crt ] || pkgs="$pkgs ca-certificates"
	fi
	# Hysteria2 端口跳跃的端口转发要用 nft 命令。
	command -v nft >/dev/null 2>&1 || pkgs="$pkgs nftables"
	# 配额的重置日按本地时区算，没有时区数据库时 Go 会悄悄退回 UTC。
	[ -d /usr/share/zoneinfo ] || pkgs="$pkgs tzdata"
	[ -n "$pkgs" ] || return 0

	log "installing:$pkgs"
	# shellcheck disable=SC2086  # 有意按空格拆成多个包名
	if command -v dnf >/dev/null 2>&1; then
		dnf install -y $pkgs
	elif command -v apt-get >/dev/null 2>&1; then
		apt-get update -qq && apt-get install -y $pkgs
	else
		die "missing:$pkgs, and neither dnf nor apt-get is available to install them"
	fi
}

# Tor 出站要本机有 tor 命令（核心自己拉起它）。只有用到 Tor 出站才需要，所以装不上只提示、不中断安装
# （Rocky 的 tor 在 EPEL 里，没启用就装不上）。
ensure_tor() {
	command -v tor >/dev/null 2>&1 && return 0
	log "installing tor (only needed by Tor outbounds)"
	if command -v dnf >/dev/null 2>&1; then
		dnf install -y tor
	elif command -v apt-get >/dev/null 2>&1; then
		apt-get update -qq && apt-get install -y tor
	else
		false
	fi || log "warning: could not install tor; install it yourself (Rocky: enable EPEL first) before using a Tor outbound"
	# Debian 的包会顺带起一个系统级 tor 服务，面板自己拉起的 tor 用不上它。
	systemctl disable --now tor >/dev/null 2>&1 || true
}

detect_arch() {
	case "$(uname -m)" in
	x86_64 | amd64) echo amd64 ;;
	aarch64 | arm64) echo arm64 ;;
	*) die "unsupported architecture: $(uname -m) (need x86_64 or aarch64)" ;;
	esac
}

# 取得包并解开到 $work/pkg。下载的包必须通过 .sha256 校验：之后它里面的东西要以 root 安装、以服务运行。
fetch_package() {
	mkdir -p "$work/pkg"
	if [ -n "$tarball" ]; then
		[ -f "$tarball" ] || die "no such file: $tarball"
		cp "$tarball" "$work/pkg.tar.gz"
	else
		[ -n "$INSTALL_BASE_URL" ] || die "set INSTALL_BASE_URL (where cantabox-linux-<arch>.tar.gz is hosted) or pass --tarball FILE"
		# 包与 .sha256 来自同一处：明文 http 下中间人能把两者一起换掉，校验就等于没有。file:// 是本机文件（测试用）。
		case "$INSTALL_BASE_URL" in https://* | file://*) ;; *) die "INSTALL_BASE_URL must be an https:// URL" ;; esac
		name="cantabox-linux-$(detect_arch).tar.gz"
		log "downloading $INSTALL_BASE_URL/$name"
		curl -fsSL --retry 3 -o "$work/$name" "$INSTALL_BASE_URL/$name"
		curl -fsSL --retry 3 -o "$work/$name.sha256" "$INSTALL_BASE_URL/$name.sha256"
		(cd "$work" && sha256sum -c "$name.sha256") || die "checksum mismatch for $name"
		mv "$work/$name" "$work/pkg.tar.gz"
	fi
	tar -xzf "$work/pkg.tar.gz" -C "$work/pkg"
	for f in cantabox sing-box cantabox.service; do
		[ -f "$work/pkg/$f" ] || die "package is missing $f"
	done
}

ensure_user() {
	id "$SERVICE_USER" >/dev/null 2>&1 && return 0
	log "creating system user $SERVICE_USER"
	useradd --system --user-group --no-create-home --home-dir "$STATE_DIR" --shell /usr/sbin/nologin "$SERVICE_USER"
}

# 先写到同目录的临时名再 mv：运行中的二进制不能原地覆盖，同目录 mv 也保留目标目录的 SELinux 标签
# （从 /tmp 直接 mv 过来会带着 tmp 的标签，Rocky 上 systemd 就会因为 Permission denied 起不来）。
install_binary() {
	install -m 0755 "$work/pkg/cantabox" "$BIN_DIR/.cantabox.new"
	mv -f "$BIN_DIR/.cantabox.new" "$BIN_DIR/cantabox"
	# 页面上自更新的二进制放在这里，启动时优先于 $BIN_DIR/cantabox；留着它，这次装的就不会生效。
	rm -rf "$STATE_DIR/selfupdate"
	if command -v restorecon >/dev/null 2>&1; then restorecon "$BIN_DIR/cantabox" "$UNIT_DIR/cantabox.service" || true; fi
}

# 数据目录里还没有核心时才放进内置的那个；之后核心的升级与回滚只改数据目录（4.3），重跑脚本不该把它换回旧版本。
seed_state() {
	install -d -m 0700 "$STATE_DIR" "$STATE_DIR/core"
	chown "$SERVICE_USER:$SERVICE_USER" "$STATE_DIR" "$STATE_DIR/core"
	if [ ! -e "$STATE_DIR/core/sing-box" ]; then
		log "installing bundled sing-box"
		install -m 0755 "$work/pkg/sing-box" "$STATE_DIR/core/sing-box"
		chown "$SERVICE_USER:$SERVICE_USER" "$STATE_DIR/core/sing-box"
	fi
}

# 运行参数文件只在没有时创建：它是管理员改过的东西，升级不能覆盖。
ensure_env_file() {
	[ -e "$CONF_DIR/cantabox.env" ] && return 0
	install -d -m 0755 "$CONF_DIR"
	cat >"$CONF_DIR/cantabox.env" <<'ENV'
# CantaBox 的运行参数；改完执行 systemctl restart cantabox。
# 面板监听地址：不设就监听所有地址，端口取面板设置页里的「面板端口」（缺省 9527，防火墙里放行它）。
# 只想本机可达才设成 127.0.0.1:9527；设了之后设置页里的端口不再起作用。
#PANEL_LISTEN=127.0.0.1:9527
# 面板在会发 PROXY protocol 的前置代理之后、需要真实客户端 IP（登录限速）时才开启，此时该端口只能对前置代理可达；直接访问不要开。
# 它只能在这里设置，不在设置页里；开错进不去面板时，改成 false 重启即可恢复。
#PANEL_PROXY_PROTOCOL=true
# 配额的重置日按这个时区的零点算；不设就用系统时区。
#TZ=Asia/Shanghai
ENV
}

# 首次启动时面板把初始凭据写进日志，且只写这一次：从 journal 里捞出来给安装的人。
report() {
	i=0
	until systemctl is-active --quiet cantabox; do
		i=$((i + 1))
		if [ "$i" -gt 15 ]; then
			journalctl -u cantabox -n 30 --no-pager >&2 || true
			die "cantabox did not start; see the log above"
		fi
		sleep 1
	done
	if [ "$fresh" = 1 ]; then
		i=0
		creds=""
		while [ -z "$creds" ] && [ "$i" -lt 10 ]; do
			creds=$(journalctl -u cantabox -o cat --no-pager 2>/dev/null | grep 'initial admin created' || true)
			[ -n "$creds" ] || { i=$((i + 1)); sleep 1; }
		done
		log "installed. First-start credentials (shown only once, save them now):"
		printf '%s\n' "${creds:-(not found in the journal; run: journalctl -u cantabox | grep 'initial admin')}"
	else
		log "upgraded and restarted"
	fi
	cat <<MSG

listen:       $(grep -E '^PANEL_LISTEN=' "$CONF_DIR/cantabox.env" || echo "PANEL_LISTEN=(default)")   (edit $CONF_DIR/cantabox.env, then: systemctl restart cantabox)
lost access:  runuser -u $SERVICE_USER -- $BIN_DIR/cantabox reset-admin -data $STATE_DIR
              (as the service user: running it as root would leave root-owned files in the data directory)
MSG
}

main() {
	tarball=""
	while [ $# -gt 0 ]; do
		case "$1" in
		--tarball) [ $# -ge 2 ] || die "--tarball needs a file"; tarball=$2; shift 2 ;;
		-h | --help) usage; exit 0 ;;
		*) die "unknown argument: $1 (try --help)" ;;
		esac
	done
	[ "$(id -u)" = 0 ] || die "run as root"
	command -v systemctl >/dev/null 2>&1 || die "systemd is required"

	ensure_prereqs
	ensure_tor
	work=$(mktemp -d)
	trap 'rm -rf "$work"' EXIT
	fetch_package

	fresh=1
	[ -e "$STATE_DIR/panel.db" ] && fresh=0
	ensure_user
	install -d -m 0755 "$BIN_DIR" "$UNIT_DIR"
	install -m 0644 "$work/pkg/cantabox.service" "$UNIT_DIR/cantabox.service"
	install_binary
	seed_state
	ensure_env_file

	systemctl daemon-reload
	systemctl enable cantabox >/dev/null 2>&1
	systemctl restart cantabox
	report
}

main "$@"
