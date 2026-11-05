ARG GO_VERSION=1.25
FROM golang:${GO_VERSION}-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/appdgo ./cmd/appdgo

FROM alpine:3.20
RUN apk add --no-cache ca-certificates \
    && addgroup -g 10001 appuser \
    && adduser -D -H -u 10001 -G appuser appuser \
    && mkdir -p /data \
    && chown appuser:appuser /data
COPY --from=build /out/appdgo /usr/local/bin/appdgo
COPY internal/timerwheel/LICENSE /usr/share/licenses/appdgo-timerwheel/LICENSE
COPY counters/LICENSE /usr/share/licenses/appdgo-counters/LICENSE
USER appuser
WORKDIR /app
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/appdgo"]
CMD ["-listen", "0.0.0.0:8080", "-db", "/data/appdgo.sqlite"]
