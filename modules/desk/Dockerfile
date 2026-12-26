ARG GO_VERSION=1.27.4
FROM golang:${GO_VERSION}-alpine AS builder
WORKDIR /src
COPY sdk/go ./sdk/go
COPY modules/desk ./modules/desk
WORKDIR /src/modules/desk
RUN go mod download && CGO_ENABLED=0 GOOS=linux go build -mod=readonly -trimpath -ldflags="-s -w" -o /out/desk-module ./cmd/desk-module

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=builder /out/desk-module /app/desk-module
COPY modules/desk/module.yaml /app/module.yaml
ENV DESK_MODULE_ADDR=:8087 DESK_DATA_DIR=/data/desk
RUN mkdir -p /data/desk && chown 10001:10001 /data/desk
USER 10001
EXPOSE 8087
ENTRYPOINT ["/app/desk-module"]
