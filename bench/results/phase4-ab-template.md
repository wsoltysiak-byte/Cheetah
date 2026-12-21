# Phase 4 — Pipeline D A/B evaluation and decision record

**Status: PENDING — not yet run.** This is a template, not benchmark evidence. Leave cells PENDING until measured; if a track cannot support all three arms at parity, record why and leave that comparison undecided.

## Run record

| Track          | Topology                                                                                        | Host, runtime and versions | SHA, CPU / GB / concurrency, mirror | JSON / Markdown / pipeline logs |
| -------------- | ----------------------------------------------------------------------------------------------- | -------------------------- | ----------------------------------- | ------------------------------- |
| `linux-epyc`   | Cheetah and Docker backend on native Linux/EPYC                                                 | PENDING                    | PENDING                             | PENDING                         |
| `mac-native`   | Native macOS Cheetah server and agent; record the Linux container runtime/VM used by Pipeline D | PENDING                    | PENDING                             | PENDING                         |
| `linux-on-mac` | Cheetah server, agent and Docker backend inside a Linux guest on Mac hardware                   | PENDING                    | PENDING                             | PENDING                         |

Do not merge tracks, including the two Mac tracks. On `mac-native`, verify socket mounts, registry routing and resource limits across the runtime boundary; never substitute a guest-hosted Cheetah agent and call it native. Compare only within each track. Record the date, operator, OS/architecture, Cheetah and builder versions, image digests, storage/filesystem, and VM configuration for that track.

## Parity checklist (complete before collecting data)

- [ ] Three distinct activated repos point at the same full commit via the same pinned branch. Set their pipeline paths to `bench/pipelines/d_alone.yaml`, `bench/pipelines/d_buildkit.yaml`, and `bench/pipelines/d_dagger.yaml` respectively. Do not copy a fixture over the default pipeline config in a way that changes the measured SHA. Suppress unrelated push/manual runs during measurement.
- [ ] Each arm clones and builds the unchanged `bench/pipelines/d` Dockerfile and context for the same platform, runs its tests, and publishes to the same local writable registry. Verify the published images behave the same (pull and run each on the target architecture). Baseline uses the Docker daemon's normal build cache, not a persistent standalone builder. Confirm expected cache hits in warm logs.
- [ ] Match CPU, memory, storage and pipeline concurrency. Count the builder/engine and any guest overhead in the declared resource envelope, not just the step container. Ensure the scheduler and repo settings actually admit the intended concurrent pipelines. Keep host load and other jobs out of the measurement.
- [ ] Match registry placement and pull-mirror policy (or use `none` for all arms); record effective endpoints. Use the [BuildKit deployment](../../contrib/deploy/buildkit/) for the builder and writable registry, and the [Dagger deployment](../../contrib/dagger/) for the local engine; attach Dagger to the writable registry network and configure the HTTP registry as documented. Alone pushes via the host daemon at `127.0.0.1:5001`; the other builders push via `local-registry:5000`. Disable Dagger Cloud. Restrict agent eligibility and trusted volumes to the dedicated benchmark projects; the sockets grant privileged access even when mounted read-only.
- [ ] On dedicated benchmark infrastructure, provide a reset executable that takes exactly one argument (`cheetah-alone`, `cheetah-buildkit`, or `cheetah-dagger`). It must synchronously clear the relevant builder cache before each cold sample, including BuildKit's `pipeline-d/buildkit:buildcache` registry state, and fail nonzero if the reset fails. A daemon restart alone is not a reset. Keep runner-image and mirror state equivalent across cold runs; record what is reset and archive the executable. Keep caches after the last cold run so that it seeds the warm batch. Do not clear shared production caches.
- [ ] Predeclare run counts, poll interval, success criteria and exclusions. Run a smoke pass separately and reset again before collection. Use the same client location and poll interval within each track. Keep raw JSON and logs; investigate failures or outliers instead of silently dropping runs. Nearest-rank p99 for fewer than 100 samples is the maximum; note low sample counts and collect more before making a tail-latency decision.

## Reproduction

From the checkout root, run the following **once per track**. For each invocation, set `TRACK` to `linux-epyc`, `mac-native`, or `linux-on-mac`, and set `CHEETAH_BENCH_SERVER`, `CHEETAH_BENCH_TOKEN` (a personal access token with push permission), `FIXTURE_REF` (the pinned branch in all three repos), `CPU`, `MEMORY_GB`, `CONCURRENCY`, `COLD_RUNS`, `WARM_RUNS`, `REGISTRY_MIRROR` (or `none`), `REPO_ALONE`, `REPO_BUILDKIT`, `REPO_DAGGER`, and `RESET` (absolute executable path) to the recorded values for that track. Check out the exact fixture revision locally. Keep the token out of command history and artifacts.

