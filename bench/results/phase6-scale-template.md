# Phase 6 — Single-box scale evaluation

No target-host measurements have been collected. Keep the raw JSON/CSV, service logs and host configuration with the run. Do not compare results across hosts as though they were A/B arms.

| Run record | Target host |
|---|---|
| Cheetah SHA, fixture ref, date | PENDING (run on target host) |
| Host, CPU/NUMA map, RAM, OS/kernel, NVMe and filesystem | PENDING (run on target host) |
| Docker, PostgreSQL, SQLite versions and image digests | PENDING (run on target host) |
| Server/agent placement, pool and durability settings, artifact paths | PENDING (run on target host) |

## Common harness setup

Use [external mode](../README.md#external-mode): local mode always runs SQLite and does not exercise Docker daemons. On a dedicated Cheetah installation activate a repo with [Pipeline A](../pipelines/a.yaml) on a fixed ref. Keep the server, forge, client and polling interval fixed. Prime the image and run an untimed batch for each arm. Re-seed equivalent benchmark DBs before measured arms; run no other workflows. Use fresh artifact names for repeated trials and alternate arm order.

From the checkout root (see the [harness build prerequisites](../README.md#local-mode-default)), export `P6_OUT` (absolute output path), `CHEETAH_BENCH_SERVER`, `CHEETAH_BENCH_TOKEN` (push-capable PAT, supplied outside shell history), `CHEETAH_BENCH_REPO_A` and `FIXTURE_REF`. In Bash:

```bash
set -eu
: "${P6_OUT:?}" "${CHEETAH_BENCH_SERVER:?}" "${CHEETAH_BENCH_TOKEN:?}" "${CHEETAH_BENCH_REPO_A:?}" "${FIXTURE_REF:?}"
mkdir -p "$P6_OUT"
CGO_ENABLED=1 go build -o "$P6_OUT/cheetah-bench" ./bench/cmd/cheetah-bench
CGO_ENABLED=0 go build -o "$P6_OUT/cheetah-agent" ./cmd/agent
SHA=$(git rev-parse HEAD)
run_a() {
  "$P6_OUT/cheetah-bench" -server "$CHEETAH_BENCH_SERVER" -pipelines a \
    -branch "$FIXTURE_REF" -commit "$SHA" -runs 1 -rounds 30 -concurrency "$2" \
    -agent-runs 0 -webhook-runs 0 -poll 20ms -timeout 1h -out "$P6_OUT" -name "$1"
  jq -e --arg levels "$2" '
    [.scenarios[] | select(.kind == "throughput")] as $s |
    ($s | map(.concurrency | tostring) | join(",")) == $levels and
    all($s[]; (.runs | length) == .concurrency * 30 and all(.runs[]; .status == "success"))
  ' "$P6_OUT/$1.json"
}
```

Use CSV rows with `section=pipeline`, `kind=throughput`, `metric=client_latency`. The latency is REST trigger to first terminal result observed by polling. Throughput is completions divided by batch wall time, including client polling and batch barriers. Discard trials with failures, not just the failed runs.

## P6.1 — SQLite vs PostgreSQL on local NVMe

Use one Docker daemon and one agent with `CHEETAH_MAX_WORKFLOWS=64`. Put both DBs on the same NVMe filesystem, one arm active at a time. Keep Cheetah and the workload fixed. For SQLite set `CHEETAH_DATABASE_DRIVER=sqlite3` and the NVMe SQLite path as the datasource; for PostgreSQL follow the [deployment guide](../../contrib/deploy/postgres/README.md) with synchronous commit on. Restart Cheetah for each arm and verify the active driver, repository ID and agents before running the corresponding command. Record SQLite journal/synchronous settings and PostgreSQL WAL/durability settings; a separate async-commit arm must be labelled as such.

```bash
# Client terminal, once with each named backend active:
run_a p61-sqlite 32,64
run_a p61-postgres 32,64
```

| Backend | Concurrency | Completions/min | Latency p50 ms | Latency p95 ms | Latency p99 ms |
|---|---:|---:|---:|---:|---:|
| SQLite | 32 | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| SQLite | 64 | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| PostgreSQL | 32 | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| PostgreSQL | 64 | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |

## P6.2 — Single vs multi-daemon NUMA scaling

Use Linux with systemd/cgroup v2 and two NUMA nodes. Keep the PostgreSQL arm and the total CPU set, allowed memory nodes and 64 workflow slots fixed. Choose `NODE_0` and `NODE_1` and disjoint `CPUS_0` and `CPUS_1` CPU lists local to those nodes (`numactl --hardware`); reserve cores for the other services. Set `P6_DOCKER_ROOT` to an absolute directory on benchmark storage. Use separate Docker state and sockets, and verify the slice's `EffectiveCPUs` and `EffectiveMemoryNodes` for the daemons and their containers. The single daemon can use both nodes; in the multi-daemon arm each daemon and its agent stay on their own node.

These isolated daemons are for the no-clone Pipeline A only. Use unused, non-overlapping address pools, no published step ports, and preload the same fixture image in each daemon before timing. In a host terminal:

```bash
printf '{}\n' >"$P6_OUT/dockerd.json"
start_daemon() {
  local name=$1 slice=$2 cpus=$3 nodes=$4 pool=$5
  sudo systemctl set-property --runtime "$slice" AllowedCPUs="$cpus" AllowedMemoryNodes="$nodes"
  sudo systemd-run --unit="$name" --slice="$slice" -p RuntimeDirectory="$name" \
    dockerd --config-file "$P6_OUT/dockerd.json" --host "unix:///run/$name/docker.sock" \
    --exec-root "/run/$name/exec" --data-root "$P6_DOCKER_ROOT/$name" --pidfile "/run/$name/docker.pid" \
    --exec-opt native.cgroupdriver=systemd --cgroup-parent "$slice" \
    --bridge=none --iptables=false --ip6tables=false --ip-masq=false \
    --default-address-pool "base=$pool,size=24"
}
start_daemon p6-single p6single.slice "$CPUS_0,$CPUS_1" "$NODE_0,$NODE_1" 10.201.0.0/16
# After the single-arm run, stop its agent and daemon before starting these:
# sudo systemctl stop p6-single.service
# start_daemon p6-node0 p6node0.slice "$CPUS_0" "$NODE_0" 10.202.0.0/16
# start_daemon p6-node1 p6node1.slice "$CPUS_1" "$NODE_1" 10.203.0.0/16
```

Wait for `docker -H unix:///run/<name>/docker.sock info` to succeed and load the same image tar into each daemon with `docker -H unix:///run/<name>/docker.sock load -i "$IMAGE_TAR"`. Export `CHEETAH_SERVER` (agent gRPC address) and `CHEETAH_AGENT_SECRET_FILE` (shared-token file). In the agent terminals, define the following function and run only the command(s) for the active arm, one agent per terminal:

```bash
run_agent() {
  local name=$1 cpus=$2 nodes=$3 slots=$4
  CHEETAH_HOSTNAME="$name" CHEETAH_MAX_WORKFLOWS="$slots" CHEETAH_HEALTHCHECK=false \
    CHEETAH_AGENT_CONFIG_FILE="$P6_OUT/$name.agent.conf" \
    CHEETAH_BACKEND_DOCKER_HOST="unix:///run/$name/docker.sock" \
    numactl --physcpubind="$cpus" --membind="$nodes" "$P6_OUT/cheetah-agent" --backend-engine docker
}
# Single-daemon arm:
run_agent p6-single "$CPUS_0,$CPUS_1" "$NODE_0,$NODE_1" 64
# Multi-daemon arm (one per terminal):
# run_agent p6-node0 "$CPUS_0" "$NODE_0" 32
# run_agent p6-node1 "$CPUS_1" "$NODE_1" 32
```

Confirm only the intended agents are eligible and both node-local agents receive work at high concurrency. In the client terminal run the corresponding arm and retain its report; stop the test agents and daemons afterward.

```bash
run_a p62-single 1,8,32,64
run_a p62-multi-numa 1,8,32,64
```

| Concurrency | Single daemon completions/min | Multi-daemon NUMA-pinned completions/min |
|---:|---:|---:|
| 1 | PENDING (run on target host) | PENDING (run on target host) |
| 8 | PENDING (run on target host) | PENDING (run on target host) |
| 32 | PENDING (run on target host) | PENDING (run on target host) |
| 64 | PENDING (run on target host) | PENDING (run on target host) |

## P6.3 — Box-local Go queue microbenchmarks

PENDING (run on target host). Populate the queue package, `go test -bench` selectors, contention cases, `ns/op`, `B/op` and `allocs/op` when P6.3 lands.

## P6.4 — Cold container create/start vs warm-pool restore

Use the same preloaded image digest (`P6_IMAGE`), no network, mounts or production credentials, and an otherwise idle daemon. Cold means a new container, not a cold image pull. Prime the pool before timing. Once P6.4 ships, set `P6_WARM_RUN` to an executable invoking the actual pool with arguments `IMAGE /bin/sh -ec SCRIPT`, forwarding workload stdout and returning its exit code. It must wait for cleanup before returning. Require backend evidence of a restore for every warm sample: a create/start fallback is not a warm sample.

Seed the pool's reuse test with a prior synthetic job that has `PHASE6_CANARY` set and writes it to `/tmp/phase6-canary`; confirm the seed job sees both. Run the probe below as a different job without that secret, and verify from the pool trace that the dirty instance was discarded or that the restore used a clean snapshot made before injection. Also inspect any reusable snapshot/state artifacts with the runtime's tooling for the synthetic value; a clean replacement alone does not prove persisted state is free of secrets. Record only pass/fail evidence, never the canary value. Run the isolation trial before collecting clean timing samples.

```bash
export P6_IMAGE P6_WARM_RUN
python3 - >"$P6_OUT/p64-latency.csv" <<'PY'
import csv
import os
import subprocess
import sys
import time

image = os.environ['P6_IMAGE']
probe = 'test "${PHASE6_CANARY+x}" != x; test ! -e /tmp/phase6-canary; printf "ready\\n"'
arms = {
    'cold': ['docker', 'run', '--rm', '--pull=never', '--network=none',
             '--entrypoint=/bin/sh', image, '-ec', probe],
    'warm': [os.environ['P6_WARM_RUN'], image, '/bin/sh', '-ec', probe],
}
writer = csv.writer(sys.stdout)
writer.writerow(['arm', 'sample', 'ready_ms'])
for sample in range(1, 101):
    for arm in arms if sample % 2 else reversed(arms):
        start = time.monotonic_ns()
        with subprocess.Popen(['timeout', '30s', *arms[arm]], stdout=subprocess.PIPE) as proc:
            marker = proc.stdout.readline()
            elapsed = (time.monotonic_ns() - start) / 1e6
            if proc.wait() != 0 or marker != b'ready\n':
                raise SystemExit(f'{arm} sample {sample}: readiness or isolation probe failed')
        writer.writerow([arm, sample, elapsed])
PY
```

Compute p50/p95/p99 per arm from `ready_ms` (nearest rank: sorted samples 50, 95 and 99 of 100). This is client invocation to first workload readiness marker, including launcher overhead but excluding teardown. Preserve backend traces alongside the timings.

| Arm | Ready p50 ms | Ready p95 ms | Ready p99 ms | Secret-absence check |
|---|---:|---:|---:|---|
| Cold create + start | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| Warm-pool restore | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
