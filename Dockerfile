# syntax=docker/dockerfile:1

# 三个构建阶段互不依赖，BuildKit 会并行执行；最终镜像只带两个二进制。
# 编译阶段固定在构建机的原生平台（$BUILDPLATFORM）上，用 GOOS/GOARCH 交叉编译到目标架构：
# 多架构构建时不用 QEMU 模拟 Go 编译，只有最终阶段的 apk 在模拟下跑。

# 与 Makefile 的 SING_BOX_VERSION / SING_BOX_TAGS 保持一致（`make docker` 会把它们作为参数传进来）。
ARG SING_BOX_VERSION=1.14.10
ARG SING_BOX_TAGS=with_v2ray_api,with_quic,with_utls,with_clash_api,with_gvisor,with_wireguard

FROM --platform=$BUILDPLATFORM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# 面板要求的 sing-box：官方发行版不带 with_v2ray_api，流量统计要靠它，所以自编译。
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS core
ARG SING_BOX_VERSION
ARG SING_BOX_TAGS
ARG TARGETOS
ARG TARGETARCH
ARG TARGETVARIANT
# go install 在 GOBIN 有值时拒绝交叉编译，所以不设；产物在 /go/bin（原生）或 /go/bin/<os>_<arch>/（交叉）。
# TARGETVARIANT 是 v7 这样的形式，GOARM 只要数字；非 arm 架构它是空的。
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} CGO_ENABLED=0 go install -trimpath -tags "$SING_BOX_TAGS" \
    -ldflags "-s -w -buildid= -X github.com/sagernet/sing-box/constant.Version=$SING_BOX_VERSION" \
    github.com/sagernet/sing-box/cmd/sing-box@v$SING_BOX_VERSION \
    && mkdir /out && find /go/bin -name sing-box -type f -exec mv {} /out/sing-box \;

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS panel
# 面板的版本号（`make docker` 与 CI 传进来）；dev 构建能运行，只是比不了版本。
ARG PANEL_VERSION=dev
ARG TARGETOS
ARG TARGETARCH
ARG TARGETVARIANT
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist web/dist
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$PANEL_VERSION" -o /out/cantabox ./cmd/cantabox

FROM alpine:3.22
# tzdata：配额的重置日按 TZ 的本地零点算；ca-certificates：核心与后续的证书/更新请求要校验对端；
# nftables：Hysteria2 端口跳跃的端口转发（需要容器带 NET_ADMIN，见 compose.yaml）；
# tor：Tor 出站由核心拉起它（核心里没有内置 Tor，只认 PATH 里的 tor 命令）。
RUN apk add --no-cache ca-certificates tzdata nftables tor \
    && install -d -m 0700 /data
COPY --from=panel /out/cantabox /usr/local/bin/cantabox
# 内置核心只是"初始版本"：入口脚本在数据卷里还没有核心时才复制，之后的升级与回滚只动数据卷。
COPY --from=core /out/sing-box /usr/local/share/cantabox/sing-box
COPY deploy/entrypoint.sh /usr/local/bin/entrypoint.sh

# 面板与核心以容器里的 root 运行：证书的 HTTP-01 验证要监听 80 端口，入站也可能用 1024 以下的端口。
# PANEL_DEPLOY 让面板知道自己在容器里：只提示换镜像（docker compose pull && docker compose up -d），不自更新。
ENV PANEL_DATA_DIR=/data PANEL_DEPLOY=docker
VOLUME /data
ENTRYPOINT ["entrypoint.sh"]
CMD ["cantabox"]
