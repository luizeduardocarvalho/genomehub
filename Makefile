BINARY      := genomehub
PKG         := github.com/luizeduardocarvalho/genomehub/cmd
PREFIX      ?= /usr/local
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

.PHONY: all build install uninstall test vet fmt clean release-snapshot version

all: build

build:
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o $(BINARY) .

install: build
	install -d $(PREFIX)/bin
	install -m 0755 $(BINARY) $(PREFIX)/bin/$(BINARY)

uninstall:
	rm -f $(PREFIX)/bin/$(BINARY)

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w .

clean:
	rm -f $(BINARY)
	rm -rf dist

release-snapshot:
	goreleaser release --snapshot --clean

version:
	@echo $(VERSION) $(COMMIT) $(DATE)
