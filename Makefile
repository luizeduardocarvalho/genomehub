BINARY      := genomehub
PKG         := github.com/luizeduardocarvalho/genomehub/cmd
PREFIX      ?= /usr/local
BUILD_TAGS  ?=
VERSION     := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT      := $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE        := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS     := -s -w \
	-X $(PKG).version=$(VERSION) \
	-X $(PKG).commit=$(COMMIT) \
	-X $(PKG).date=$(DATE)

ifneq ($(strip $(DEFAULT_REGISTRY)),)
LDFLAGS += -X $(PKG).defaultRegistry=$(DEFAULT_REGISTRY)
endif
ifneq ($(strip $(DEFAULT_TRACKER)),)
LDFLAGS += -X $(PKG).defaultTracker=$(DEFAULT_TRACKER)
endif
ifneq ($(strip $(DEFAULT_VERIFY_KEY)),)
LDFLAGS += -X $(PKG).defaultVerifyKey=$(DEFAULT_VERIFY_KEY)
endif

.PHONY: all build build-beta install uninstall test test-beta vet fmt clean release-snapshot release-snapshot-beta version

all: build

build:
	CGO_ENABLED=0 go build -trimpath $(if $(strip $(BUILD_TAGS)),-tags '$(BUILD_TAGS)',) -ldflags '$(LDFLAGS)' -o $(BINARY) .

build-beta:
	$(MAKE) build BUILD_TAGS=agent

install: build
	install -d $(PREFIX)/bin
	install -m 0755 $(BINARY) $(PREFIX)/bin/$(BINARY)

uninstall:
	rm -f $(PREFIX)/bin/$(BINARY)

test:
	go test ./...

test-beta:
	go test -tags agent ./...

vet:
	go vet ./...
	go vet -tags agent ./...

fmt:
	gofmt -w .

clean:
	rm -f $(BINARY)
	rm -rf dist

release-snapshot:
	goreleaser release --snapshot --clean

release-snapshot-beta:
	GENOMEHUB_BUILD_TAGS=agent goreleaser release --snapshot --clean

version:
	@echo $(VERSION) $(COMMIT) $(DATE)
