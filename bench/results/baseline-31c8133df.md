# Phase 0 baseline: `31c8133df` (local mode)

Raw data: [`baseline-31c8133df.json`](baseline-31c8133df.json), [`baseline-31c8133df.csv`](baseline-31c8133df.csv).

This is **not** the target-hardware baseline. It was taken in local mode on a development VM without Docker. Repeat it on the EPYC 7742 box (and the Mac Studio, if used) in external mode with the Docker backend before any phase is judged against it.

## Environment

|         |                                                                                                                                                              |
| ------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Code    | `31c8133df` plus the uncommitted Phase 0 harness and timing instrumentation (trace capture on in-process; `CHEETAH_TRACE_PIPELINE_TIMING` stderr output off) |
| Host    | Linux VM, kernel 6.12.115+, x86_64                                                                                                                           |
| CPU     | 8 logical CPUs, "Intel(R) Xeon(R) Processor" (model hidden by the hypervisor); load average was about 4–10 during the run                                    |
| Memory  | 16 GB host (`MemTotal` 16386408 kB), 14.1 GB cgroup limit                                                                                                    |
| Storage | ext4 on virtio block devices (`/` 128 GB, `/workspace` 125 GB); SQLite file and workspaces in the OS temp dir                                                |
| Go      | go1.27.3 linux/amd64 (fixture steps use this host toolchain)                                                                                                 |
| Docker  | not installed                                                                                                                                                |
| Backend | `local` agent in-process, steps run as host `sh` processes; container images ignored                                                                         |
| Server  | real HTTP API and router, SQLite datastore, in-memory FIFO queue (100 ms process tick), gRPC to the agent over loopback                                      |
| Forge   | fake forge, 0 ms latency on `File`, `Dir` and `Status`; config served from `.cheetah.yaml`                                                                   |

Command (76 s wall):

```sh
go run ./bench/cmd/cheetah-bench -local -name baseline-31c8133df -commit 31c8133df -out bench/results
```

Defaults: 20 sequential A and B runs; 10 webhook-triggered A runs; C runs cold, first-warm, then 3 repeated-unchanged; throughput at concurrency 1/8/32/64 with 3 rounds each; 5 agent-loop runs. The client polls status every 20 ms and the agent loop every 250 ms.

## Cache state

- **A:** no clone, no cache.
- **B:** one excluded warm-up run first, so the B Go build cache is warm for every sample.
- **C:** the run starts with an empty C build and module cache. `cold` is the first run, `first-warm` the second, `repeated-unchanged` the rest. The agent-loop failures run after them and share the warm C cache.
- The fixture has no module dependencies, so `dependency-restore` (`go mod download`) does no network work. No container images are involved in local mode.

## End-to-end latency (client: trigger request → poll sees terminal state)

| Pipeline | Kind                 | Conc. |   n |  p50 ms |  p95 ms |  p99 ms | completions/min |
| -------- | -------------------- | ----: | --: | ------: | ------: | ------: | --------------: |
| A        | sequential (REST)    |     1 |  20 |   109.1 |   111.9 |   116.0 |             590 |
| A        | sequential (webhook) |     1 |  10 |    89.7 |   112.0 |   112.0 |             598 |
| B        | sequential           |     1 |  20 |   300.7 |   327.3 |   361.5 |             196 |
| C        | cold                 |     1 |   1 | 12333.2 | 12333.2 | 12333.2 |               — |
| C        | first-warm           |     1 |   1 |   391.0 |   391.0 |   391.0 |               — |
| C        | repeated-unchanged   |     1 |   3 |   365.4 |   370.6 |   370.6 |               — |
| A        | throughput           |     1 |   3 |   110.3 |   131.8 |   131.8 |             540 |
| A        | throughput           |     8 |  24 |   180.4 |   200.2 |   203.9 |            2537 |
| A        | throughput           |    32 |  96 |   555.1 |   594.8 |   605.6 |            3262 |
| A        | throughput           |    64 | 192 |  1214.3 |  1274.7 |  1285.7 |            3079 |
| B        | throughput           |     1 |   3 |   303.6 |   304.1 |   304.1 |             208 |
| B        | throughput           |     8 |  24 |   478.0 |   506.3 |   516.3 |             967 |
| B        | throughput           |    32 |  96 |  1793.6 |  2275.8 |  2286.2 |             963 |
| B        | throughput           |    64 | 192 |  6790.9 |  8563.4 |  8575.3 |             545 |

Client latency includes up to one 20 ms poll interval. Throughput rounds wait for the whole batch to finish before the next one starts.

**C cold vs warm:** 12.3 s cold vs 0.37 s repeated, about 34×. Almost all of the cold time is the `test` step (12.2 s) compiling the standard library's test dependencies into an empty `GOCACHE`. This measures a compile cache, not image or module download; Docker cold-image numbers are still missing.

## Lifecycle stages (server/agent timing trace, p50 / p95 ms)

