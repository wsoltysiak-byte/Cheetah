# Phase 6 — Single-box scale evaluation

No target-host measurements have been collected. Keep the raw JSON/CSV, service logs and host configuration with the run. Do not compare results across hosts as though they were A/B arms.

| Run record                                                           | Target host                  |
| -------------------------------------------------------------------- | ---------------------------- |
| Cheetah SHA, fixture ref, date                                       | PENDING (run on target host) |
| Host, CPU/NUMA map, RAM, OS/kernel, NVMe and filesystem              | PENDING (run on target host) |
| Docker, PostgreSQL, SQLite versions and image digests                | PENDING (run on target host) |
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

| Backend    | Concurrency |              Completions/min |               Latency p50 ms |               Latency p95 ms |               Latency p99 ms |
| ---------- | ----------: | ---------------------------: | ---------------------------: | ---------------------------: | ---------------------------: |
| SQLite     |          32 | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| SQLite     |          64 | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| PostgreSQL |          32 | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| PostgreSQL |          64 | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |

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
| ----------: | ----------------------------: | ---------------------------------------: |
|           1 |  PENDING (run on target host) |             PENDING (run on target host) |
|           8 |  PENDING (run on target host) |             PENDING (run on target host) |
|          32 |  PENDING (run on target host) |             PENDING (run on target host) |
|          64 |  PENDING (run on target host) |             PENDING (run on target host) |

## P6.3 — Box-local Go queue microbenchmarks

These are **box-local Go microbenchmarks**, not target-host throughput or latency results. Both runs used Go 1.27.3 on `linux/amd64` (`GOAMD64=v1`), kernel `6.12.115+`, and a KVM guest exposing eight Intel(R) Xeon(R) Processor vCPUs. `GOMAXPROCS` was unset; Go reported eight in the benchmark suffix (`-8`). `CGO_ENABLED=1`, `CC=gcc`. The `sqlite` tag registers the driver required by `TestWithTaskStoreRestart`; the untagged command failed that test and produced no benchmark results.

```sh
export GOFLAGS=-tags=sqlite
go test -bench=. -benchmem -count=3 ./server/queue/...  # both before and after
go test -race -count=1 ./server/queue/...              # after
```

`QueueDispatch` times one locked `assignToWorker` attempt. `QueuePoll` times the real event-driven scheduler and a full `Poll`/`Done`/`PushAtOnce` cycle, not `Poll` latency alone. `labels-tail` puts one accepted task behind label mismatches; its callback checks one label rather than using the full agent matcher. `saturated-prefix` puts one eligible task behind tasks in eight full groups. `mixed-push-poll` overlaps one push from another goroutine with polling and completing on a steady backlog.

**Profile and decision.** On the baseline source, `go test -run '^$' -bench '^BenchmarkQueueDispatch$/^(labels-tail|saturated-prefix)$/^2048$' -benchtime=500ms -cpuprofile dispatch.cpu ./server/queue` and `go tool pprof -top dispatch.cpu` attributed 41.18% of sampled CPU cumulatively to concurrency index construction and 15.97% to map iteration across the two dispatch shapes. The saturated prefix built the index before checking any candidate; the label scan iterated the worker map for every candidate. The optimized queue checks group occupancy before building the order index and reuses the sole worker's callback for the whole scan. It still scans tasks in queue order and evaluates the original callback; it does not index or infer labels.

At 2,048 pending tasks, median locked dispatch fell from 168,373 to 85,348 ns/op (49.3%) for `labels-tail` and from 76,955 to 25,081 ns/op (67.4%) for `saturated-prefix`. The corresponding poll cycles fell from 193,614 to 116,663 ns/op (39.7%) and from 104,763 to 48,863 ns/op (53.4%). Saturated dispatch also fell from 11 to 2 allocs/op. This was not a general throughput gain: unfiltered and mixed poll medians at 2,048 were 1.5% and 1.2% slower, respectively, and the 64-task mixed median rose from 3,577 to 4,113 ns/op. A separate baseline profile with the same flags and selector `^BenchmarkQueuePoll$/^unfiltered$/^2048$` showed `filterWaiting` (38.81% cumulative) and `updateDepStatusInQueue` (29.85%) dominate that cycle. Those paths were left unchanged rather than adding a dependency index across queue transitions.

