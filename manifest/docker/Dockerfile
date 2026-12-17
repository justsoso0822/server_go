# syntax=docker/dockerfile:1.7

# ---- 构建阶段 ----
FROM golang:1.26-alpine AS build
WORKDIR /app

ARG GOPROXY=https://proxy.golang.org,direct
ARG GOSUMDB=sum.golang.org
ARG GOPRIVATE=
ENV GOPROXY=${GOPROXY} \
    GOSUMDB=${GOSUMDB} \
    GOPRIVATE=${GOPRIVATE}

RUN apk add --no-cache ca-certificates

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY . .
ARG APP_VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux go build -ldflags "-X app/handler.buildVersion=${APP_VERSION}" -o main .

# ---- 运行阶段 ----
# APP_PORT: 应用监听端口，构建时通过 --build-arg APP_PORT=xxx 注入
FROM alpine:3.20
ARG APP_VERSION=dev
LABEL org.opencontainers.image.version=${APP_VERSION}
ARG APP_PORT=7001
ENV APP_PORT=${APP_PORT}
WORKDIR /app
ENV TZ=Asia/Shanghai

RUN apk add --no-cache ca-certificates tzdata wget && \
    addgroup -S -g 10001 app && adduser -S -D -H -u 10001 -G app app && \
    mkdir -p /app/manifest/config

COPY --from=build /app/main .
USER 10001:10001

EXPOSE ${APP_PORT}
HEALTHCHECK --interval=5s --timeout=5s --start-period=10s --retries=5 \
    CMD { [ -z "$APP_COLOR" ] || test -f /tmp/release-enabled; } && \
        wget -q -O /dev/null http://127.0.0.1:${APP_PORT}/health/ready || exit 1
ENTRYPOINT ["./main"]
