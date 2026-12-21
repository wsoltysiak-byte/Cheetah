# E2E CI/CD Speed Optimization — Local Benchmark Results

**Mode:** `cheetah-bench -local` (in-process HTTP server, SQLite datastore, fake forge, gRPC server, local host-process agent; Docker/KVM not installed on this host).  
**Command:**

```bash
go run -tags "test sqlite" ./bench/cmd/cheetah-bench -local \
  -pipelines a,b,c -runs 20 -c-runs 5 -concurrency 1,8,32 -rounds 2 \
  -webhook-runs 10 -agent-runs 5
```

**Baseline:** `main` (`740feb989`)  
**Optimized:** `feat/e2e-ci-cd-speed` (`e2e-speed-local.json`, `e2e-speed-local.csv`)

## Summary Table (Local Host)

| Scenario                          | Metric                                    | Baseline (`main`) |          Optimized |                   Change |
| --------------------------------- | ----------------------------------------- | ----------------: | -----------------: | -----------------------: |
| **Agent loop (failing C)**        | `finish_to_read` p50                      |         737.35 ms |        **4.16 ms** | **-99.4% (177x faster)** |
| **Agent loop (failing C)**        | `finish_to_read` p95                      |         978.78 ms |       **14.18 ms** |               **-98.6%** |
| **Agent loop (failing C)**        | `trigger_to_read` p50                     |       1,015.90 ms |      **255.95 ms** | **-74.8% (4.0x faster)** |
| **Agent loop (failing C)**        | Log fetches per run                       |     2–4 (retries) | **1** (all 5 runs) |            **0 retries** |
| **Pipeline A (seq, c=1)**         | `pipeline_inserted_to_run_finish` p50     |           14.4 ms |         **7.5 ms** |               **-47.9%** |
| **Pipeline A (seq, c=1)**         | `last_step_exit_to_last_log_delivery` p50 |          712.0 ms |         **0.7 ms** |               **-99.9%** |
| **Pipeline A (webhook, c=1)**     | `pipeline_inserted_to_run_finish` p50     |           12.9 ms |         **7.4 ms** |               **-42.6%** |
| **Pipeline A (throughput, c=8)**  | Completions / min                         |         4,060 cpm |      **6,406 cpm** |               **+57.8%** |
| **Pipeline A (throughput, c=8)**  | `pipeline_inserted_to_run_finish` p50     |           93.9 ms |        **46.9 ms** |               **-50.1%** |
| **Pipeline A (throughput, c=32)** | Completions / min                         |         3,589 cpm |      **6,167 cpm** |               **+71.8%** |
| **Pipeline A (throughput, c=32)** | Client latency p50                        |          501.1 ms |       **282.1 ms** |               **-43.7%** |
| **Pipeline A (throughput, c=32)** | `pipeline_inserted_to_run_finish` p50     |          409.0 ms |       **235.3 ms** |               **-42.5%** |
| **Pipeline B (seq, c=1)**         | Client latency p50                        |          262.3 ms |       **235.6 ms** |               **-10.2%** |
| **Pipeline B (throughput, c=8)**  | Completions / min                         |         1,014 cpm |      **1,185 cpm** |               **+16.9%** |
| **Pipeline B (throughput, c=32)** | Completions / min                         |           888 cpm |      **1,243 cpm** |               **+40.0%** |
| **Pipeline B (throughput, c=32)** | `last_step_exit_to_done_return` p50       |          158.1 ms |        **31.5 ms** |               **-80.1%** |
| **Pipeline B (throughput, c=32)** | `last_step_exit_to_last_log_delivery` p50 |        1,649.3 ms |         **2.7 ms** |               **-99.8%** |
| **Overall benchmark wall time**   | Total suite wall time                     |           46.20 s |        **37.73 s** |               **-18.3%** |

## Notes

- All numbers above are measured on this local Linux host (`go1.27.3`, 8 logical CPUs, local host-process agent).
- Docker-backed container cold/warm start and KVM/microsandbox benchmarks remain for target EPYC / Mac Studio hardware.
