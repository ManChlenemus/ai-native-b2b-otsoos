FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/mcp-demo ./cmd/mcp-demo
COPY internal/mcp ./internal/mcp
COPY internal/mcpdemo ./internal/mcpdemo
COPY sandbox ./sandbox
COPY shell ./shell
RUN --mount=type=cache,target=/root/.cache/go-build --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 GOOS=linux GOTOOLCHAIN=local go build -buildvcs=false -trimpath -o /out/mcp-demo ./cmd/mcp-demo

FROM alpine:3.22
COPY --from=build --chmod=0555 /out/mcp-demo /usr/local/bin/mcp-demo
