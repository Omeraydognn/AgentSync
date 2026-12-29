# Multi-stage production build for the self-hosted AgentSync Central Coordination Server
FROM golang:1.24-bookworm AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o /out/agentsync ./cmd/agentsync

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --system --uid 10001 --create-home agentsync

COPY --from=builder /out/agentsync /usr/local/bin/agentsync
USER agentsync

EXPOSE 8765
HEALTHCHECK --interval=15s --timeout=3s --start-period=5s --retries=3 \
  CMD curl -fsS http://127.0.0.1:8765/healthz || exit 1

ENTRYPOINT ["agentsync", "server"]
CMD ["--listen", ":8765"]
