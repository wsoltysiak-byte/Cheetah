# Deploy Cheetah with Docker Compose

This bundle builds the Cheetah server (including the web UI and SQLite), agent, and CLI from this checkout for `linux/amd64` and `linux/arm64`. The default stack runs the server with SQLite in WAL mode and one Docker agent. You need a Linux Docker engine with BuildKit and Docker Compose v2.20 or newer.

## Quickstart

From the repository root:

```sh
cd contrib/deploy/docker
umask 077
cp .env.example .env
openssl rand -hex 32
```

1. Put the generated value in `.env` as `CHEETAH_AGENT_SECRET`. Compose rejects an unset or empty agent secret. Keep this file private; it also holds the forge credentials.
2. Set `CHEETAH_HOST` to the URL your users and forge can reach. Register an OAuth application on [the forge](../../../docs/docs/30-administration/10-configuration/12-forges/11-overview.md) with `<CHEETAH_HOST>/authorize` as the callback URL. Enable exactly one forge in `.env` and enter the client ID and secret. Set `CHEETAH_ADMIN` to your forge login if you need administrator access.
3. On Linux, set `DOCKER_GID` to the numeric group of the mounted socket (`stat -c '%g' /var/run/docker.sock` for the default socket). Adjust `DOCKER_SOCK` if you use another socket. The agent runs as UID/GID `10001:10001` and gets `DOCKER_GID` as a supplementary group.
4. Start the stack and check its status:

   ```sh
   docker compose up -d --build
   docker compose ps
   ```

The UI is published on `127.0.0.1:8000` by default. For public webhooks and logins, put a TLS reverse proxy in front of it and set `CHEETAH_HOST` to the public HTTPS URL. Change `CHEETAH_BIND_HOST` or `CHEETAH_HTTP_PORT` only if the proxy needs a different host address or port. The agent connects to `cheetah-server:9000` on the Compose network; gRPC is not published.

Access to the Docker socket gives the agent control over the daemon regardless of the agent's UID. Use a dedicated Docker host or VM for CI and grant privileged workflows and host mounts only to trusted repositories. Never make the socket world-writable to fix permissions.

To build the optional CLI image, run this from the repository root:

```sh
docker buildx build --load --target cli -t cheetah-cli:local -f contrib/deploy/docker/Dockerfile .
docker run --rm cheetah-cli:local --help
```

## Mac M4 Pro

Use OrbStack, Colima, or Docker Desktop with an ARM64 Linux VM and select its Docker context before starting Compose. Leave the platform unset to build native ARM64 images. The build stages cross-compile when targeting the other architecture; they do not run target-architecture binaries. This does not make amd64-only **workflow** images run natively on Apple Silicon.

Try `DOCKER_SOCK=/var/run/docker.sock` first. Bind sources are resolved by the Linux daemon; a macOS CLI proxy socket may not be mountable inside the VM. The template lists OrbStack, Colima, and Docker Desktop socket paths for setups where the daemon makes them available. Use the socket group as seen in the container, not the GID of a macOS proxy socket.

For a 32 GB M4 Pro, `CHEETAH_PROFILE=mac-m4-pro-32gb` on both services enables workspace tmpfs and supplies concurrency and cache defaults. Size the VM for active jobs and remember that tmpfs consumes VM RAM. Override its defaults in `.env` if needed. Warm pooling stays off until enabled with an exact image allowlist and cannot be used with Docker build cache mounts.

## Storage and optional services

- **SQLite:** `server-data` holds the database and its WAL files. `agent-state` keeps the agent identity across container recreation. Do not scale multiple servers against the same SQLite file.
- **Build cache:** the agent has a persistent `build-cache` volume by default. To enable [Docker workflow cache mounts](../../../docs/docs/30-administration/10-configuration/36-build-cache.md), set `DOCKER_CACHE_DIR` to a pre-created absolute path writable by UID 10001 and accessible to the daemon (including any VM file sharing). Compose bind-mounts this path at the same location in the agent. Use that path in `CHEETAH_BACKEND_DOCKER_CACHE_MOUNTS`; the daemon cannot use a named volume's in-container path as a step bind source. `git-mirror` is separate and only useful with the local backend, not this Compose Docker agent.
- **PostgreSQL 17:** for a new deployment, generate a separate password with `openssl rand -hex 32` and uncomment the three Postgres settings in `.env`. Compose expands `${CHEETAH_POSTGRES_PASSWORD}` in the unquoted DSN, which uses the service name `postgres`, not `localhost`. Run `docker compose --profile postgres up -d --build`. Compose requires the password when the Postgres service is enabled, not when using SQLite alone. Postgres is not published and its data lives on `postgres-data`. Switching drivers does not migrate existing SQLite data. Keep `--profile postgres` on commands that start this stack, or set `COMPOSE_PROFILES=postgres` in `.env`. Changing the initialization password in `.env` does not rotate the password on an existing volume.
- **BuildKit:** run `docker compose --profile buildkit up -d` to add a privileged BuildKit worker and a private pull-through mirror for public Docker Hub images. Check it with `docker compose --profile buildkit exec -T buildkit buildctl debug workers`. Neither service publishes a port. Only put the `buildkit-socket` volume at `/run/buildkit` in trusted client containers; the socket API is unauthenticated. The profile does not change the Docker daemon's mirror settings, Cheetah's image builds, or the way workflows build images unless their clients explicitly use this builder. Builder and registry caches are persistent but replaceable. Use both `--profile postgres --profile buildkit` to enable both services.

