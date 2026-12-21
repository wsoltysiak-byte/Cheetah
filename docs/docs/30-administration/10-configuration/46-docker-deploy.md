# Deploy Cheetah with Docker Compose

The [Docker deployment bundle](https://github.com/wsoltysiak-byte/Cheetah/tree/main/contrib/deploy/docker) builds the server (including the web UI), agent, and optional CLI from source for `linux/amd64` and `linux/arm64`. The default stack runs SQLite in WAL mode on a named volume and one Docker agent. Use Docker with BuildKit and Docker Compose v2.20 or newer.

## Quickstart

From the root of your Cheetah checkout:

```sh
cd contrib/deploy/docker
umask 077
cp .env.example .env
openssl rand -hex 32
```

Put the generated secret in `.env` as `CHEETAH_AGENT_SECRET`. Set `CHEETAH_HOST` to the public URL, enable one [forge](./12-forges/11-overview.md), and fill in the OAuth client ID and secret. Register `<CHEETAH_HOST>/authorize` with the forge. On Linux, set `DOCKER_GID` to the numeric group of the daemon socket (for example, `stat -c '%g' /var/run/docker.sock`). Both app containers run as non-root users; the agent uses this supplementary group to connect to Docker.

```sh
docker compose up -d --build
docker compose ps
```

The HTTP port defaults to `127.0.0.1:8000`; use a TLS reverse proxy for public access. `CHEETAH_BIND_HOST` and `CHEETAH_HTTP_PORT` control the host-side binding, and gRPC stays on the Compose network. A mounted Docker socket gives the agent control of that daemon; use a dedicated CI host or VM.

## Apple Silicon

Select an ARM64 Docker context in OrbStack, Colima, or Docker Desktop. Try the default `/var/run/docker.sock` bind first; the mount source must be visible to the Linux daemon, not just the macOS Docker client. The bundle lists alternate socket paths and how to check the group inside the agent. On an M4 Pro with 32 GB of memory, set [`CHEETAH_PROFILE=mac-m4-pro-32gb`](./45-mac-m4-pro.md) for workspace tmpfs and concurrency defaults. Allocate enough VM memory for tmpfs and parallel jobs. Warm pooling is a separate opt-in and cannot be used with [Docker build cache mounts](./36-build-cache.md) on the same agent.

## Optional profiles

- **Postgres:** generate a separate password, set `CHEETAH_DATABASE_DRIVER=postgres` and the Postgres data source in `.env`, then run `docker compose --profile postgres up -d --build`. The bundle runs PostgreSQL 17 with a private listener and persistent data volume. It does not migrate an existing SQLite database.
- **BuildKit:** run `docker compose --profile buildkit up -d` for a local BuildKit worker and a Docker Hub pull-through mirror. The builder exposes a Unix socket on a volume, not a TCP port. Give socket access only to trusted clients. Pipelines must explicitly use this builder; it does not change the Docker daemon's default builder or mirror.

- **Monitoring:** generate two separate random secrets and set `CHEETAH_PROMETHEUS_AUTH_TOKEN` and `CHEETAH_GRAFANA_ADMIN_PASSWORD` in `.env`, then run `docker compose --profile monitoring up -d --build`. Neither secret is required for a default deployment. Without the token, Cheetah returns 404 at `/metrics`; with it, Prometheus scrapes that endpoint using bearer authentication.

Profiles can be combined by passing multiple `--profile` flags.

### Monitoring dashboard

Sign in at `http://127.0.0.1:3000` as `admin` (or `CHEETAH_GRAFANA_ADMIN_USER`) using the configured password. Grafana OSS opens directly to the provisioned **Cheetah Pipeline Overview**. Its KPI strip shows running steps, queue backlog, one-hour success rate, p95 pipeline duration, connected workers and total pipelines. The charts cover outcomes, queue pressure and wait time, duration percentiles, repositories and users, throughput, and server CPU, memory and Go runtime health. It refreshes every 15 seconds; the latency panels populate as pipelines run, not from past builds.

Prometheus is at `http://127.0.0.1:9090` and has no UI authentication. Both host ports bind to loopback by default; use `CHEETAH_PROMETHEUS_PORT` or `CHEETAH_GRAFANA_PORT` to avoid port conflicts, and keep Prometheus on a trusted interface. The `prometheus-data` and `grafana-data` volumes preserve metrics and Grafana settings respectively. The configured Grafana admin password only initializes a new Grafana database.

## Upgrades, backups and troubleshooting

Before upgrading the checkout, back up `.env` securely and back up the database. For SQLite, stop the server and archive its entire `server-data` volume, including any WAL files. For PostgreSQL, use `pg_dump`. The [bundle README](https://github.com/wsoltysiak-byte/Cheetah/tree/main/contrib/deploy/docker#upgrades-and-backups) has exact commands and restore instructions. Keep the Compose project name when rebuilding and keep using any enabled profiles. Do not run `docker compose down -v` unless you want to delete the volumes.

If the server fails to start, inspect `docker compose logs cheetah-server` for forge or database settings. If the agent cannot reach Docker, check the socket path and its group on the daemon side; do not make the socket world-writable. If login works but events never arrive, verify that the forge can reach `CHEETAH_HOST` and that the proxy routes requests to the server.
