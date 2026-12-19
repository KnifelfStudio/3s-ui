BIN := bin/cantabox
GO_FILES := cmd internal web/embed.go docs/embed.go

# 面板要求的 sing-box 核心：官方发行版没有编译 V2Ray API（with_v2ray_api），而按用户统计流量只能靠它，
# 所以要自己编译。其余 tag 是七种入站的需要：QUIC（Hysteria2、TUIC、Naive）、uTLS（Reality）；
# WireGuard 出站（Warp，5.4）要 with_wireguard，它的用户态网络栈要 with_gvisor。
SING_BOX_VERSION ?= 1.14.10
SING_BOX_TAGS := with_v2ray_api,with_quic,with_utls,with_clash_api,with_gvisor,with_wireguard
CORE_BIN := .tools/sing-box/sing-box

# 面板的版本号，链接进二进制（main.version）：HEAD 恰好是 v* 标签时取它（去掉 v），否则是 dev。
# dev 构建能运行，但比不了版本、不能自更新（6.5）。发版：打标签后 make release，或者 make release VERSION=0.7.0。
VERSION ?= $(or $(patsubst v%,%,$(shell git describe --tags --exact-match --match 'v*' 2>/dev/null)),dev)
PANEL_LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build frontend dev test core docker release

# 先构建前端（产物内嵌进二进制），再编译单个静态二进制。
build: frontend
	CGO_ENABLED=0 go build -trimpath -ldflags="$(PANEL_LDFLAGS)" -o $(BIN) ./cmd/cantabox

frontend: web/node_modules
	cd web && npm run build

web/node_modules: web/package-lock.json
	cd web && npm ci
	@touch $@

# 后端（:9527）与前端开发服务器（Vite）同时运行，Ctrl-C 一起退出。
dev: web/node_modules
	$(MAKE) -j2 dev-server dev-web

dev-server:
	go run ./cmd/cantabox

dev-web:
	cd web && npm run dev

# Go 包只列自己的目录：./... 会走进 web/node_modules，某个 npm 包带的 Go 文件出问题就会拖垮 vet 与测试。
GO_PKGS := ./cmd/... ./internal/... ./web ./docs

# Go 测试全部带 -race：限速器、会话、核心的守护与重启、Telegram 轮询都是并发代码，auth 还有专门的 race_test.go，
# 只有加了 -race 它们才真正被检查（需要 cgo，即本机有 C 编译器）。
test: web/node_modules
	sh scripts/install_test.sh
	@test -z "$$(gofmt -l $(GO_FILES))" || { echo "gofmt needed:"; gofmt -l $(GO_FILES); exit 1; }
	go vet $(GO_PKGS)
	go test -race $(GO_PKGS)
	cd web && npm run typecheck && npm test

# 编译面板要求的 sing-box（需要网络下载依赖，首次约几分钟），产物是 $(CORE_BIN)：
# 拷到数据目录的 core/sing-box，或在设置里指向它。真实核心的测试也用这个文件。
core:
	GOBIN=$(CURDIR)/.tools/sing-box-build go install -trimpath -tags $(SING_BOX_TAGS) \
		-ldflags "-s -w -buildid= -X github.com/sagernet/sing-box/constant.Version=$(SING_BOX_VERSION)" \
		github.com/sagernet/sing-box/cmd/sing-box@v$(SING_BOX_VERSION)
	mkdir -p $(dir $(CORE_BIN))
	mv .tools/sing-box-build/sing-box $(CORE_BIN)
	@rmdir .tools/sing-box-build

# 镜像里的核心版本与 tag 取自上面的变量，免得与 `make core` 的产物不一致。
docker:
	docker build --build-arg PANEL_VERSION=$(VERSION) --build-arg SING_BOX_VERSION=$(SING_BOX_VERSION) --build-arg SING_BOX_TAGS=$(SING_BOX_TAGS) -t cantabox:local .

# 非 Docker 安装包：dist/cantabox-linux-<架构>.tar.gz 及其 .sha256，里面是面板、自编译核心和 systemd 单元，
# 由 scripts/install.sh 安装（INSTALL_BASE_URL 指向放这些文件的地方，或用 --tarball 指定本地文件）。
# 把两个 tar.gz 传到 GitHub 仓库对应标签的 Release 上，已安装的面板就能在页面上检查并一键更新（6.5，取 GitHub 给的 sha256）。
# 核心要交叉编译，go install 在 GOBIN 有值时不允许这样做，所以清掉它。产物位置因构建机而异：交叉编译在
# $GOPATH/bin/linux_<架构>/，目标就是本机平台（如在 linux/amd64 上打 amd64）时直接在 $GOPATH/bin/。所以给每个架构
# 一个暂存目录里的 GOPATH（模块缓存仍用原来的，不重复下载），再从里面找出来：两种情况都对，也不会覆盖开发机 $GOPATH/bin 里的 sing-box。
# 模块缓存的路径要在循环前算好：写成同一条命令的前缀时，有的 sh（如 macOS 的 /bin/sh）会把前面的 GOPATH 带进命令替换，
# 缓存就落进暂存目录，里面的只读文件让最后的 rm -rf 失败。
RELEASE_ARCHS ?= amd64 arm64

release: frontend
	rm -rf dist
	mkdir -p dist
	set -e; modcache=$$(go env GOMODCACHE); for arch in $(RELEASE_ARCHS); do \
		stage=dist/stage-$$arch; mkdir -p $$stage; \
		GOOS=linux GOARCH=$$arch CGO_ENABLED=0 go build -trimpath -ldflags="$(PANEL_LDFLAGS)" -o $$stage/cantabox ./cmd/cantabox; \
		GOPATH=$(CURDIR)/$$stage/gopath GOMODCACHE="$$modcache" GOBIN= GOOS=linux GOARCH=$$arch CGO_ENABLED=0 \
			go install -trimpath -tags $(SING_BOX_TAGS) \
			-ldflags "-s -w -buildid= -X github.com/sagernet/sing-box/constant.Version=$(SING_BOX_VERSION)" \
			github.com/sagernet/sing-box/cmd/sing-box@v$(SING_BOX_VERSION); \
		find $$stage/gopath/bin -name sing-box -type f -exec mv {} $$stage/sing-box \; ; \
		test -f $$stage/sing-box || { echo "sing-box for $$arch not found under $$stage/gopath/bin"; exit 1; }; \
		cp scripts/cantabox.service $$stage/; \
		tar -czf dist/cantabox-linux-$$arch.tar.gz -C $$stage cantabox sing-box cantabox.service; \
		(cd dist && shasum -a 256 cantabox-linux-$$arch.tar.gz > cantabox-linux-$$arch.tar.gz.sha256); \
		rm -rf $$stage; \
	done
	@ls -l dist
