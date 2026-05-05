# Build the Go dynamic module as a C-shared library (.so / .dylib) that Envoy
# can dlopen via the dynamic_modules stats sink extension.
#
# Requires: Go 1.25+, a C toolchain (cgo), and a local checkout of Envoy that
# contains the Go SDK referenced by the `replace` directive in go.mod.

OUT_DIR ?= build
MODULE_NAME ?= envoy_http_stats_sink

UNAME_S := $(shell uname -s)
ifeq ($(UNAME_S),Darwin)
	SO_EXT := dylib
else
	SO_EXT := so
endif

LIB := $(OUT_DIR)/lib$(MODULE_NAME).$(SO_EXT)
LINUX_LIB := $(OUT_DIR)/lib$(MODULE_NAME).linux.so

RECEIVER := $(OUT_DIR)/stats-receiver
RECEIVER_ADDR ?= :18080

UPSTREAM := $(OUT_DIR)/upstream
UPSTREAM_ADDR ?= :18081

# Cross-build settings. LINUX_ARCH is either amd64 or arm64.
LINUX_ARCH ?= amd64
GO_IMAGE ?= golang:1.26-bookworm
# Resolved from the `replace` directive in go.mod so the container mounts the
# Envoy Go SDK at the exact path go.mod expects.
ENVOY_SDK_PATH := $(shell awk '/^replace .* => / { print $$NF }' go.mod)

.PHONY: all build build-linux receiver run-receiver upstream run-upstream clean tidy

all: build receiver upstream

build: $(LIB)

$(LIB): http_sink.go go.mod
	@mkdir -p $(OUT_DIR)
	CGO_ENABLED=1 go build -buildmode=c-shared -o $(LIB) .
	@echo "Built $(LIB)"

# Cross-build a Linux ELF .so inside a Docker container. The host path from
# the `replace` directive is bind-mounted at the same path inside the
# container so go.mod's relative/absolute references resolve identically.
# Override LINUX_ARCH=arm64 for aarch64 Envoys.
build-linux: http_sink.go go.mod
	@if [ -z "$(ENVOY_SDK_PATH)" ]; then \
		echo "ERROR: could not parse replace directive from go.mod"; exit 1; \
	fi
	@mkdir -p $(OUT_DIR)
	docker run --rm \
		--platform linux/$(LINUX_ARCH) \
		-v "$(CURDIR)":/src \
		-v "$(ENVOY_SDK_PATH)":"$(ENVOY_SDK_PATH)":ro \
		-w /src \
		-e CGO_ENABLED=1 \
		-e GOOS=linux \
		-e GOARCH=$(LINUX_ARCH) \
		-e GOCACHE=/tmp/.gocache \
		-e GOMODCACHE=/tmp/.gomodcache \
		$(GO_IMAGE) \
		go build -buildmode=c-shared -o $(LINUX_LIB) .
	@echo "Built $(LINUX_LIB) (linux/$(LINUX_ARCH))"

receiver: $(RECEIVER)

$(RECEIVER): receiver/main.go go.mod
	@mkdir -p $(OUT_DIR)
	go build -o $(RECEIVER) ./receiver
	@echo "Built $(RECEIVER)"

run-receiver: $(RECEIVER)
	$(RECEIVER) -addr $(RECEIVER_ADDR)

upstream: $(UPSTREAM)

$(UPSTREAM): upstream/main.go go.mod
	@mkdir -p $(OUT_DIR)
	go build -o $(UPSTREAM) ./upstream
	@echo "Built $(UPSTREAM)"

run-upstream: $(UPSTREAM)
	$(UPSTREAM) -addr $(UPSTREAM_ADDR)

tidy:
	go mod tidy

clean:
	rm -rf $(OUT_DIR)
