#!/usr/bin/env bash
set -euo pipefail

export CGO_ENABLED=0
export GOPATH="${SRC_DIR}/.gopath"
export GOCACHE="${SRC_DIR}/.gocache"

mkdir -p "${PREFIX}/bin"

go build \
  -trimpath \
  -ldflags "-s -w -X github.com/luizeduardocarvalho/genomehub/cmd.version=${PKG_VERSION}" \
  -o "${PREFIX}/bin/genomehub" \
  .
