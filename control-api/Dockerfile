# control-api 镜像（T-P1-04；多阶段 → 非 root 精简镜像）
# 构建上下文：仓库根（compose: context: ../ + dockerfile: control-api/Dockerfile）
# 产出：/app/control-api（serve|version|healthcheck|migrate）、/app/migrate（compose migrate 服务用）
# 基础镜像 golang:1.26（CI go-version-file 基线 1.26，本机 1.26.2）。
# 注意：migrations 模块经 go.work/replace 引用，需同时拷贝 go.work 与 migrations/。

# ── 构建阶段 ──
FROM golang:1.26 AS build
WORKDIR /src
COPY go.work ./
COPY control-api/go.mod control-api/go.sum ./control-api/
COPY migrations/go.mod ./migrations/
WORKDIR /src/control-api
RUN go mod download
WORKDIR /src
COPY control-api ./control-api
COPY migrations ./migrations
WORKDIR /src/control-api
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/control-api ./cmd/control-api \
 && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/migrate ./cmd/migrate

# ── 运行阶段 ──
# 注意：不设 ENTRYPOINT——compose migrate 服务以 command: ["/app/migrate","up"]
# 直接执行二进制；control-api 服务以 command: ["/app/control-api","serve"] 启动。
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/control-api /app/control-api
COPY --from=build /out/migrate /app/migrate
USER nonroot:nonroot
EXPOSE 8080 9090
CMD ["/app/control-api", "serve"]