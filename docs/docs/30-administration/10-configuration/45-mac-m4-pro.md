# Run Cheetah on a Mac M4 Pro (32 GB)

Run the server and agent natively on Apple Silicon. Use the [Mac M4 Pro deployment bundle](https://github.com/wsoltysiak-byte/Cheetah/tree/main/contrib/deploy/mac-m4-pro) for an environment file, native launcher, optional supporting services and benchmark recipes. The example binds HTTP and gRPC to `127.0.0.1` and uses the default file-backed SQLite database with WAL. You do not need a database container. Use a Linux Docker VM for Linux workloads, or skip it when running only native or Microsandbox workloads and no Compose services.

## Hardware profile

Set `CHEETAH_PROFILE=mac-m4-pro-32gb` on the server and agent, or pass `--profile mac-m4-pro-32gb`. `WOODPECKER_PROFILE` is accepted when `CHEETAH_PROFILE` is unset. The profile fills only flags that are present on that command and that you have not explicitly set by CLI or environment, including explicit `false`, zero and empty values where valid.

| Component | Flag                                    | Environment variable                          | Profile default |
| --------- | --------------------------------------- | --------------------------------------------- | --------------- |
| Server    | `--db-max-open-connections`             | `CHEETAH_DATABASE_MAX_CONNECTIONS`            | `4`             |
| Agent     | `--max-workflows`                       | `CHEETAH_MAX_WORKFLOWS`                       | `4`             |
| Agent     | `--log-entry-stream-buffer-size`        | `CHEETAH_LOG_ENTRY_STREAM_BUFFER_SIZE`        | `64`            |
| Agent     | `--backend-docker-workspace-tmpfs`      | `CHEETAH_BACKEND_DOCKER_WORKSPACE_TMPFS`      | `true`          |
| Agent     | `--backend-docker-workspace-tmpfs-size` | `CHEETAH_BACKEND_DOCKER_WORKSPACE_TMPFS_SIZE` | `2g`            |
| Agent     | `--backend-docker-warm-pool-max-size`   | `CHEETAH_BACKEND_DOCKER_WARM_POOL_MAX_SIZE`   | `4`             |
| Agent     | `--backend-docker-warm-pool-per-image`  | `CHEETAH_BACKEND_DOCKER_WARM_POOL_PER_IMAGE`  | `1`             |
| Agent     | `--backend-docker-warm-pool-idle-ttl`   | `CHEETAH_BACKEND_DOCKER_WARM_POOL_IDLE_TTL`   | `5m`            |
| Agent     | `--cache-max-size`                      | `CHEETAH_CACHE_MAX_SIZE`                      | `16GiB`         |
| Agent     | `--git-mirror-max-size`                 | `CHEETAH_AGENT_GIT_MIRROR_MAX_SIZE`           | `8GiB`          |
| Agent     | `--backend-microsandbox-cpus`           | `CHEETAH_BACKEND_MICROSANDBOX_CPUS`           | `2`             |
| Agent     | `--backend-microsandbox-memory-mb`      | `CHEETAH_BACKEND_MICROSANDBOX_MEMORY_MB`      | `2048`          |

The profile does not select a backend or database, change listener addresses, set `GOMEMLIMIT`, configure cache mounts, or turn on the Docker warm pool, local Git mirror, local toolchain cache preservation, or trust routing. The bundle makes some of those choices explicitly; warm pooling and Git mirroring are still opt-in. The warm pool requires an exact image allowlist and cannot be used on an agent with Docker build cache mounts configured. The Git mirror only accelerates local-backend clones.

## Choose a backend

- **[Docker](./11-backends/10-docker.md):** If no Docker host is explicitly set (`--backend-docker-host`, `CHEETAH_BACKEND_DOCKER_HOST`, its `WOODPECKER_` alias or `DOCKER_HOST`), the macOS agent tries `~/.orbstack/run/docker.sock`, `~/.colima/default/docker.sock`, `~/.docker/run/docker.sock`, then `/var/run/docker.sock`. An explicit host is useful if multiple runtimes are installed; Cheetah does not read Docker CLI contexts. The workspace tmpfs lives inside the Linux VM. [Build cache mounts](./36-build-cache.md) use `flock` on Darwin to coordinate cache access and eviction, and paths must be accessible at the same absolute location to both the agent and the Docker daemon.
- **[Local](./11-backends/30-local.md):** Use only for trusted workflows running native toolchains. Opt in to `CHEETAH_BACKEND_LOCAL_PRESERVE_TOOLCHAIN_CACHES=true` (also `WOODPECKER_BACKEND_LOCAL_PRESERVE_TOOLCHAIN_CACHES`) to reuse supported Go, Rust, Node, Python and Homebrew caches without disabling isolated `HOME` and `.netrc`. This is cache reuse, not a security boundary.
- **[Microsandbox](./11-backends/35-microsandbox.md):** Run the agent and `msb` natively on Apple Silicon with Hypervisor.framework. Use `CHEETAH_TRUST_ROUTING=true` on the server and a dedicated `backend=microsandbox` agent for untrusted workflows. Guest egress defaults to `none`; use a clone-free workflow for an offline smoke test. A regular clone needs a guest with `plugin-git` and explicit forge connectivity.

## Budget unified memory

| Component                                                 | Planning allowance   |
| --------------------------------------------------------- | -------------------- |
| macOS and other apps                                      | ~6–8 GB              |
| Coding agents and IDE                                     | ~4–6 GB              |
| Linux Docker VM, including optional BuildKit and Postgres | 14–16 GB cap         |
| Native server, agent and SQLite                           | Target under 3 GB    |
| Headroom and filesystem page cache                        | Aim to leave ~2–4 GB |

These are sizing targets, not measured usage. Do not plan to consume every upper bound at once. Start with the lower VM cap and fewer concurrent jobs if the Mac also runs other development workloads or Microsandbox guests. The launcher sets a soft `GOMEMLIMIT` of `2GiB` for the server and `1GiB` for the agent. Neither is a hard process memory limit. Monitor memory pressure and swap, and count each Docker tmpfs workspace against the VM's budget.
