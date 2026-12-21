# Deep Profiling & CI/CD Speed Optimization — Local Benchmark Results

**Mode:** `cheetah-bench -local` (in-process HTTP server, file-backed SQLite datastore, fake forge, gRPC server, local host-process agent; Docker/KVM not installed on this host).  
**Command:**

```bash
go run -tags "test sqlite" ./bench/cmd/cheetah-bench -local \
  -pipelines a,b,c -runs 20 -c-runs 5 -concurrency 1,8,32 -rounds 2 \
  -webhook-runs 10 -agent-runs 5
```

**Baseline:** `main` (`b697368c2`)  
**Optimized:** `feat/deep-speed-opt` (`deep-speed-local.json`, `deep-speed-local.csv`)

## Profile Findings on `main` (`b697368c2`)

Go `pprof` (`-cpuprofile`, `-memprofile`, `-mutexprofile`, `-blockprofile`) against 320 concurrent Pipeline A runs (`c=32`, 8 logical CPUs) uncovered four high-ROI bottlenecks:

1. **SQLite WAL read/write serialization (`8845d6d6f3`):** `database/sql.(*DB).conn` accumulated **142.16 s** of goroutine blocking in a 4.3 s run (**85.85%** from `SELECT` queries) because file-backed SQLite lacked a concurrent read pool and `_txlock=immediate`. Adding a query-only WAL read pool plus `_txlock=immediate` and `_temp_store=MEMORY` cut read blocking from **122.05 s → 0.08 s** (1,458× reduction).
2. **1 MiB/step log buffer allocation churn (`cc983144b7`):** `pipeline/utils.CopyLineByLine` allocated **333.08 MB** (**25.95%** of total heap allocations) from `make([]byte, maxSize)` per step. Pooling 16 KiB read buffers and writing complete lines directly dropped the short-step benchmark from **1,052,696 B/op, 3 allocs/op → 0 B/op, 0 allocs/op**.
3. **Unconditional `WorkflowGetTree` and JSON/ULID marshaling on 0 subscribers (`28bc68ea12`):** `RPC.Init`, `RPC.Update` (twice per step), `RPC.Done`, and `PublishPipelineEvent` ran 2-query workflow-tree loads and JSON/ULID marshaling even when no UI/SSE subscribers were connected. Tracking an atomic subscriber count skips those queries and marshaling when idle while keeping active-subscriber delivery unchanged.
4. **Back-to-back SQLite write transactions (`cd222044bc`):** Combining config-link + workflow/step insert + pending transition in `pipeline.Create` (3 tx → 1 tx) and pipeline + workflow running updates in `RPC.Init` (2 tx → 1 tx) reduced SQLite write-lock queueing under high concurrency.

In the 320-pipeline `c=32` `pprof` load test, total runtime dropped from **4.26 s → 0.94 s (4.56× faster)** and heap allocations dropped from **1,283 MB → 608 MB (-52.6%)**.

## Summary Table (`cheetah-bench -local`)

| Scenario                          | Metric                                          | Baseline (`b697368c2`) |      Optimized |              Change |
| --------------------------------- | ----------------------------------------------- | ---------------------: | -------------: | ------------------: |
| **Pipeline A (seq, c=1)**         | `pipeline_inserted_to_first_step_start` p50     |                5.12 ms |    **4.37 ms** |          **-14.5%** |
| **Pipeline A (seq, c=1)**         | `next_return_to_setup_workflow_return` p50      |                1.53 ms |    **1.09 ms** |          **-28.6%** |
| **Pipeline A (seq, c=1)**         | `pipeline_inserted_to_run_finish` p50           |                8.47 ms |    **7.74 ms** |           **-8.6%** |
| **Pipeline A (webhook, c=1)**     | `pipeline_inserted_to_run_finish` p50           |                7.88 ms |    **7.57 ms** |           **-3.9%** |
| **Pipeline A (throughput, c=8)**  | Completions / min                               |              6,243 cpm | **11,556 cpm** |  **+85.1% (1.85×)** |
| **Pipeline A (throughput, c=8)**  | Client latency p50                              |               69.08 ms |   **31.83 ms** |          **-53.9%** |
| **Pipeline A (throughput, c=8)**  | `pipeline_inserted_to_run_finish` p50           |               48.98 ms |   **19.98 ms** |          **-59.2%** |
| **Pipeline A (throughput, c=32)** | Completions / min                               |              5,247 cpm | **14,706 cpm** | **+180.3% (2.80×)** |
| **Pipeline A (throughput, c=32)** | Client latency p50                              |              343.42 ms |  **106.90 ms** |          **-68.9%** |
| **Pipeline A (throughput, c=32)** | `pipeline_inserted_to_enqueue_start` p50        |               36.90 ms |    **7.76 ms** |          **-79.0%** |
| **Pipeline A (throughput, c=32)** | `next_return_to_setup_workflow_return` p50      |               54.19 ms |    **4.12 ms** |          **-92.4%** |
| **Pipeline A (throughput, c=32)** | `setup_workflow_return_to_first_step_start` p50 |               27.67 ms |    **3.21 ms** |          **-88.4%** |
| **Pipeline A (throughput, c=32)** | `pipeline_inserted_to_first_step_start` p50     |              156.59 ms |   **45.31 ms** |          **-71.1%** |
| **Pipeline A (throughput, c=32)** | `last_step_exit_to_done_return` p50             |              135.61 ms |   **31.33 ms** |          **-76.9%** |
| **Pipeline A (throughput, c=32)** | `last_step_exit_to_last_log_delivery` p50       |               42.20 ms |   **10.76 ms** |          **-74.5%** |
| **Pipeline A (throughput, c=32)** | `pipeline_inserted_to_run_finish` p50           |              286.40 ms |   **78.42 ms** |          **-72.6%** |
| **Pipeline B (throughput, c=8)**  | Completions / min                               |              1,245 cpm |  **1,315 cpm** |           **+5.6%** |
| **Pipeline B (throughput, c=32)** | Completions / min                               |              1,253 cpm |  **1,322 cpm** |           **+5.5%** |
| **Pipeline B (throughput, c=32)** | `pipeline_inserted_to_first_step_start` p50     |              148.88 ms |   **63.16 ms** |          **-57.6%** |
| **Pipeline B (throughput, c=32)** | `last_step_exit_to_done_return` p50             |               43.13 ms |   **23.24 ms** |          **-46.1%** |
| **Agent loop (failing C)**        | `finish_to_read` p50                            |              243.55 ms |  **238.65 ms** |           **-2.0%** |
| **Agent loop (failing C)**        | `trigger_to_read` p50                           |              509.27 ms |  **508.09 ms** |           **-0.2%** |