**Exact samples.** In each cell: `ns/op (3 samples) / B/op (3 samples) / allocs/op (3 samples)`, in run order. Row names omit Go's `Benchmark` prefix and `-8` suffix.

| Case                                  | Before                                                 | After                                            |
| ------------------------------------- | ------------------------------------------------------ | ------------------------------------------------ |
| `QueueDispatch/unfiltered/64`         | 59.43, 59.22, 58.64 / 0, 0, 0 / 0, 0, 0                | 56.81, 54.09, 55.92 / 0, 0, 0 / 0, 0, 0          |
| `QueueDispatch/unfiltered/512`        | 58.53, 59.21, 60.34 / 0, 0, 0 / 0, 0, 0                | 54.36, 53.67, 55.09 / 0, 0, 0 / 0, 0, 0          |
| `QueueDispatch/unfiltered/2048`       | 59.26, 59.14, 58.52 / 0, 0, 0 / 0, 0, 0                | 55.95, 54.98, 57.17 / 0, 0, 0 / 0, 0, 0          |
| `QueueDispatch/labels-tail/64`        | 5318, 5436, 5280 / 0, 0, 0 / 0, 0, 0                   | 2691, 2532, 2563 / 0, 0, 0 / 0, 0, 0             |
| `QueueDispatch/labels-tail/512`       | 42131, 44585, 42277 / 0, 0, 0 / 0, 0, 0                | 19951, 20098, 20518 / 0, 0, 0 / 0, 0, 0          |
| `QueueDispatch/labels-tail/2048`      | 168373, 166170, 169733 / 0, 0, 0 / 0, 0, 0             | 85348, 81521, 88456 / 0, 0, 0 / 0, 0, 0          |
| `QueueDispatch/saturated-prefix/64`   | 3306, 3282, 3251 / 816, 816, 816 / 11, 11, 11          | 1182, 1153, 1153 / 256, 256, 256 / 2, 2, 2       |
| `QueueDispatch/saturated-prefix/512`  | 19939, 19826, 19539 / 816, 816, 816 / 11, 11, 11       | 6477, 6500, 6632 / 256, 256, 256 / 2, 2, 2       |
| `QueueDispatch/saturated-prefix/2048` | 76243, 76955, 79920 / 816, 816, 816 / 11, 11, 11       | 25081, 24980, 25180 / 256, 256, 256 / 2, 2, 2    |
| `QueuePoll/unfiltered/64`             | 3034, 3067, 3060 / 650, 653, 650 / 9, 9, 9             | 3177, 3161, 3124 / 655, 654, 652 / 9, 9, 9       |
| `QueuePoll/unfiltered/512`            | 5954, 6018, 5953 / 652, 655, 656 / 9, 9, 9             | 6270, 5968, 6182 / 652, 654, 654 / 9, 9, 9       |
| `QueuePoll/unfiltered/2048`           | 16716, 16468, 16184 / 682, 678, 679 / 9, 9, 9          | 17216, 16723, 16316 / 680, 682, 679 / 9, 9, 9    |
| `QueuePoll/labels-tail/64`            | 10369, 10237, 10266 / 688, 678, 677 / 9, 9, 9          | 7704, 7566, 7714 / 669, 668, 670 / 9, 9, 9       |
| `QueuePoll/labels-tail/512`           | 51708, 51613, 51462 / 659, 659, 658 / 9, 9, 9          | 32323, 32504, 33013 / 676, 676, 677 / 9, 9, 9    |
| `QueuePoll/labels-tail/2048`          | 193614, 194159, 192795 / 655, 656, 653 / 9, 9, 9       | 116663, 119839, 115855 / 671, 671, 671 / 9, 9, 9 |
| `QueuePoll/saturated-prefix/64`       | 9421, 9493, 9491 / 1511, 1511, 1511 / 20, 20, 20       | 6804, 6830, 6860 / 918, 922, 921 / 11, 11, 11    |
| `QueuePoll/saturated-prefix/512`      | 33220, 34430, 34607 / 1497, 1503, 1497 / 20, 20, 20    | 18499, 18555, 18934 / 949, 945, 951 / 11, 11, 11 |
| `QueuePoll/saturated-prefix/2048`     | 104763, 104453, 105581 / 1476, 1487, 1487 / 20, 20, 20 | 48056, 49634, 48863 / 910, 913, 912 / 11, 11, 11 |
| `QueuePoll/mixed-push-poll/64`        | 3646, 3534, 3577 / 666, 665, 660 / 9, 9, 9             | 4110, 4170, 4113 / 661, 671, 681 / 9, 9, 9       |
| `QueuePoll/mixed-push-poll/512`       | 6974, 6930, 7052 / 661, 663, 663 / 9, 9, 9             | 7488, 7396, 7351 / 667, 670, 663 / 9, 9, 9       |
| `QueuePoll/mixed-push-poll/2048`      | 16633, 16572, 16753 / 680, 678, 680 / 9, 9, 9          | 16828, 16860, 16840 / 681, 681, 683 / 9, 9, 9    |

