# Run Cheetah on a Mac M4 Pro (32 GB)

Run the Cheetah server and agent natively on Apple Silicon. The server uses SQLite WAL on the host. Use a Linux VM only for Linux containers and optional supporting services; native workflows and Microsandbox do not need that VM. The M4 Pro has 12–14 CPU cores (8–10 performance and 4 efficiency cores).

## Memory budget

| Component                                                          | Planning allowance   |
| ------------------------------------------------------------------ | -------------------- |
| macOS and other apps                                               | ~6–8 GB              |
| Coding agents and IDE                                              | ~4–6 GB              |
| Linux VM (Docker, BuildKit, workspace tmpfs and optional Postgres) | Cap at 14–16 GB      |
| Native Cheetah server, agent and SQLite                            | Target under 3 GB    |
| Headroom and filesystem page cache                                 | Aim to leave ~2–4 GB |

These are planning targets, not measurements or additive reservations. Start near the low end: a 16 GB VM limit is a ceiling, not a target to fill. Lower the VM cap or reduce `CHEETAH_MAX_WORKFLOWS` if Activity Monitor shows memory pressure or swap growth. Four Docker workspaces can use up to 8 GiB of VM memory before counting the builds or BuildKit. `GOMEMLIMIT` is a soft Go runtime limit, not a process RSS cap; SQLite's native allocations and Microsandbox guests need headroom too. Start with one Microsandbox workflow at a time when Docker is also running.

## Choose a container runtime

Run one Docker runtime at a time, and select its Docker CLI context before running Compose. If you run more than one, explicitly set `CHEETAH_BACKEND_DOCKER_HOST` to keep the agent and Compose on the same daemon; Cheetah does not use the CLI context for discovery.

