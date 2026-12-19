#!/bin/sh
# 首次启动时把镜像内置的 sing-box 放进数据卷（<数据目录>/core/sing-box）；已经有了就不动，
# 因为之后核心的升级与回滚只改数据卷，重建镜像不应该把它换回旧版本。面板与核心以容器里的 root 运行。
set -eu

data="${PANEL_DATA_DIR:-/data}"

core="$data/core/sing-box"
if [ ! -e "$core" ]; then
    # 目录权限与面板自己创建时一致（0700：配置里有用户凭据）。
    install -d -m 0700 "$(dirname "$core")"
    install -m 0755 /usr/local/share/cantabox/sing-box "$core"
    echo "installed bundled sing-box to $core"
fi

exec "$@"
