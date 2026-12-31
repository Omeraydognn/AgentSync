# Running your own server

The server is one process without a database. It needs a port, a token and, if it is reachable from the internet, TLS.

## Start it

**Docker Compose**, from a clone of this repository:

```bash
export AGENTSYNC_TOKEN="$(openssl rand -hex 32)"
docker compose up -d
```

**Container image**, published with every release from 1.5.0 on:

```bash
docker run -d --restart unless-stopped -p 8765:8765 -e AGENTSYNC_TOKEN ghcr.io/omeraydognn/agentsync:latest
```

**Kubernetes**: [`deploy/k8s/deployment.yaml`](../deploy/k8s/deployment.yaml), after creating the secret named at its top.

**Fly.io / Render**: `fly.toml` and `render.yaml` are in the repository. Choose your own app name in `fly.toml`, and set `AGENTSYNC_TOKEN` as a secret. Free plans are fine for trying it, not for teams.

| Option | Default | Meaning |
|---|---|---|
| `--listen` | `:8765`, or `:$PORT` | Address |
| `--token`, `AGENTSYNC_TOKEN` | none | Required from every client. Without it anybody can use the server |
| `--max-conns` | 10000 | Connection limit |
| `--max-conns-per-ip` | 200 | Connections per IP address (IPv6: per /64 network), and new ones per minute. Clients that send the right token are exempt, so an office behind one address is not affected. 0 = no limit |
| `--client-ip-header`, `AGENTSYNC_CLIENT_IP_HEADER` | none | Header in which your proxy passes the client address; see below |
| `--history-mb` | 128 | Memory for changes that reconnecting clients may have missed, all rooms together |
| `--ttl` | 2m | Lock duration if the agent does not ask for another |
| `--allow-code-sync` | off | Relay unencrypted code from clients that use `--sync-code` |

## TLS

Clients connect to `wss://your-host/ws`. The proxy must pass WebSocket upgrades and must not cut idle connections in less than 30 seconds; the server sends a ping every 20.

Caddy gets a certificate by itself:

```text
sync.example.com {
    reverse_proxy 127.0.0.1:8765
}
```

nginx:

```nginx
server {
    listen 443 ssl;
    server_name sync.example.com;
    ssl_certificate     /etc/ssl/sync.example.com.pem;
    ssl_certificate_key /etc/ssl/sync.example.com.key;

    location / {
        proxy_pass http://127.0.0.1:8765;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_read_timeout 120s;
    }
}
```

**Client addresses.** Behind a proxy the server sees only the address of the proxy. Without a token, tell it where the real one is: `X-Forwarded-For` for Caddy, and for nginx after adding `proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;`. `render.yaml` and `fly.toml` contain the right header for those hosts. Set this only if clients cannot reach the server except through the proxy, because they could make up the header otherwise. If the server gets requests from a private address and does not know the header, it does not limit them and writes a hint to the log.

Two connections per teammate pass through nginx: raise `worker_connections` (default 768 or 1024) for more than a few hundred people.

## Connect the team

```bash
agentsync create --server wss://sync.example.com --token "$AGENTSYNC_TOKEN"
```

`agentsync code` prints the command for teammates. Send them the token separately.

## Sizing

A laptop (Apple M4) handled 1000 clients in one room with 20 changes per second, using less than 200 MB of memory; see the [measurements](../README.md#how-many-people-can-it-handle).

What matters is outgoing traffic:

```text
bytes per second = members of the room x changes per second in it x size of a change
```

A change carries the old and new version of the file and a diff, compressed and encrypted: usually a few KB for source files. 1000 people in **one** room, with 20 changes per second at 4 KB, need about 80 MB/s. The same people in 100 branch rooms need a hundredth of that. For very large teams keep `--branch-scope` on, which is the default.

Allow one file descriptor per client (`ulimit -n`, at least 2000 for 1000 people).

## Restarts and updates

Rooms live in memory. When the server restarts, clients reconnect within seconds, send what the server has not acknowledged and take their locks again. Somebody who was offline *before* the restart cannot get the older changes any more; they see a warning telling them to `git pull`.

For the same reason run **exactly one instance**. Two instances behind a load balancer would split the team. To spread the load, give different projects different servers.

Update the server before the clients.

## Monitoring

- `/healthz`: JSON for liveness probes, no token needed.
- `/metrics`: Prometheus format, no token needed. Contains totals only, no names. Worth watching: `agentsync_connections`, `agentsync_slow_client_disconnects_total` (network too slow for the traffic), `agentsync_rejected_connections_total`, `agentsync_history_bytes`.
- `/`: a small live dashboard; it asks for the token. Without a token, open `/?workspace=<room id>`; `agentsync status` shows the ID.
