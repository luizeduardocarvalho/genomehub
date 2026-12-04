FROM golang:1.24-alpine AS build
ARG VERSION=dev
ARG COMMIT=none
ARG DATE=unknown
ARG BUILD_TAGS=""
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -tags "${BUILD_TAGS}" \
    -ldflags "-s -w -X github.com/luizeduardocarvalho/genomehub/cmd.version=${VERSION} -X github.com/luizeduardocarvalho/genomehub/cmd.commit=${COMMIT} -X github.com/luizeduardocarvalho/genomehub/cmd.date=${DATE}" \
    -o /genomehub .

FROM alpine:3.20
RUN apk add --no-cache curl ca-certificates && \
    adduser -D -u 10001 genomehub && \
    mkdir -p /data && chown genomehub:genomehub /data
COPY --from=build /genomehub /usr/local/bin/genomehub
USER genomehub
ENTRYPOINT ["genomehub"]
