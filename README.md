# cantabox

一个 sing-box 服务端管理面板：单管理员、单二进制、SQLite 存储，sing-box 作为子进程由面板管理。

![面板预览](docs/panel.png)

## 功能

- **AI 协助**：内置诊断助手，节点连不上时直接问它，见 [AI 协助](#ai-协助)
- **协议**：VLESS（含 Reality）、VMess、Trojan、Hysteria2（端口跳跃）、TUIC、AnyTLS、Naive、Snell；传输支持 TCP、WebSocket、HTTPUpgrade、gRPC，另有多路复用、Trojan 回落、AnyTLS 填充方案
- **用户**：多用户、流量配额、每月重置日、到期时间，用尽或到期自动暂停、恢复后自动启用
- **订阅**：Clash Meta、sing-box、v2ray 三种格式，按 User-Agent 自动识别，带剩余流量头与内置分流；分享链接与二维码
- **流量与状态**：按用户的流量统计与趋势图、服务器状态、在线连接（可断开）、入站端口健康检查
- **证书**：基于 certmagic 自动申请与续签，支持 HTTP-01 与 DNS-01（Cloudflare，含泛域名），也可上传证书
- **路由**：出站（SOCKS、HTTP、Shadowsocks、WireGuard、Tor、分组）、一键 Warp、路由规则（geosite/geoip）、DNS 服务器与规则
- **安全**：默认凭据必须先改、两步验证、登录限速、Cloudflare Turnstile、API Token、可改面板路径、面板端口上自动 HTTPS（证书按面板基础域名找）
- **运维**：备份与恢复（可加密，定时上传到本地目录、WebDAV、S3）、核心升级与回滚、面板自更新、实时日志、Telegram 告警与 Bot
- **安全网**：每次改配置先 `sing-box check`，核心起不来自动回滚
- 界面支持中文/英文、暗色/亮色，适配手机

各项功能的配置方法见 **[使用指南](docs/guide.md)**。

## AI 协助

节点连不上、证书签不下来、套了 Cloudflare 不通——不用自己翻日志，打开顶栏的诊断助手：

- **一键体检**（不需要任何配置）：检查解析、证书、Cloudflare 套壳、端口监听与实际连通，每条问题写明原因和改法，点「前往」直达要改的地方。
- **AI 对话**：模型自己去查体检结果、配置和日志，告诉你哪里出了问题、怎么改。任何兼容 OpenAI Chat Completions（带工具调用）的接口都能用：OpenAI、DeepSeek、OpenRouter、本地模型、Anthropic 的兼容端点。
- **记忆**（缺省关闭）：记住你的域名、节点用法和过往故障，下次不用重新交代。
- **安全**：AI 不能改配置、执行命令或读文件；凭据、私钥、订阅地址不发给模型，日志发出前打码（管理员自己的域名和服务器公网 IP 会发给模型）。

在「设置 → 通用」填好 API 地址、模型和 Key 即可使用，详见[使用指南 · 诊断助手](docs/guide.md#诊断助手)。

## Docker Compose 部署（推荐）

Docker Hub 上有编译好的镜像 [`knifelfpro/cantabox`](https://hub.docker.com/r/knifelfpro/cantabox)（linux/amd64、arm64、arm/v7）：`latest` 是最近一次发布的镜像，发版另有对应版本号的标签。服务器上不需要源码，建一个目录放下面这份 `compose.yaml`（与仓库里的 [`compose.yaml`](compose.yaml) 相同，那份带详细注释）：

```yaml
services:
  cantabox:
    image: knifelfpro/cantabox:latest
    container_name: cantabox
    restart: unless-stopped
    network_mode: host
    cap_add:
      - NET_ADMIN   # Hysteria2 端口跳跃要用 nft；不用端口跳跃可以去掉
    environment:
      TZ: "Asia/Shanghai"
    volumes:
      - cantabox-data:/data
    stop_grace_period: 20s

volumes:
  cantabox-data:
```

```bash
mkdir cantabox && cd cantabox
curl -fsSLO https://raw.githubusercontent.com/KnifelfStudio/cantabox/main/compose.yaml   # 或者把上面的内容存成 compose.yaml
docker compose up -d
docker compose logs cantabox    # 首次启动：面板路径 /cantabox/、用户名 admin、密码 admin（固定，登录后请改密码）
```

想固定版本就把 `latest` 换成版本号。自己构建镜像：在仓库里 `make docker`（产出 `cantabox:local`），再把 `image:` 改成 `cantabox:local`。

面板默认监听 `0.0.0.0:9527`（记得在防火墙放行），访问地址是 `http://<服务器>:9527/<面板路径>/`，其余路径一律 404；唯一的例外是订阅地址 `/sub/<令牌>`（有意不放在面板路径下，免得订阅地址泄露面板入口）。证书用 HTTP-01 验证时面板会临时监听 80 端口（也可以改用 DNS-01，不占端口）。

- **host 网络**：入站端口由你在面板里创建，直接对外；UDP 协议不用额外配置。
- **`NET_ADMIN`**：Hysteria2 的端口跳跃要用 nft 在宿主机上转发端口，所以 compose 里加了 `cap_add: [NET_ADMIN]`（镜像内置 nft）。不用端口跳跃可以去掉。
- **一个数据卷** `cantabox-data`（挂在 `/data`）：数据库、证书、sing-box 二进制、备份都在里面，重建容器不丢数据。
- **sing-box 核心**：镜像内置一个带 V2Ray API 的自编译版本（流量统计要靠它），数据卷里还没有核心时首次启动复制过去；之后升级和回滚只改数据卷，不会被重建镜像换回旧版本。
- **Tor 出站**：镜像内置 `tor`，在「路由 → 出站」里新建 Tor 出站即可使用。
- 面板与核心以容器里的 root 运行（证书 HTTP-01 验证要监听 80 端口），数据目录 0700；具名卷和绑定挂载（`./data:/data`）都能用，不用手动 `chown`。从旧版本（曾以 uid 10001 运行）升级时，旧数据照常可读。

### 环境变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `PANEL_LISTEN` | 空 | 面板监听地址。不设就监听所有地址，端口取设置页里的「面板端口」（缺省 9527）；设了之后设置页里的端口不再起作用（只想本机可达时设成 `127.0.0.1:9527`） |
| `PANEL_DATA_DIR` | `/data` | 数据目录（镜像里已设好，一般不用改） |
| `PANEL_PROXY_PROTOCOL` | 空 | `true` 时面板监听器要求每条连接带 PROXY protocol 头（面板在发它的前置代理之后才开）；只能用环境变量或 `-proxy-protocol` 设置，不在设置页里，缺省关 |
| `TZ` | `Asia/Shanghai`（compose 里） | 配额重置日按这个时区的本地零点算 |

命令行参数 `-listen`、`-data`、`-proxy-protocol` 优先于环境变量。

### 放在反向代理之后（可选）

面板直接访问就能用，不需要任何前置代理。想用域名加 HTTPS 访问时，有两种做法：在设置页填「面板基础域名」，并在证书页签发覆盖它的证书（面板在同一个端口上直接提供 HTTPS，不用再开别的端口），或者自己放一个按域名转发的代理：

- 设置页的「面板基础域名」填用户访问面板的域名，订阅地址的前缀才对（代理用的不是面板端口时，这个前缀要自己改）；订阅端点 `/sub/<令牌>` 也要转给面板。
- 想让登录限速看到真实客户端 IP，代理要向面板发 PROXY protocol，并设置环境变量 `PANEL_PROXY_PROTOCOL=true`。开启后每条连接都必须带 PROXY 头，所以该端口只能对代理可达；直接访问面板时不要开。

### 恢复

- **忘了密码或面板路径**：`docker compose exec cantabox cantabox reset-admin`，会把密码重置为 admin、使所有会话和 API Token 失效，并打印面板路径、用户名与新密码；两步验证、人机验证（Turnstile）开着则一并关闭。
- **PROXY protocol 开错了，进不了面板**：在 compose 里设 `PANEL_PROXY_PROTOCOL: "false"` 后 `docker compose up -d`。
- **备份与迁移**：面板「总览」操作栏的「备份与恢复」弹窗导出（可选口令加密）与导入；导入成功后面板自动重启换上数据，旧的数据另存在数据卷的 `backups/` 里。面板起不来、或要恢复到一台新服务器的空实例时用命令行（未在真实 Docker 上验证）：

  ```bash
  docker compose stop
  # 加密的备份再加 -T，并把口令从标准输入给：... restore -passphrase-file - /restore/backup < 口令文件
  docker compose run --rm -v "$PWD/cantabox-backup-xxx.tar.gz:/restore/backup:ro" cantabox cantabox restore /restore/backup
  docker compose up -d
  ```

  命令会打印恢复后的面板路径与用户名；所有会话失效，用备份里的账号重新登录。

### 升级

```bash
docker compose pull && docker compose up -d  # 用发布的镜像
git pull && make docker && docker compose up -d  # 自己构建的 cantabox:local
```

数据卷保留；数据库在启动时自动建好，老版本的库会自动升级（升级前建议先备份）。有新版本时面板顶部会提示，「总览」操作栏的「面板更新」里能看到详情；Docker 下面板不自己换二进制（镜像就是版本）。

## 不用 Docker：脚本 + systemd

支持 Rocky Linux 9（dnf）与 Debian 系（apt），x86_64 和 aarch64。脚本只依赖 curl、tar、sha256sum，缺的会用系统包管理器补上。

```bash
# 在开发机上打包（产物在 dist/，含 .sha256），再放到你自己的下载地址；或直接 scp 到服务器
make release

# 在服务器上，二选一：
INSTALL_BASE_URL=https://你的地址 sudo -E sh install.sh
sudo sh install.sh --tarball ./cantabox-linux-amd64.tar.gz
```

首次安装结束时脚本会把面板路径、用户名和密码（固定为 /cantabox/、admin、admin，登录后请改密码）打印出来（也可以用 `journalctl -u cantabox | grep 'initial admin'` 找回）。**重跑同一条命令就是升级**：换面板二进制与 unit 并重启；数据、`/etc/cantabox/cantabox.env` 和数据目录里的核心都不动。

也可以在面板「总览」操作栏的「面板更新」里一键更新（只限这种 systemd 部署）：面板从 GitHub Releases 下载新版本、核对 sha256、先运行一次确认能用，放进 `/var/lib/cantabox/selfupdate/` 后重启；`/usr/local/bin/cantabox` 启动时发现它就转过去。新版本 10 秒内没能正常起来（崩溃、卡住 2 分钟）就自动回到原来的版本，数据库恢复到更新前的快照。重跑安装脚本会删掉 `selfupdate/`，以脚本装的版本为准。正在运行的版本看面板，或 `/var/lib/cantabox/selfupdate/cantabox version`（`/usr/local/bin/cantabox version` 报的是脚本装的那个）。

发版：打 `v<版本>` 标签后 `make release`（或 `make release VERSION=0.7.0`），把 `dist/` 里的 `cantabox-linux-*.tar.gz` 上传到这个标签的 GitHub Release（GitHub 会给出 sha256 摘要，自更新要靠它）。面板检查的是设置里的发行版仓库（缺省 `KnifelfStudio/cantabox`，「面板更新」弹窗的高级里可改），不带凭据访问 GitHub API，所以仓库要公开。

- 面板以系统用户 `cantabox` 运行，二进制在 `/usr/local/bin/cantabox`，数据在 `/var/lib/cantabox`（0700），单元是 `cantabox.service`（`KillMode=mixed`：停止时由面板自己停掉 sing-box）。
- 运行参数在 `/etc/cantabox/cantabox.env`（`PANEL_LISTEN`、`PANEL_PROXY_PROTOCOL`、`TZ`，含义同上表）。改完 `systemctl restart cantabox`。
- 忘了密码：`runuser -u cantabox -- /usr/local/bin/cantabox reset-admin -data /var/lib/cantabox`。要以服务用户运行，用 root 直接跑会在数据目录里留下 root 属主的文件。
- 备份与迁移：网页上导出、导入同 Docker 一节（导入后面板自动重启）。命令行恢复：`runuser -u cantabox -- /usr/local/bin/cantabox restore -data /var/lib/cantabox [-passphrase-file 口令文件] 备份文件`，再 `systemctl restart cantabox`（备份文件要对 `cantabox` 用户可读）。
- 防火墙与反向代理的说明与上面 Docker 一节相同；脚本不改防火墙。服务单元带了 `CAP_NET_BIND_SERVICE`（证书的 HTTP-01 验证可以临时监听 80 端口）和 `CAP_NET_ADMIN`（Hysteria2 端口跳跃用 nft 转发端口，安装脚本会装上 nftables）。
- 没有卸载脚本：`systemctl disable --now cantabox`，再删 `/usr/local/bin/cantabox`、`/etc/systemd/system/cantabox.service`、`/etc/cantabox`，数据在 `/var/lib/cantabox`，要删自己删。

## 从 3s-ui 迁移

项目原名 3s-ui，v1.3.1 之后改名为 cantabox，镜像、二进制、systemd 单元与目录都随之改名，旧版面板没法在面板里自己更新过来，要按下面手动迁一次。数据库原样沿用：账号、入站、用户、证书都在，面板路径也还是原来的（旧库缺省 `/3s-ui/`，可以在设置里改）。有两样不能沿用：改名前创建的 API Token 失效，要重新创建；改名前导出的备份导入不了，迁完重新导出一份。

**Docker**：

```bash
cd 旧的部署目录 && docker compose down        # 数据卷保留
docker volume ls | grep 3s-ui-data            # 记下旧卷名，照旧 README 装的是 3s-ui_3s-ui-data
```

换上新的 [`compose.yaml`](compose.yaml)，把最后的 `volumes:` 一段改成沿用旧卷，再 `docker compose up -d`：

```yaml
volumes:
  cantabox-data:
    external: true
    name: 3s-ui_3s-ui-data    # 上一步看到的旧卷名
```

**脚本 + systemd**（以 root 运行）：

```bash
systemctl disable --now 3s-ui
mv /var/lib/3s-ui /var/lib/cantabox
mkdir -p /etc/cantabox && mv /etc/3s-ui/3s-ui.env /etc/cantabox/cantabox.env
rm -rf /etc/3s-ui /usr/local/bin/3s-ui /etc/systemd/system/3s-ui.service && systemctl daemon-reload
# 证书记录里存的是绝对路径，跟着目录改（要装 sqlite3：dnf install sqlite 或 apt install sqlite3）
sqlite3 /var/lib/cantabox/panel.db "UPDATE certs SET cert_file = replace(cert_file, '/var/lib/3s-ui/', '/var/lib/cantabox/'), key_file = replace(key_file, '/var/lib/3s-ui/', '/var/lib/cantabox/')"
# 先建好新的服务用户并交出数据目录，安装脚本看到用户已存在就不再建
useradd --system --user-group --no-create-home --home-dir /var/lib/cantabox --shell /usr/sbin/nologin cantabox
chown -R cantabox:cantabox /var/lib/cantabox && userdel 3s-ui
sh install.sh --tarball ./cantabox-linux-amd64.tar.gz   # 或 INSTALL_BASE_URL=… sh install.sh
```

## API 调用

面板有一份手写的 OpenAPI 3.0 文档（`internal/httpapi/openapi.yaml`，随二进制发布），覆盖全部接口：登录后或带 API Token 访问 `GET /<面板路径>/api/v1/openapi.yaml` 取得，可导入 Redoc、Swagger UI、Postman 或用来生成客户端。令牌在面板的「设置 → 安全」创建（明文只显示一次），脚本这样调用：

```sh
BASE=https://面板域名/<面板路径>
TOKEN=cbx_…
curl -sS -H "Authorization: Bearer $TOKEN" $BASE/api/v1/core                       # 核心状态
curl -sS -H "Authorization: Bearer $TOKEN" $BASE/api/v1/traffic                    # 各用户累计流量
curl -sS -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d '{}' $BASE/api/v1/core/restart
curl -sS -X PATCH -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d '{"enabled":false}' $BASE/api/v1/inbounds/1
```

注意：变更状态的请求（包括没有请求体的 POST/DELETE）都要带 `Content-Type: application/json`；令牌只能访问普通接口，改账号、用户、设置、证书写入、备份、日志等标有 `x-session-only` 的接口只认登录会话（403 `session_required`）。订阅端点 `/sub/<令牌>` 在面板路径之外。

## 开发

需要 Go（版本见 `go.mod`）和 Node。`make build` 构建前端并编译出 `bin/cantabox`，`make test` 跑全部检查与测试，`make dev` 同时运行后端与 Vite 开发服务器。架构与关键流程见 [docs/architecture.md](docs/architecture.md)，约定与命令细节见 [CLAUDE.md](CLAUDE.md)。

## 许可证

本项目以 [GNU General Public License v3.0](LICENSE)（GPL-3.0）发布：可以自由使用、修改和分发（包括商用）；分发本项目或其修改版时，须同样以 GPL-3.0 提供源码。

Docker 镜像与安装包里附带的 sing-box 二进制来自 [SagerNet/sing-box](https://github.com/SagerNet/sing-box)，以其自身的 GPL-3.0 许可证发布。