All events come from one process, so server and agent timestamps share a clock.

| Stage gap                                            | A seq (n=20)    | B seq (n=20)    | A ×64 (n=192)   | B ×64 (n=192)   |
| ---------------------------------------------------- | --------------- | --------------- | --------------- | --------------- |
| pipeline inserted → enqueue start                    | 2.3 / 3.3       | 2.6 / 3.4       | 171.1 / 299.4   | 148.5 / 314.5   |
| **enqueue → agent `Next` returned** (queue-to-start) | **78.7 / 88.3** | **59.1 / 79.0** | 156.7 / 255.7   | 167.2 / 275.1   |
| `Next` → `SetupWorkflow` returned                    | 2.4 / 3.8       | 2.5 / 3.0       | 203.8 / 314.2   | 203.6 / 314.1   |
| pipeline inserted → first step start                 | 85.5 / 95.1     | 65.8 / 86.1     | 693.5 / 915.1   | 691.0 / 871.0   |
| step `clone`                                         | —               | 10.4 / 12.4     | —               | 3006.0 / 5195.2 |
| step `noop` / `compile-test`                         | 0.5 / 0.6       | 208.0 / 223.0   | 0.6 / 201.4     | 1482.4 / 2288.5 |
| run finish → agent `Done` returned                   | 0.2 / 0.3       | 0.2 / 0.3       | 6.8 / 41.0      | 6.5 / 55.8      |
| pipeline inserted → run finish                       | 90.5 / 99.7     | 291.6 / 313.7   | 1062.7 / 1210.9 | 6665.6 / 8503.5 |
| last step exit → last log delivery                   | 496.8 / 983.6   | 498.1 / 957.4   | 1669.5 / 3033.2 | 8850.5 / 9366.0 |

For webhook-triggered A (n=10): webhook received → first step start was p50 82.7 / p95 94.9 ms, and webhook received → pipeline inserted about 1.5 ms. The config fetch took about 0.01 ms (0 ms fake-forge latency).

## Agent-facing baseline (P0.3, failing pipeline C, n=5)

The loop: trigger with `BENCH_FAIL=1`, poll the pipeline, pick the failed step, fetch `GET /api/repos/:repo_id/logs/:pipeline_number/:step_id`, and extract the `BENCH_FAILURE:` line.

| Metric                                   | Value                                                                              |
| ---------------------------------------- | ---------------------------------------------------------------------------------- |
| Failure found                            | yes, step `test`, `BENCH_FAILURE: deliberate pipeline C failure` (5/5)             |
| API calls per loop                       | 6–9 (median 7): 1 trigger, 3 status polls, 2–5 log fetches                         |
| Response bytes per loop                  | 9650–10146                                                                         |
| Bytes of the final log response          | 831                                                                                |
| Log fetches until the error was readable | 2–5 (median 3)                                                                     |
| Run finished → error readable            | p50 710 ms, p95 1202 ms (min 406)                                                  |
| Trigger → error readable                 | p50 1015 ms, p95 1521 ms                                                           |
| Log format                               | JSON array of `LogEntry`; `data` is base64 (`[]byte`), so the agent must decode it |

## Findings for later phases

- **Queue-to-start dominates the orchestration floor.** Enqueue → `Next` takes 59–79 ms p50 and up to about 100 ms, which matches the 100 ms `fifo` tick. That is most of A's 90 ms insert → finish. This is P1.1.
- **Logs arrive after the run is marked finished.** The agent batches log uploads and flushes them every 1 s (`maxLogFlushPeriod`), so the last log delivery lands about 0.5–1 s after the last step exits. An agent that reads the log right after `success`/`failure` gets an empty or partial log: every loop here needed at least one retry. This drives P0.3's 0.7 s p50 finish → readable time, against a goal of p95 < 1 s. Candidates: P2.1/P2.2, or flushing logs before `Done`.
- **At concurrency 64**, A saturates at about 3,100–3,300 completions/min. Insert → enqueue (≈170 ms) and `Next` → `SetupWorkflow` (≈200 ms) grow, pointing at SQLite write serialisation and the single agent's RPC path (P1.5, P6.1, P6.2). B is CPU-bound on 8 vCPUs above concurrency 8; at 64, clone grows to about 3 s.

## Not measured here (needs Docker on the EPYC/Mac target)

- Container start, image pull, and image cache hit/miss: the Docker backend emits `image_prepare_*`, `image_pull_*` and `image_cache` timing events, but local mode runs no containers.
- B with "image present" and C with a cold image and an empty module cache inside containers.
- A real forge (GitHub) RTT. Rerun with `-forge-file-delay`, `-forge-dir-delay` and `-forge-status-delay` set, or in external mode against a real forge.
- Run in external mode with `CHEETAH_TRACE_PIPELINE_TIMING=true` on server and agent, and pass their stderr with `-trace-log`. See `bench/README.md`.