## Monitoring

Set `CHEETAH_PROMETHEUS_AUTH_TOKEN` and `CHEETAH_GRAFANA_ADMIN_PASSWORD` in `.env` to two distinct, randomly generated secrets (for example, run `openssl rand -hex 32` twice). The monitoring profile requires both; the default stack requires neither. Cheetah's `/metrics` returns 404 unless the token is set, and otherwise requires that bearer token.

```sh
docker compose --profile monitoring up -d --build
```

Open Grafana at `http://127.0.0.1:3000` and sign in as `admin` (or `CHEETAH_GRAFANA_ADMIN_USER`) with your configured password. Grafana provisions the Prometheus datasource and opens the **Cheetah Pipeline Overview**. The first row shows running steps, queue backlog, one-hour success rate, p95 pipeline duration, connected workers and total pipelines. The charts break down outcomes, queue pressure and wait time, duration percentiles, repositories and users, throughput, and server CPU, memory and Go runtime health. Prometheus scrapes every 15 seconds; the dashboard needs at least two scrapes for rate calculations and new runs for latency percentiles. No historical runs are backfilled.

Prometheus is at `http://127.0.0.1:9090`. Both ports use `CHEETAH_BIND_HOST` (loopback by default); `CHEETAH_GRAFANA_PORT` and `CHEETAH_PROMETHEUS_PORT` override the published ports. Keep Prometheus on a trusted interface (its UI has no login). Use a TLS reverse proxy if exposing Grafana. `prometheus-data` retains scraped metrics and `grafana-data` retains users and preferences. The admin settings in `.env` initialize an empty Grafana volume; change an existing admin password in Grafana. The monitoring profile can be combined with the Postgres and BuildKit profiles.

## Upgrades and backups

Back up before updating the checkout to a newer release. Keep the Compose project name and `.env` so Compose reuses the same volumes. Run `docker compose build --pull` and `docker compose up -d` with the profiles you use, then check `docker compose ps` and the server logs. If an upgrade migrates the database, rolling back binaries alone may not work; restore the corresponding pre-upgrade backup. Never use `docker compose down -v` unless you intend to delete the data.

For an offline SQLite backup, stop the writer and archive the entire directory, not just the `.sqlite` file. The server image includes Alpine's BusyBox `tar`:

```sh
umask 077
docker compose stop cheetah-agent cheetah-server
docker compose run --rm --no-deps -T --entrypoint /bin/tar cheetah-server -C /var/lib/cheetah -czf - . > cheetah-sqlite.tar.gz
docker compose up -d
```

To restore, use a fresh `server-data` volume with the server stopped and extract the archive as the service user:

```sh
docker compose run --rm --no-deps -T --entrypoint /bin/tar cheetah-server -C /var/lib/cheetah -xzf - < cheetah-sqlite.tar.gz
```

For Postgres, take a logical backup with `docker compose --profile postgres exec -T postgres pg_dump -U cheetah -d cheetah -Fc > cheetah-postgres.dump` and use `pg_restore` into an empty database before starting Cheetah. Back up `.env` separately in a secure location. The agent's identity volume is worth preserving when moving hosts; caches can be rebuilt.

## Troubleshooting

| Symptom                                   | Check                                                                                                                                                                                                                                                                                                         |
| ----------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Agent waits for the server                | Run `docker compose logs cheetah-server` and check the forge configuration, database driver and data source. For Postgres, confirm the profile is active and the database is healthy.                                                                                                                         |
| Agent cannot connect to its Docker socket | Check the source exists on the daemon host and is a socket. To inspect the mount from the agent image, run `docker compose run --rm --no-deps --entrypoint /bin/stat cheetah-agent -c '%g %a %F' /var/run/docker.sock`. Match `DOCKER_GID` to the reported group and ensure that group can access the socket. |
| Login or webhooks fail                    | The callback URL, scheme, hostname, and port must match `CHEETAH_HOST`; the forge must be able to reach that URL.                                                                                                                                                                                             |
| Workflows run out of memory               | Lower `CHEETAH_MAX_WORKFLOWS` or `CHEETAH_BACKEND_DOCKER_WORKSPACE_TMPFS_SIZE`, or turn workspace tmpfs off.                                                                                                                                                                                                  |
| Workflow cache writes fail                | Check the shared directory location, ownership and the workflow container user's permissions. Keep warm pooling disabled if cache mounts are configured.                                                                                                                                                      |
