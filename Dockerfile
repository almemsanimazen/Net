# MikroTik AIOPS — small multi-stage image (linux/arm64 for RB5009)
FROM golang:1.25-alpine AS build
RUN apk add --no-cache ca-certificates
WORKDIR /src
COPY go.mod ./
COPY *.go ./
COPY web ./web
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/aiops .

# Alpine (not scratch) so `/container/shell aiops` works for troubleshooting.
FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata
COPY --from=build /out/aiops /aiops
# RouterOS does not inject a resolver into containers, so ship a working one:
# 172.18.0.1 is the RouterOS bridge (DNS with allow-remote-requests=yes).
COPY deploy/resolv.conf /etc/resolv.conf
VOLUME ["/data"]
EXPOSE 8080
ENTRYPOINT ["/aiops"]
