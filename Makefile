.PHONY: all deps web build test check run dev clean

# 国内网络默认用镜像，可以用 make GOPROXY=https://proxy.golang.org,direct 覆盖
GOPROXY ?= https://goproxy.cn,direct
# npm 默认用腾讯镜像：npmmirror 对新发布的包有同步延迟，会 404。
# 覆盖示例：make web NPM_REGISTRY=https://registry.npmjs.org
NPM_REGISTRY ?= https://mirrors.cloud.tencent.com/npm
VERSION ?= $(shell git describe --tags --exact-match HEAD 2>/dev/null || echo dev)
export GOPROXY

all: build

# 下载 Go 依赖、生成 go.sum
deps:
	go mod tidy

# 打包前端到 web/dist（会被嵌进 Go 二进制）
web:
	cd web && if [ -f package-lock.json ]; then npm ci --registry=$(NPM_REGISTRY); else npm install --registry=$(NPM_REGISTRY); fi
	cd web && npm run build
	touch web/dist/.gitkeep

# 编译出单个可执行文件 bin/agentgate（纯 Go，不需要 C 编译器）
build: deps web
	CGO_ENABLED=0 go build -trimpath -ldflags '-X main.version=$(VERSION)' -o bin/agentgate ./cmd/agentgate

test: deps
	go vet ./...
	go test ./...

check: test
	cd web && npm run typecheck

# 本地运行（数据放在 ./data，主密钥放在 ./data/master.key）
run: build
	@mkdir -p data && chmod 700 data
	@[ -f data/master.key ] || (umask 077 && ./bin/agentgate genkey > data/master.key)
	addr=$${AG_ADDR:-0.0.0.0:8080}; ip=$$(hostname -I 2>/dev/null | awk '{print $$1}'); \
	AG_MASTER_KEY="$$(cat data/master.key)" AG_ADDR="$$addr" \
	AG_PUBLIC_URL="$${AG_PUBLIC_URL:-http://$${ip:-127.0.0.1}:$${addr##*:}}" \
	./bin/agentgate serve

clean:
	rm -rf bin web/node_modules
	find web/dist -mindepth 1 ! -name .gitkeep -delete 2>/dev/null || true