| Runtime                                                                      | Setup on Apple Silicon                                                                                                                                                                                          | Auto-detected socket            |
| ---------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------- |
| [OrbStack](https://orbstack.dev/)                                            | Recommended for low VM overhead and fast VirtioFS file sharing. Start OrbStack, share the cache path, and cap VM memory in Settings.                                                                            | `~/.orbstack/run/docker.sock`   |
| [Colima](https://github.com/abiosoft/colima)                                 | Start the `default` profile with Virtualization.framework and VirtioFS: `colima start --cpu 8 --memory 16 --vm-type vz --mount-type virtiofs`. Share the cache path if it is outside the shared home directory. | `~/.colima/default/docker.sock` |
| [Docker Desktop](https://docs.docker.com/desktop/setup/install/mac-install/) | Select Apple Virtualization framework and VirtioFS in Settings. Set the VM memory limit to 14–16 GB and share the cache path in Resources.                                                                      | `~/.docker/run/docker.sock`     |

The agent probes these paths in the order shown, then `/var/run/docker.sock`. Leave `DOCKER_HOST` and `CHEETAH_BACKEND_DOCKER_HOST` unset to use discovery. A stale socket from another runtime can win the probe; stop that runtime or set the host explicitly. Check `docker info --format '{{.OSType}}'` returns `linux` on the selected daemon.

## Start the native server and agent

Install native arm64 Go at the version in the repository's `go.mod`, Xcode Command Line Tools for SQLite's cgo build, and the Node.js and pnpm versions required by `web/package.json`. From the checkout root:

```sh
make build-ui
cd contrib/deploy/mac-m4-pro
umask 077
cp cheetah-m4-pro.env.example cheetah-m4-pro.env
chmod 600 cheetah-m4-pro.env
```

Register an [OAuth application for your forge](../../../docs/docs/30-administration/10-configuration/12-forges/11-overview.md). For the GitHub example, use `http://127.0.0.1:8000` as the homepage and `http://127.0.0.1:8000/authorize` as the callback. Edit `cheetah-m4-pro.env` with the client ID, client secret, admin user and an agent secret (`openssl rand -hex 32`). Keep the file private: the launcher sources it as Bash code. Start the Docker runtime if using the Docker backend, then run:

```sh
./start-native-mac.sh
```

The launcher builds missing binaries into `bin/`, uses `GOMEMLIMIT=2GiB` for the server and `1GiB` for the agent, and runs both from `CHEETAH_MAC_STATE_DIR`. It stops both on Ctrl+C, TERM or an unexpected child exit. To rebuild after pulling changes or use another configuration, run `./start-native-mac.sh --rebuild /path/to/cheetah-m4-pro.env`. Open `http://127.0.0.1:8000` and check that the agent registered. Use manual pipeline runs with a remote forge: it cannot deliver webhooks to a loopback address on your Mac. If you need webhooks, configure a forge-reachable HTTPS reverse proxy following the [server guide](../../../docs/docs/30-administration/10-configuration/10-server.md); keep gRPC private.

### Optional supporting services

Run these commands from this directory. Start BuildKit and the anonymous Docker Hub pull-through mirror when needed:

```sh
docker compose up -d buildkitd registry-mirror
curl -fsS http://127.0.0.1:5000/v2/
docker compose exec -T buildkitd buildctl debug workers
```

BuildKit caps parallelism at six and targets up to 16 GiB of cache on disk after GC; neither the GC target nor the mirror TTL is a hard storage quota. BuildKit automatically uses the mirror on the Compose network; the Docker daemon's normal pulls are unchanged. The mirror is for public Docker Hub pulls, not image pushes. BuildKit's unauthenticated API can submit builds: keep it and the mirror on this host, and do not attach untrusted workflow containers to their Compose network or otherwise give them access. Docker's host-side `127.0.0.1` ports are not the same as loopback inside a workflow container.

Use Postgres only if you need it. Create `.env.postgres` once (retain it with the Postgres data), start **only** Postgres, and then source the password for the launcher:

```sh
umask 077
printf 'CHEETAH_POSTGRES_PASSWORD=%s\n' "$(openssl rand -hex 32)" > .env.postgres
set -a
. ./.env.postgres
set +a
docker compose --profile postgres up -d --wait postgres
```

In `cheetah-m4-pro.env`, replace the SQLite driver and DSN with the commented Postgres settings and restart the native stack from the same shell. The service binds to `127.0.0.1:5432`, has a 2 GB memory limit, and uses `shared_buffers=1GB`, `work_mem=32MB` (per operation, not per server), and `synchronous_commit=on`. This starts with a separate database; changing the DSN does not migrate SQLite data. Use `docker compose --profile postgres down` to stop the supporting services and preserve volumes.

## Backends and trust routing

- **Docker (default):** Linux containers under OrbStack, Colima or Docker Desktop. A `2g` tmpfs holds each workflow workspace in the Linux VM. The sample enables per-repo Go cache mounts with a 16 GiB eviction target; point `GOCACHE` and `GOMODCACHE` at the mounted paths in your workflow. The agent uses `flock` on Darwin to coordinate cache access and eviction. The VM must see the cache directories at the same absolute paths as the host agent. Untrusted cache mounts are off in this bundle. The warm pool is an alternative to cache mounts, not an add-on: clear the cache mounts and explicitly allowlist vetted images to opt in. Workspace-backed containers are reused only within the same workflow.
- **Local:** Run trusted Go, Rust, Swift and Node workflows with native Apple Silicon toolchains and no VM overhead. Follow the commented `local` settings in the env file. `CHEETAH_BACKEND_LOCAL_PRESERVE_TOOLCHAIN_CACHES=true` keeps supported host toolchain cache paths (such as Go, Cargo and npm) while still isolating `HOME` and `.netrc`; it does not make execution safe for untrusted code. The local-only Git mirror is separately opt-in and has an 8 GiB idle-mirror eviction target under this profile. Never use the local backend for untrusted PRs.
- **Microsandbox:** Install the [pinned native arm64 `msb` runtime](../microsandbox/README.md#run-on-apple-silicon) on the host and verify Hypervisor.framework with `sysctl -n kern.hv_support` (expect `1`). Enable `CHEETAH_TRUST_ROUTING=true` on the server before admitting PRs, and keep `backend=docker` on the primary Docker agent (or set the trusted value and the local agent label to `local`). Untrusted jobs are routed to `backend=microsandbox`; if that agent is unavailable they wait. Use dedicated system agent credentials and control who can register agents. Do not advertise wildcard routing labels.

To add the native Microsandbox agent alongside the launcher, run this from this directory in a second terminal, with `msb` on `PATH` and `MSB_HOME` pointing to its installation:

```sh
(
  set -a
  . ./cheetah-m4-pro.env
  set +a
  GOMEMLIMIT=1GiB CHEETAH_HOSTNAME=cheetah-m4-pro-microsandbox \
    CHEETAH_AGENT_CONFIG_FILE='' CHEETAH_HEALTHCHECK_ADDR=127.0.0.1:3001 \
    CHEETAH_BACKEND=microsandbox CHEETAH_AGENT_LABELS=backend=microsandbox \
    CHEETAH_MAX_WORKFLOWS=1 CHEETAH_BACKEND_MICROSANDBOX_CPUS=2 \
    CHEETAH_BACKEND_MICROSANDBOX_MEMORY_MB=2048 \
    CHEETAH_BACKEND_MICROSANDBOX_EGRESS_POLICY=none ./bin/cheetah-agent
)
```

With `egress=none`, use a self-contained `skip_clone: true` workflow to smoke-test routing. For real clone steps, use a vetted guest image containing `plugin-git` and the build tools, and allowlist only the forge and other required destinations. Guest step images do not change the VM's filesystem. See the [Microsandbox guide](../../../docs/docs/30-administration/10-configuration/11-backends/35-microsandbox.md) for guest image, allowlist and trust rules.

## Measure on the Mac

Use an idle Mac and a dedicated benchmark repo/daemon. Record the Cheetah commit, macOS version, chip and core count, VM limits, runtime versions, image digests and cache state. Save raw output; do not compare native and VM-hosted Cheetah runs as one track. Run the following from the checkout root in Bash, after building the embedded UI:

```bash
BENCH_OUT=$(mktemp -d "${TMPDIR:-/tmp}/cheetah-m4-bench.XXXXXX")
export BENCH_OUT
CGO_ENABLED=1 go build -mod=readonly -o "$BENCH_OUT/cheetah-bench" ./bench/cmd/cheetah-bench
(
  unset CHEETAH_BENCH_SERVER WOODPECKER_BENCH_SERVER
  "$BENCH_OUT/cheetah-bench" -local -runs 20 -c-runs 5 -concurrency 1,4 \
    -rounds 3 -out "$BENCH_OUT" -name m4-native-local
)
```

### Docker cold containers vs. warm pool

On a dedicated instance, activate a repo with all three trust settings enabled (Security, Volumes and Network). Commit the following as its pipeline definition, using `main` for both arms. Pre-pull the image (`docker pull --platform linux/arm64 alpine:3.23`) on the selected daemon and record its digest; don't repull between arms. The first step primes the workflow-scoped pool, the second is the reuse candidate.

```yaml
skip_clone: true
steps:
  - name: prime
    image: alpine:3.23
    commands: ['true']
  - name: sample
    image: alpine:3.23
    commands: ['true']
```

Set `CHEETAH_BENCH_TOKEN` (a personal access token with push access), `BENCH_REPO` (numeric repo ID) and `BENCH_OUT` in the client shell. Make two private copies of the configured env; both arms disable the cache mounts. Run only one agent at a time.

```bash
bundle=contrib/deploy/mac-m4-pro
umask 077
cp "$bundle/cheetah-m4-pro.env" "$bundle/bench-cold.env"
cat >> "$bundle/bench-cold.env" <<'EOF'
CHEETAH_MAX_WORKFLOWS=1
CHEETAH_BACKEND_DOCKER_CACHE_MOUNTS=''
CHEETAH_BACKEND_DOCKER_WARM_POOL=false
CHEETAH_TRACE_PIPELINE_TIMING=true
EOF
cp "$bundle/bench-cold.env" "$bundle/bench-warm.env"
cat >> "$bundle/bench-warm.env" <<'EOF'
CHEETAH_BACKEND_DOCKER_WARM_POOL=true
CHEETAH_BACKEND_DOCKER_WARM_POOL_IMAGES=alpine:3.23
EOF
```

For each arm (`ARM=cold`, then `ARM=warm`), start the launcher in one terminal (`"$bundle/start-native-mac.sh" "$bundle/bench-$ARM.env" 2>"$BENCH_OUT/docker-$ARM.trace"`). In another, record the selected daemon's events during each run (`docker events --filter type=container --format '{{json .}}' >"$BENCH_OUT/docker-$ARM.events"`). Wait for the agent to register, then run in the client shell:

```bash
"$BENCH_OUT/cheetah-bench" -server http://127.0.0.1:8000 \
  -pipelines a -repo-a "$BENCH_REPO" -branch main -runs 20 -concurrency '' \
  -trace-log "$BENCH_OUT/docker-$ARM.trace" -out "$BENCH_OUT" -name "docker-$ARM"
```

Stop the launcher and event capture between arms. In the cold arm verify separate step container creates/starts. In the warm arm require two command `exec_start` events on the same `cheetah-warm-*` container ID per workflow; a cold fallback is not a warm sample. Compare end-to-end percentiles in the reports, not just container time: this recipe includes the priming step in both arms and does not time image pulls.

### Docker-integrated builder vs. standalone BuildKit

This A/B measures repeated builds of the same Pipeline D context, including image export/load but excluding CI queue and clone. It compares the Docker-integrated builder with the bundled BuildKit and its mirror. Prime each arm first so this is a warm-build comparison. Use the [Phase 4 protocol](../../../bench/results/phase4-ab-template.md) for cold resets, matching mirror policy and a full CI comparison.

```bash
(
  set -e
  docker compose -f contrib/deploy/mac-m4-pro/docker-compose.yml up -d buildkitd registry-mirror
  docker buildx create --name cheetah-m4-bench --driver remote tcp://127.0.0.1:1234
  trap 'docker buildx rm cheetah-m4-bench' EXIT
  docker buildx inspect --bootstrap cheetah-m4-bench
  build() {
    docker buildx build --builder "$1" --platform linux/arm64 --load \
      --progress=plain --tag "cheetah-m4-bench:$1" bench/pipelines/d
  }
  for builder in default cheetah-m4-bench; do
    build "$builder" >"$BENCH_OUT/buildkit-$builder-prime.log" 2>&1
    docker run --rm "cheetah-m4-bench:$builder"
  done
  for ((i=1; i<=20; i++)); do
    builders=(default cheetah-m4-bench)
    if (( i % 2 == 0 )); then builders=(cheetah-m4-bench default); fi
    for builder in "${builders[@]}"; do
      { time -p build "$builder"; } >"$BENCH_OUT/buildkit-$builder-$i.log" 2>&1
    done
  done
)
```

### Microsandbox on Hypervisor.framework

Use native `msb` v0.8.7 on the Mac, not a Linux guest. This measures a fresh VM with a cached image, two vCPUs, 2048 MB and no guest network. The untimed first boot fetches the image if needed. For empty-image-store and snapshot timings, use the [Phase 5 procedure](../../../bench/results/phase5-microsandbox-spike.md#vm-microbenchmarks-either-host).

```bash
(
  set -e
  test "$(uname -s)/$(uname -m)" = Darwin/arm64
  test "$(sysctl -n kern.hv_support)" = 1
  image=docker.io/library/alpine@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2
  vm=cheetah-m4-bench-$$
  work=$(mktemp -d "$BENCH_OUT/msb-work.XXXXXX")
  trap 'msb rm --force "$vm" >/dev/null 2>&1 || true; rmdir "$work"' EXIT
  boot() {
    msb create --name "$vm" --cpus 2 --memory 2048 --no-net \
      -v "$work:/work" --pull "$1" -- "$image" && msb ping "$vm"
  }
  teardown() { msb stop -t 30 "$vm" && msb rm "$vm"; }
  boot if-missing && teardown || exit 1
  for ((i=1; i<=20; i++)); do
    { time -p boot never; } >"$BENCH_OUT/msb-boot-$i.log" 2>&1
    teardown
  done
)
```

### Results

| Mac M4 Pro workload                       | Metric                                     | Result                      |
| ----------------------------------------- | ------------------------------------------ | --------------------------- |
| `cheetah-bench -local`, pipelines A/B/C   | End-to-end p50/p95/p99 and completions/min | PENDING (run on Mac M4 Pro) |
| OrbStack Docker, fresh containers         | Two-step pipeline p50/p95/p99              | PENDING (run on Mac M4 Pro) |
| OrbStack Docker, verified warm-pool reuse | Two-step pipeline p50/p95/p99              | PENDING (run on Mac M4 Pro) |
| Docker-integrated builder, warm           | Build and load p50/p95/p99                 | PENDING (run on Mac M4 Pro) |
| Standalone BuildKit with mirror, warm     | Build and load p50/p95/p99                 | PENDING (run on Mac M4 Pro) |
| Microsandbox, cached-image boot           | Create-to-ping p50/p95/p99                 | PENDING (run on Mac M4 Pro) |