```sh
set -eu
COMMIT=$(git rev-parse HEAD)
PREFIX="bench/results/phase4-ab-${TRACK}-${COMMIT}"
set -- --track "$TRACK" --commit "$COMMIT" --branch "$FIXTURE_REF" \
  --cpu "$CPU" --memory-gb "$MEMORY_GB" --concurrency "$CONCURRENCY" \
  --cold-runs "$COLD_RUNS" --warm-runs "$WARM_RUNS" --poll 250ms \
  --registry-mirror "$REGISTRY_MIRROR" \
  --repo-alone "$REPO_ALONE" --repo-buildkit "$REPO_BUILDKIT" --repo-dagger "$REPO_DAGGER"

go run ./cmd/cli lint bench/pipelines/d_alone.yaml bench/pipelines/d_buildkit.yaml bench/pipelines/d_dagger.yaml
go run ./bench/cmd/cheetah-bench-ab "$@" --dry-run \
  --out-json "$PREFIX-plan.json" --out-md "$PREFIX-plan.md"
go run ./bench/cmd/cheetah-bench-ab "$@" --server "$CHEETAH_BENCH_SERVER" --reset "$RESET" \
  --out-json "$PREFIX.json" --out-md "$PREFIX.md"
```

Repeat complete comparisons in fresh sessions to check reproducibility. The harness measures elapsed time from the REST trigger until polling observes a terminal result, including queueing, clone, build, publish and polling overhead. Cold runs are serial; warm runs are batched to the declared concurrency. Speedup is the same-track, same-phase `cheetah-alone` percentile divided by the arm's percentile (above 1 is faster).

## Cold builds

| Track          | Arm                |       n |  p50 ms |  p95 ms |  p99 ms | p50 / p95 / p99 speedup |
| -------------- | ------------------ | ------: | ------: | ------: | ------: | ----------------------- |
| `linux-epyc`   | Cheetah alone      | PENDING | PENDING | PENDING | PENDING | PENDING                 |
| `linux-epyc`   | Cheetah + BuildKit | PENDING | PENDING | PENDING | PENDING | PENDING                 |
| `linux-epyc`   | Cheetah + Dagger   | PENDING | PENDING | PENDING | PENDING | PENDING                 |
| `mac-native`   | Cheetah alone      | PENDING | PENDING | PENDING | PENDING | PENDING                 |
| `mac-native`   | Cheetah + BuildKit | PENDING | PENDING | PENDING | PENDING | PENDING                 |
| `mac-native`   | Cheetah + Dagger   | PENDING | PENDING | PENDING | PENDING | PENDING                 |
| `linux-on-mac` | Cheetah alone      | PENDING | PENDING | PENDING | PENDING | PENDING                 |
| `linux-on-mac` | Cheetah + BuildKit | PENDING | PENDING | PENDING | PENDING | PENDING                 |
| `linux-on-mac` | Cheetah + Dagger   | PENDING | PENDING | PENDING | PENDING | PENDING                 |

## Warm builds

| Track          | Arm                |       n |  p50 ms |  p95 ms |  p99 ms | p50 / p95 / p99 speedup |
| -------------- | ------------------ | ------: | ------: | ------: | ------: | ----------------------- |
| `linux-epyc`   | Cheetah alone      | PENDING | PENDING | PENDING | PENDING | PENDING                 |
| `linux-epyc`   | Cheetah + BuildKit | PENDING | PENDING | PENDING | PENDING | PENDING                 |
| `linux-epyc`   | Cheetah + Dagger   | PENDING | PENDING | PENDING | PENDING | PENDING                 |
| `mac-native`   | Cheetah alone      | PENDING | PENDING | PENDING | PENDING | PENDING                 |
| `mac-native`   | Cheetah + BuildKit | PENDING | PENDING | PENDING | PENDING | PENDING                 |
| `mac-native`   | Cheetah + Dagger   | PENDING | PENDING | PENDING | PENDING | PENDING                 |
| `linux-on-mac` | Cheetah alone      | PENDING | PENDING | PENDING | PENDING | PENDING                 |
| `linux-on-mac` | Cheetah + BuildKit | PENDING | PENDING | PENDING | PENDING | PENDING                 |
| `linux-on-mac` | Cheetah + Dagger   | PENDING | PENDING | PENDING | PENDING | PENDING                 |

## Decision rubric

Set minimum warm p95 improvement and maximum tolerable cold p95 and p99 regressions **before** measuring. Evaluate p50 for typical behavior, p95 for recurring delays, and p99 for tail risk. Require repeatability on the deployment's track, output parity, and acceptable reliability, cache disk use, host permissions, and operational cost. A missing or invalid comparison is not evidence for an adoption decision.

- **Stay on Cheetah alone** when neither candidate clears the predeclared thresholds, or the faster arm adds unacceptable resource use, reliability or operational risk. Prefer the baseline when the improvement is indistinguishable from run-to-run variation.
- **Adopt P4.1 BuildKit** for Dockerfile-centric workloads when the persistent builder and registry cache clear the latency gates, remain supportable, and Dagger offers no material additional benefit for that workload.
- **Adopt P4.2 Dagger** when the local engine clears the same gates and either outperforms BuildKit enough to justify the added engine or its reusable local/CI workflows provide a documented benefit worth that cost. Confirm that no cloud dependency is introduced.

| Decision field                                               | Record  |
| ------------------------------------------------------------ | ------- |
| Owner / date / deployment track                              | PENDING |
| Warm p95 gain floor / cold p95 and p99 regression ceilings   | PENDING |
| Selected arm and supporting artifact links                   | PENDING |
| Rejected alternatives and trade-offs                         | PENDING |
| Pilot scope, monitoring, rollback conditions and review date | PENDING |
