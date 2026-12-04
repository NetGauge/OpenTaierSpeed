# ---------- 构建阶段 ----------
# Go 1.26（go.mod 要求 >=1.26.0）；GOTOOLCHAIN=auto 允许在缺省时自动取用所需工具链
FROM golang:1.26-alpine AS builder

WORKDIR /src
ENV CGO_ENABLED=0 GOOS=linux GOFLAGS=-mod=readonly \
    GOTOOLCHAIN=auto \
    GOPROXY=https://goproxy.cn,direct

COPY go.mod go.sum ./
RUN go mod download

ARG VERSION=dev
COPY . .
RUN go build -trimpath \
      -ldflags="-s -w -X taierspeedtest/cmd.version=${VERSION}" \
      -o /out/speedtest .

# ---------- 运行阶段 ----------
FROM alpine:latest

RUN apk add --no-cache ca-certificates tzdata \
    && cp /usr/share/zoneinfo/Asia/Shanghai /etc/localtime \
    && echo "Asia/Shanghai" > /etc/timezone \
    && apk del tzdata

COPY --from=builder /out/speedtest /app/speedtest

EXPOSE 8080
ENTRYPOINT ["/app/speedtest"]
CMD ["serve"]
