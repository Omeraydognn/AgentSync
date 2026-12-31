# Image of the coordination server.
FROM golang:1.27-bookworm AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=""
RUN CGO_ENABLED=1 go build -trimpath \
      -ldflags="-s -w ${VERSION:+-X main.version=$VERSION}" -o /out/agentsync ./cmd/agentsync

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --system --uid 10001 --create-home agentsync
COPY --from=builder /out/agentsync /usr/local/bin/agentsync
USER 10001

EXPOSE 8765
HEALTHCHECK --interval=15s --timeout=3s --start-period=5s --retries=3 \
  CMD sh -c 'curl -fsS "http://127.0.0.1:${PORT:-8765}/healthz" || exit 1'

ENTRYPOINT ["agentsync", "server"]
