<div align="center">

# CantaBox

A lightweight server panel for sing-box: a single binary backed by SQLite, deployed with one command.

[![License](https://img.shields.io/badge/license-GPL--3.0-blue)](LICENSE)
[![Docker](https://img.shields.io/docker/v/knifelfpro/cantabox?label=docker&sort=semver)](https://hub.docker.com/r/knifelfpro/cantabox)
[![sing-box](https://img.shields.io/badge/sing--box-1.14-7b61ff)](https://github.com/SagerNet/sing-box)

[简体中文](README.md) | **English**

</div>

![Overview](docs/screenshots/en/overview.webp)

<p>
  <img src="docs/screenshots/en/inbounds.webp" width="49%" alt="Inbounds">
  <img src="docs/screenshots/en/users.webp" width="49%" alt="Users">
  <img src="docs/screenshots/en/light.webp" width="76%" alt="Light theme">
  <img src="docs/screenshots/en/subscription.webp" width="22%" alt="Subscription page">
</p>

> Domains, users and traffic in the screenshots are demo data.

## Features

- **Protocols**: VLESS (Reality), VMess, Trojan, Hysteria2 (port hopping), TUIC, AnyTLS, Naive, Snell; WebSocket, HTTPUpgrade and gRPC transports, multiplexing
- **Users**: traffic quotas, expiry dates and monthly resets; users are suspended when they run out or expire, and re-enabled automatically
- **Subscriptions**: Clash Meta, sing-box and v2ray, detected from the client, with remaining-traffic headers and built-in routing rules; share links, QR codes and a subscription page for your users
- **Monitoring**: per-user traffic trends, live connections (with disconnect), server status, inbound port health checks
- **Certificates**: automatic issuance and renewal (HTTP-01 / Cloudflare DNS-01, wildcards included), or upload your own
- **Routing**: outbounds (SOCKS, HTTP, Shadowsocks, WireGuard, Tor, groups), one-click Warp, route rules and DNS
- **Security**: default credentials must be changed on first login, 2FA, login rate limiting, Turnstile, API tokens, custom panel path
- **Operations**: backup and restore (scheduled uploads to WebDAV / S3), core upgrade and rollback, panel self-update, live logs, Telegram alerts and bot
- **Diagnostics assistant**: one-click checks for DNS, certificates, ports and reachability; chat with any OpenAI-compatible model to troubleshoot
- **Safe by default**: every change is validated with `sing-box check`, and a core that fails to start is rolled back automatically
- Chinese and English UI, dark and light themes, mobile friendly

## Quick start

With Docker and Docker Compose:

```bash
mkdir cantabox && cd cantabox
curl -fsSLO https://raw.githubusercontent.com/KnifelfStudio/cantabox/main/compose.yaml
docker compose up -d
```

Open `http://<server IP>:9527/cantabox/`, sign in with `admin` / `admin` and replace both the username and the password when prompted. Allow port 9527 and the inbound ports you create through your firewall.

Then: **set the node address → issue a certificate (skip it with Reality) → create an inbound → create a user → share the subscription**. See the [user guide](docs/guide.md) (Chinese) for details.

<details>
<summary>Without Docker: script + systemd (Rocky Linux 9 / Debian family)</summary>

Download `cantabox-linux-<amd64|arm64>.tar.gz` for your architecture from [Releases](https://github.com/KnifelfStudio/cantabox/releases) (or build it with `make release`), then:

```bash
curl -fsSLO https://raw.githubusercontent.com/KnifelfStudio/cantabox/main/scripts/install.sh
sudo sh install.sh --tarball ./cantabox-linux-amd64.tar.gz
```

Run the same command again to upgrade. The service is `cantabox`, data lives in `/var/lib/cantabox` and runtime options in `/etc/cantabox/cantabox.env`.

</details>

## Configuration

| Variable | Description |
|---|---|
| `PANEL_LISTEN` | Listen address. By default all addresses, on the port from the panel settings (9527); `127.0.0.1:9527` makes it local only |
| `PANEL_PROXY_PROTOCOL` | Set to `true` behind a reverse proxy that sends PROXY protocol, so login rate limiting sees the real client IP |
| `TZ` | Time zone; quotas reset at its midnight |

The panel serves HTTPS on its own port: set the panel domain in the settings and issue a certificate for it on the Certificates page. No reverse proxy needed.

## Common commands

```bash
docker compose pull && docker compose up -d           # upgrade (script installs can update from the panel)
docker compose exec cantabox cantabox reset-admin     # forgot the password or panel path
```

## API

The OpenAPI document is at `GET /<panel path>/api/v1/openapi.yaml`. Create an API token under Settings → Security, then:

```bash
curl -H "Authorization: Bearer cbx_…" https://<panel host>/<panel path>/api/v1/traffic
```

Write requests need `Content-Type: application/json`. Endpoints marked `x-session-only` (account, users, settings and so on) accept a signed-in session only, not a token.

## Development

Requires Go and Node. `make build` builds, `make test` runs every check, `make dev` starts the dev environment. See [docs/architecture.md](docs/architecture.md) (Chinese) for the architecture.

## License

[GPL-3.0](LICENSE). The sing-box binary shipped in the image and packages comes from [SagerNet/sing-box](https://github.com/SagerNet/sing-box), also under GPL-3.0.
