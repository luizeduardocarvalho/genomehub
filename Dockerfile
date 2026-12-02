# ── build ──────────────────────────────────────────────────────────────────
FROM golang:1.24-alpine AS build
ARG VERSION=dev
ARG COMMIT=none
ARG DATE=unknown
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# pure-Go deps (badger, blake3) → static binary, no libc needed at runtime
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X github.com/luizeduardocarvalho/genomehub/cmd.version=${VERSION} -X github.com/luizeduardocarvalho/genomehub/cmd.commit=${COMMIT} -X github.com/luizeduardocarvalho/genomehub/cmd.date=${DATE}" \
    -o /genomehub .

# ── runtime ────────────────────────────────────────────────────────────────
FROM alpine:3.20
# curl is only for the compose healthcheck / manual poking; ca-certs for TLS
RUN apk add --no-cache curl ca-certificates && \
    adduser -D -u 10001 genomehub && \
    mkdir -p /data && chown genomehub:genomehub /data
COPY --from=build /genomehub /usr/local/bin/genomehub
USER genomehub
# nodes serve and download; data lives under /data (mounted store + catalog)
ENTRYPOINT ["genomehub"]