<details>
<summary>Exact samples from the existing queue benchmarks in the same runs</summary>

| Case                                 | Before                                                                | After                                                                 |
| ------------------------------------ | --------------------------------------------------------------------- | --------------------------------------------------------------------- |
| `FilterWaiting/independent/100`      | 175.1, 173.5, 176.0 / 0, 0, 0 / 0, 0, 0                               | 176.9, 173.7, 176.2 / 0, 0, 0 / 0, 0, 0                               |
| `FilterWaiting/independent/1000`     | 1990, 2090, 2093 / 0, 0, 0 / 0, 0, 0                                  | 2137, 1991, 2032 / 0, 0, 0 / 0, 0, 0                                  |
| `FilterWaiting/independent/10000`    | 20364, 24738, 21458 / 0, 0, 0 / 0, 0, 0                               | 25856, 28389, 25807 / 0, 0, 0 / 0, 0, 0                               |
| `FilterWaiting/running-fanout/100`   | 3027, 2973, 2941 / 0, 0, 0 / 0, 0, 0                                  | 3461, 3551, 3045 / 0, 0, 0 / 0, 0, 0                                  |
| `FilterWaiting/running-fanout/1000`  | 31351, 32599, 31204 / 0, 0, 0 / 0, 0, 0                               | 34200, 34320, 34084 / 0, 0, 0 / 0, 0, 0                               |
| `FilterWaiting/running-fanout/10000` | 393580, 370087, 378263 / 0, 0, 0 / 0, 0, 0                            | 371370, 372171, 401329 / 0, 0, 0 / 0, 0, 0                            |
| `FilterWaiting/chain/100`            | 2593, 2714, 2533 / 0, 0, 0 / 0, 0, 0                                  | 3150, 2617, 2711 / 0, 0, 0 / 0, 0, 0                                  |
| `FilterWaiting/chain/1000`           | 27259, 27779, 27764 / 0, 0, 0 / 0, 0, 0                               | 29213, 28437, 26821 / 0, 0, 0 / 0, 0, 0                               |
| `FilterWaiting/chain/10000`          | 390200, 392753, 370509 / 0, 0, 0 / 0, 0, 0                            | 364963, 363304, 377304 / 0, 0, 0 / 0, 0, 0                            |
| `FilterWaiting/mixed/100`            | 2303, 2286, 2299 / 0, 0, 0 / 0, 0, 0                                  | 2267, 2828, 2397 / 0, 0, 0 / 0, 0, 0                                  |
| `FilterWaiting/mixed/1000`           | 26368, 26105, 26118 / 0, 0, 0 / 0, 0, 0                               | 29318, 28721, 26251 / 0, 0, 0 / 0, 0, 0                               |
| `FilterWaiting/mixed/10000`          | 376798, 371167, 362947 / 0, 0, 0 / 0, 0, 0                            | 349984, 354094, 351051 / 0, 0, 0 / 0, 0, 0                            |
| `AssignToWorker/unmatched/100`       | 21567, 20827, 20023 / 20664, 20664, 20664 / 20, 20, 20                | 19599, 18470, 17942 / 20664, 20664, 20664 / 20, 20, 20                |
| `AssignToWorker/unmatched/1000`      | 191849, 195078, 202210 / 259721, 259722, 259722 / 27, 27, 27          | 172976, 170397, 183944 / 259720, 259720, 259720 / 27, 27, 27          |
| `AssignToWorker/unmatched/10000`     | 2096637, 2096359, 2090464 / 2384620, 2384617, 2384618 / 90, 90, 90    | 2391380, 2290308, 2314381 / 2384616, 2384616, 2384616 / 90, 90, 90    |
| `AssignToWorker/reserved/100`        | 17641, 17762, 17466 / 20664, 20664, 20664 / 20, 20, 20                | 18490, 18753, 18129 / 20664, 20664, 20664 / 20, 20, 20                |
| `AssignToWorker/reserved/1000`       | 179622, 182681, 176212 / 259720, 259720, 259720 / 27, 27, 27          | 176482, 170810, 173627 / 259720, 259720, 259720 / 27, 27, 27          |
| `AssignToWorker/reserved/10000`      | 2126087, 2266263, 2172239 / 2384618, 2384618, 2384618 / 90, 90, 90    | 2221447, 2193140, 2174767 / 2384617, 2384617, 2384616 / 90, 90, 90    |
| `AssignToWorker/unlimited/100`       | 4513, 4518, 4803 / 0, 0, 0 / 0, 0, 0                                  | 399.0, 392.4, 404.7 / 0, 0, 0 / 0, 0, 0                               |
| `AssignToWorker/unlimited/1000`      | 45049, 44764, 45114 / 0, 0, 0 / 0, 0, 0                               | 3612, 3875, 3748 / 0, 0, 0 / 0, 0, 0                                  |
| `AssignToWorker/unlimited/10000`     | 447337, 448996, 447194 / 0, 0, 0 / 0, 0, 0                            | 39240, 37404, 36703 / 0, 0, 0 / 0, 0, 0                               |
| `AssignToWorker/many-groups/100`     | 25841, 25846, 25561 / 23072, 23072, 23072 / 205, 205, 205             | 28349, 28877, 28345 / 23072, 23072, 23072 / 205, 205, 205             |
| `AssignToWorker/many-groups/1000`    | 195315, 200267, 196460 / 267784, 267785, 267784 / 399, 399, 399       | 229699, 231952, 201160 / 267787, 267786, 267784 / 399, 399, 399       |
| `AssignToWorker/many-groups/10000`   | 2109672, 2102498, 2096792 / 2444347, 2444346, 2444346 / 555, 555, 555 | 2096063, 2095083, 2184699 / 2444345, 2444345, 2444346 / 555, 555, 555 |
| `AssignToWorker/same-pipeline/100`   | 20778, 20640, 20803 / 19768, 19768, 19768 / 20, 20, 20                | 15744, 15525, 15745 / 19768, 19768, 19768 / 20, 20, 20                |
| `AssignToWorker/same-pipeline/1000`  | 221988, 221014, 219729 / 251528, 251529, 251528 / 27, 27, 27          | 157697, 155796, 155976 / 251528, 251528, 251528 / 27, 27, 27          |
| `AssignToWorker/same-pipeline/10000` | 2674721, 2707988, 2661113 / 2302701, 2302699, 2302698 / 90, 90, 90    | 2261503, 2015683, 2056140 / 2302699, 2302700, 2302698 / 90, 90, 90    |
| `AssignToWorker/running-full/100`    | 3368, 3542, 3523 / 368, 368, 368 / 4, 4, 4                            | 1222, 1268, 1278 / 256, 256, 256 / 2, 2, 2                            |
| `AssignToWorker/running-full/1000`   | 30252, 30696, 29806 / 368, 368, 368 / 4, 4, 4                         | 10680, 10042, 10286 / 256, 256, 256 / 2, 2, 2                         |
| `AssignToWorker/running-full/10000`  | 309055, 309507, 340639 / 368, 368, 368 / 4, 4, 4                      | 100660, 108038, 101852 / 256, 256, 256 / 2, 2, 2                      |
| `AssignToWorker/no-workers/100`      | 2.516, 2.594, 2.531 / 0, 0, 0 / 0, 0, 0                               | 2.142, 2.227, 2.297 / 0, 0, 0 / 0, 0, 0                               |
| `AssignToWorker/no-workers/1000`     | 2.521, 2.518, 2.669 / 0, 0, 0 / 0, 0, 0                               | 2.210, 2.223, 2.160 / 0, 0, 0 / 0, 0, 0                               |
| `AssignToWorker/no-workers/10000`    | 2.565, 2.493, 2.521 / 0, 0, 0 / 0, 0, 0                               | 2.311, 2.167, 2.222 / 0, 0, 0 / 0, 0, 0                               |
| `AssignToWorker/shuffled/100`        | 21955, 22063, 21625 / 20664, 20664, 20664 / 20, 20, 20                | 21775, 22064, 22024 / 20664, 20664, 20664 / 20, 20, 20                |
| `AssignToWorker/shuffled/1000`       | 285718, 296206, 286213 / 259720, 259720, 259720 / 27, 27, 27          | 274489, 276276, 272608 / 259720, 259720, 259720 / 27, 27, 27          |
| `AssignToWorker/shuffled/10000`      | 3975834, 3869315, 3866376 / 2384617, 2384617, 2384617 / 90, 90, 90    | 3836320, 4084183, 4270929 / 2384617, 2384618, 2384618 / 90, 90, 90    |
| `ScheduleReady/limited=false/100`    | 42065, 42327, 41208 / 11264, 11264, 11264 / 128, 128, 128             | 43052, 42586, 42785 / 11264, 11264, 11264 / 128, 128, 128             |
| `ScheduleReady/limited=false/1000`   | 44405, 44823, 46662 / 11264, 11264, 11264 / 128, 128, 128             | 46260, 45766, 44043 / 11264, 11264, 11264 / 128, 128, 128             |
| `ScheduleReady/limited=false/10000`  | 49966, 50790, 51172 / 11264, 11264, 11264 / 128, 128, 128             | 52403, 54278, 51934 / 11264, 11264, 11264 / 128, 128, 128             |
| `ScheduleReady/limited=true/100`     | 67236, 66156, 64020 / 32600, 32600, 32600 / 222, 222, 222             | 66717, 66005, 66267 / 32600, 32600, 32600 / 222, 222, 222             |
| `ScheduleReady/limited=true/1000`    | 224486, 223163, 227583 / 273539, 273540, 273540 / 248, 248, 248       | 227607, 228242, 219950 / 273539, 273538, 273539 / 248, 248, 248       |
| `ScheduleReady/limited=true/10000`   | 1883556, 1957320, 1976700 / 2381825, 2381822, 2381825 / 324, 324, 324 | 1922154, 1890235, 1988708 / 2381820, 2381821, 2381821 / 324, 324, 324 |

</details>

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

| Arm                 |                 Ready p50 ms |                 Ready p95 ms |                 Ready p99 ms | Secret-absence check         |
| ------------------- | ---------------------------: | ---------------------------: | ---------------------------: | ---------------------------- |
| Cold create + start | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| Warm-pool restore   | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
