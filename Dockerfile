# ---------- 构建阶段 ----------
FROM golang:1.23-alpine AS builder

WORKDIR /src
ENV CGO_ENABLED=0 GOOS=linux GOFLAGS=-mod=readonly \
    GOPROXY=https://goproxy.cn,direct

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN go build -trimpath -ldflags="-s -w" -o /out/speedtest .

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
