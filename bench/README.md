# Cheetah benchmark harness

`cheetah-bench` measures how long pipelines take from trigger to result, and how an agent reads a failure. Results let each phase of the speed plan be compared with the baseline in `results/`.

## Pipelines

| Pipeline | File               | What it measures                                                                                                                                                                                                           |
| -------- | ------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| A        | `pipelines/a.yaml` | `skip_clone: true`, one step `true`: orchestration floor                                                                                                                                                                   |
| B        | `pipelines/b.yaml` | clone of the fixture repo, then one compile/test step                                                                                                                                                                      |
| C        | `pipelines/c.yaml` | clone, `dependency-restore`, `build`, `test`. Runs once cold, once first-warm, then repeated-unchanged. With pipeline variable `BENCH_FAIL=1` the `test` step fails with a `BENCH_FAILURE:` line (used by the agent loop). |

`fixtures/` creates the fixture repository: a small Go module with no dependencies and a reproducible commit.

## Pipeline D: Phase 4 builder comparison

The three Pipeline D fixtures build, test, and publish the same
`pipelines/d/` Dockerfile and Go app. `d_alone.yaml` uses the Docker daemon
already on the Cheetah agent host; `d_buildkit.yaml` uses a persistent BuildKit
builder with registry-backed cache; `d_dagger.yaml` uses a persistent local
Dagger engine, without Dagger Cloud.

Preview the plan without a server or Docker (omit `--out-md -` for JSON):

```sh
go run ./bench/cmd/cheetah-bench-ab --dry-run --track linux-epyc \
  --commit "$(git rev-parse HEAD)" --cpu 8 --memory-gb 16 --out-md -
```

For a live run, use `--server` and `CHEETAH_BENCH_TOKEN` (or `--token`).
Bind distinct activated repos to the three fixtures with `--repo-alone`,
`--repo-buildkit`, and `--repo-dagger`. Pin the same commit on `--branch`
in all repos. Supply `--reset` with an executable that clears the named arm's
cache before every cold run. The last cold run primes that arm's warm cache;
`--concurrency` bounds warm batches. CPU, memory and mirror settings are
declared in the reports but must be enforced on the infrastructure.

Choose `--out-json` and/or `--out-md` to set output paths (use `-` for stdout).
Report speedups are against `cheetah-alone` within the same track and phase.
See the [Phase 4 decision record](results/phase4-ab-template.md) for setup,
reproduction commands, and the rules for comparing `linux-epyc`,
`mac-native`, and `linux-on-mac` without mixing them.

## Local mode (default)

With `CHEETAH_BENCH_SERVER` unset, the harness starts in one process:

- the Cheetah HTTP API, a SQLite datastore and the FIFO queue;
- a fake forge with configurable `File`, `Dir` and `Status` latency;
- an agent on the local backend.

It needs `git`, `go` and cgo for SQLite (`CGO_ENABLED=1`). It does not need Docker. Steps run as host shell commands: images are ignored, the clone step clones the fixture offline, and B and C each get their own Go build and module cache.

```sh
go run ./bench/cmd/cheetah-bench -out bench/results
go run ./bench/cmd/cheetah-bench -forge-file-delay 150ms -forge-dir-delay 150ms -forge-status-delay 200ms
```

The router embeds `web/dist`. On a checkout without a built UI, create `web/dist/index.html` first.

## External mode

Set `CHEETAH_BENCH_SERVER` and `CHEETAH_BENCH_TOKEN` (a personal access token with push access). Repos must already be activated with `a.yaml`, `b.yaml` and `c.yaml` as their pipeline config. Pass each repo ID with `-repo-a`, `-repo-b` and `-repo-c`, or with `CHEETAH_BENCH_REPO_A`, `_B` and `_C`. `-repo-c-fail` defaults to the C repo. The harness triggers runs with `POST /api/repos/:repo_id/pipelines` and polls `GET /api/repos/:repo_id/pipelines/:pipeline_number`.

For stage timings, run the server and agent with `CHEETAH_TRACE_PIPELINE_TIMING=true` (`WOODPECKER_TRACE_PIPELINE_TIMING` also works), collect their stderr into one file, and pass it with `-trace-log`. Timestamps are only paired when both come from the same process.

The harness cannot reset caches on a remote server. Clear images and caches before a cold C run.

## Output

Each run writes `<name>.json` and `<name>.csv`. The default name is `bench-<commit>`.

- **Latency:** per scenario, client latency p50/p95/p99 and completions per minute. Sequential runs use concurrency 1. Throughput mode runs `-rounds` batches of A and B at each `-concurrency` level (default 1, 8, 32, 64).
- **Stage gaps:** from the timing trace, e.g. `queue_to_start_agent_next_return` and `pipeline_inserted_to_first_step_start`, plus per-step durations (`step:<name>`).
- **Agent loop:** a failing pipeline C diagnosed through the public API: trigger, wait, find the failing step, fetch `GET /api/repos/:repo_id/logs/:pipeline_number/:step_id`, extract the error. It records API calls, response bytes, log fetches, the time from run finish to readable result, and whether log data is base64 in JSON.
