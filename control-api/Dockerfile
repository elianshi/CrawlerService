# control-api 镜像（T-P1-04；多阶段 → 非 root 精简镜像）
# 构建上下文：control-api/（compose: context ../control-api）
# 产出：/app/control-api（serve|version|healthcheck|migrate）、/app/migrate（compose migrate 服务用）
# 基础镜像 golang:1.26（CI go-version-file 基线 1.26，本机 1.26.2）。

# ── 构建阶段 ──
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/control-api ./cmd/control-api \
 && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/migrate ./cmd/migrate

# ── 运行阶段 ──
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/control-api /app/control-api
COPY --from=build /out/migrate /app/migrate
USER nonroot:nonroot
EXPOSE 8080 9090
ENTRYPOINT ["/app/control-api"]
CMD ["serve"]