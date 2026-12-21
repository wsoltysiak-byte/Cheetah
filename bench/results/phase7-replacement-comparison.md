# Phase 7 — Replacement comparison harness and decision record (P7.4)

**Default decision: stay on Cheetah.** Replacement is not triggered by default. Run this evaluation only if a measured bottleneck remains on the intended target hardware after deploying and tuning the applicable Phases 1–6 changes. A development-VM run, a microbenchmark, or a missing comparison is not a trigger. This record does not select or adopt a replacement.

## Run record and parity checklist

| Track          | Placement                                                                                                                                                                   |
| -------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `linux-epyc`   | AMD EPYC 7742, 2 × 64 cores, 512 GB RAM; native Linux, local NVMe, Docker; KVM for any separate Microsandbox control.                                                       |
| `mac-native`   | Mac Studio (Apple Silicon, arm64); native macOS Cheetah server and agent, with the Linux container runtime/VM accounted for. Native Microsandbox uses Hypervisor.framework. |
| `linux-on-mac` | Same Mac Studio; server, runner/agent and Docker backend inside a Linux guest for **all** arms. Budget the guest equally.                                                   |

Compare only within a track. If a candidate cannot match `mac-native` placement, leave that comparison pending and use `linux-on-mac` with a fresh Cheetah baseline; do not use Linux-on-Mac results as native macOS results. These are the [Phase 4 tracks](phase4-ab-template.md#run-record), with the [Phase 5 isolation distinction](phase5-microsandbox-spike.md#platform-and-feature-matrix) and [Phase 6 single-box setup](phase6-scale-template.md#common-harness-setup).

- [ ] Record product and runner/agent versions, binary/image digests, Cheetah SHA and enabled Phase 1–6 settings, fixture refs and SHAs, OS/kernel, CPU/NUMA affinity, RAM, NVMe/filesystem, DB backend/durability, registry/mirror, daemon/builder topology, cache/pool settings, and any Mac VM overhead. Use the same host, CPU/RAM/disk envelope, job slot count (64), docker version/topology and client placement per track. Include control-plane, forge, DB and worker overhead in the host budget. Stop inactive CI services; leave the local fixture forge and registry in place. No other workloads.
- [ ] Use the same read-only local fixture content, Git history, checkout depth, Go versions, architecture-specific image digests, commands and D builder/registry for each matched cell. The CI-specific manifests may be commits on top of the fixture SHA; diff and archive them, verify the source tree hashes excluding those manifests, and record the exact run SHA for each arm. Pin transitive workflow tools and use only local Git, registry/mirror, and dependency endpoints. No public actions, hosted runners, Dagger Cloud, or KiCI hosted MCP. Match effective network and privilege policy. Never mount builder sockets on untrusted jobs.
- [ ] Use a dedicated, identically provisioned Docker data root, cache directories, and registry namespaces per arm and session. Seed equivalent CI database state, keep controller processes and required service images up, and drain the queue before a reset. **Cold** means empty workload image, Go module/build, checkout/workspace, builder and registry build-cache state, with the warm pool empty/bypassed. Reset before each cold run; keep the local mirror's seed blobs fixed and do not time reset. Keep the D engine itself up when the selected Phase 4 arm requires a persistent builder. **Warm** means fresh job workspaces, with only the declared reusable caches retained and pre-primed from the same fixture; no reuse of test results or published tags as a substitute for work. Keep pool restore off in the matched Docker comparison. If selected in production, measure Cheetah with warm-pool restore or Microsandbox separately, with its actual isolation and cache policy. Never disable a deployed optimization to manufacture the trigger.
- [ ] Archive the reset procedure, fixture manifests, exact client/adapters, config, redacted raw samples and service/agent logs. Before collecting samples, smoke-test every route and job (including D publish and failing C); confirm expected outputs, checkout behavior, image digests and permissions. For D, resolve the published reference in the local registry and run it to verify `Hello, Cheetah!`. If the pinned release cannot match a cell, record the gap, not a zero or an estimate. A workaround belongs in a separately labelled matched profile, with Cheetah rerun too.

## Workloads

| Pipeline | Canonical definition                                                                                               | Equivalent work in each arm                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| -------- | ------------------------------------------------------------------------------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| A        | [a.yaml](../pipelines/a.yaml)                                                                                      | No source checkout (`skip_clone: true`); one `true` step in `alpine:3.23`. Workflow-definition lookup still counts.                                                                                                                                                                                                                                                                                                                                                                                                                    |
| B        | [b.yaml](../pipelines/b.yaml)                                                                                      | Clone the [Phase 0 fixture](../fixtures/repo.go), a small dependency-free Go module. One `compile-test` step in `golang:1.25-alpine`: `GOMAXPROCS=2 go test -p 1 -count=1 ./...`.                                                                                                                                                                                                                                                                                                                                                      |
| C        | [c.yaml](../pipelines/c.yaml)                                                                                      | Same clone and Go image. Named steps `dependency-restore` (`go mod download`), `build` (`GOMAXPROCS=2 go build -p 1 ./...`), and `test` (B's test command and the exact failure conditional in `c.yaml`). The fixture has no external modules. For the separate agent workload, set `BENCH_FAIL=1`; the tests must pass before `test` prints `BENCH_FAILURE: deliberate pipeline C failure` and exits 1.                                                                                                                               |
| D        | [alone](../pipelines/d_alone.yaml), [BuildKit](../pipelines/d_buildkit.yaml), [Dagger](../pipelines/d_dagger.yaml) | Build, test and publish the same [Dockerfile and Go app](../pipelines/d/) to the local registry. Compare the stock `d_alone` Docker arm first. If production selected BuildKit or Dagger, also compare that same pinned builder, command, cache policy and registry across schedulers; use the deployed arm for the decision. Keep the build context unchanged, use a unique tag per run, and validate that it resolves and the published image returns the expected output. Do not compare two different builders as a scheduler win. |

For D in every arm (including the Cheetah lane configs), namespace the output image by arm/session/lane and tag it by run number or delivery UUID. Keep cache references separate from output references and preserve the chosen Phase 4 cache-sharing policy across lanes.

## Sampling and measurement

1. Run two fresh sessions per track/profile; reverse arm order on the second. In each session/reset scope run five untimed warmup invocations and then 100 measured invocations per serial pipeline A–D, per cache state. For cold, reset before **each** invocation including warmups; the five warmups stabilize the service/client, not the workload cache. For warm, reset once, then prime with the five warmups and retain cache state. Record any first-warm diagnostic from a separate reset/seed sequence (as in Phase 0), never mix it into repeated-warm percentiles.
2. Run warm throughput for **each** of A–D at 1/8/32/64 concurrent pipelines. Reset per level; prime with five untimed full batches, then measure 100 full batches per level. Start exactly `level` client workers behind a barrier; release all once, submit one pipeline per worker, and wait for all terminal results before the next batch. Use fixed lanes in every arm (one fixture repo per lane, reused between batches, one in-flight run per lane). If a warm cache must be keyed per lane, use stable keys and prime every lane. These are concurrent **pipelines**, not jobs within a pipeline.
3. Run the serial warm failing-C agent workload separately: five warmups and 100 measured runs per session. Start at submit; stop when the client can return the failed step, failure status and exact marker from the run's own logs, with exit code 1 where exposed. Also record terminal-observed → readable result, log fetch count, API calls and response-body bytes. A missing step identity or unreadable marker is a failure, not a fast result. Record missing exit-code metadata as an ergonomics gap. Do not subtract server `finished` timestamps of different precision to compare products.
4. Use one client on the same monotonic clock for submit, first terminal observation and readable result. Start just before sending the trigger (payload prepared; include run ID discovery, queue, clone, build/publish and polling delay). Issue the first status read immediately, then poll every 20 ms after the previous status request finishes; for the agent case use 250 ms for status and log polls, including a first immediate log read. Use a 10-minute submit-to-terminal deadline and a further 30-second agent log deadline; no trigger retries or replacing failures with new observations. Use persistent HTTP connections and `Accept-Encoding: identity` across arms. If the client hits a resource limit, fix its equal allocation and restart the session, not just the slow arm.
5. Write one raw row per run with track, profile, arm, fixture/commit, cache state, session, pipeline, lane, batch, level, run ID, outcome, elapsed ms and agent metrics where applicable. Add batch wall time from barrier release to last terminal observation. Compute nearest-rank p50/p95/p99 (`sorted[ceil(q*n)-1]` for quantile `q`) over all pipeline samples **within each cell and session**; compute throughput as `60 × successful completions / sum(batch wall seconds)`. Retain timeouts, incorrect outputs and job failures in the raw data; report the error count separately. Do not use a failed cell for a speed claim. Only the specified failure in the agent workload is an expected outcome. Treat missing required cells as inconclusive.

## Reproduction

Use the schedule above as the comparison harness: use the adapters below in the same client, and store raw JSON/CSV under an output directory named by track/profile/arm/session. The `curl` commands are endpoint smoke checks and payload examples; implement those same requests in the client rather than spawning `curl` or a CLI per status poll. The repo's two harnesses are useful Cheetah controls, not the cross-arm driver: neither implements the entire shared schedule or can reset a remote Docker cache. Supply all tokens out of band, preferably via protected credential files; never archive auth headers, registration secrets or credentials from bootstrap logs.

### Cheetah (Phases 1–6)

Use [external mode](../README.md#external-mode) with the Phase 6 deployment and production settings recorded. Activate the pinned fixture repos and use the corresponding canonical YAML as each repo's pipeline config; activate separate trusted Docker-labelled D repos per builder as in the [Phase 4 parity checklist](phase4-ab-template.md#parity-checklist-complete-before-collecting-data). Do not use the in-process local backend. With the required [build prerequisites](../README.md#local-mode-default), set `OUT`, `CHEETAH_BENCH_SERVER`, `CHEETAH_BENCH_TOKEN`, `CHEETAH_BENCH_REPO_A`, `CHEETAH_BENCH_REPO_B`, `CHEETAH_BENCH_REPO_C`, and `FIXTURE_REF` (branch). On the dedicated Docker deployment:

```bash
mkdir -p "$OUT"
CGO_ENABLED=1 go build -o "$OUT/cheetah-bench" ./bench/cmd/cheetah-bench
"$OUT/cheetah-bench" -pipelines a,b,c -branch "$FIXTURE_REF" \
  -runs 1 -c-runs 2 -concurrency= -webhook-runs 0 -agent-runs 1 \
  -poll 20ms -agent-poll 250ms -out "$OUT" -name cheetah-smoke
```

For timed runs, export `CID` for the lane's numeric repo ID and `BENCH_FAIL` (`0` normally, `1` for agent C); use the `.number` returned by the POST for `NUMBER`:

```bash
C="$CHEETAH_BENCH_SERVER/api/repos/$CID"
body=$(jq -cn --arg ref "$FIXTURE_REF" --arg fail "$BENCH_FAIL" \
  '{branch:$ref, variables:{BENCH_FAIL:$fail}}')
curl -fsS -H "Authorization: Bearer $CHEETAH_BENCH_TOKEN" \
  -H 'Content-Type: application/json' -d "$body" "$C/pipelines"
curl -fsS -H "Authorization: Bearer $CHEETAH_BENCH_TOKEN" "$C/pipelines/$NUMBER"
curl -fsS -H "Authorization: Bearer $CHEETAH_BENCH_TOKEN" "$C/logs/$NUMBER/$STEP_ID"
```

Read `.status`; `success` is expected normally and `failure` for agent C. In the terminal pipeline select the failing `test` child in `.workflows[].children[]` by name and state; take its `.id` and `.exit_code`, and decode each `.data` base64 log entry to find the marker, as in [P0.3](../agent_loop/loop.go). The D terminal path is the same; use each run's published tag to check the registry outside the latency window.

### Forgejo Actions (separate comparison service only)

Run a pinned [Forgejo Actions service](https://forgejo.org/docs/v17.0/admin/actions/) and its separately installed [Forgejo Runner](https://forgejo.org/docs/v17.0/admin/actions/registration/), e.g. Forgejo v17.0.4 (confirm the pinned instance's `/swagger.v1.json` has the dispatch, run, jobs and job-log routes below). Enable Actions only on fixture repos. Register the runner with that instance, configure `runner.capacity: 64` in its generated config (split across runners only if the declared layout requires it), and start `forgejo-runner daemon --config "$FORGEJO_RUNNER_CONFIG"`. Use Docker runner labels mapped to the matched pinned images; no host-shell label. Do not bake the runner or Forgejo code into Cheetah.

In each lane repo put one `.forgejo/workflows/bench.yml` with `workflow_dispatch` and a string `bench_fail` input defaulting to `0`. Use one job with named `run` steps, no checkout for A, and a pinned checkout from the local forge for B–D. Keep the clone depth and workspaces equivalent; disable checkout credential persistence. For C bind `BENCH_FAIL` to `${{ inputs.bench_fail }}` and copy the original conditional verbatim. For D use the same local builder and registry as the paired Cheetah arm, adapting only socket/endpoint syntax and the run tag (`${{ forgejo.run_number }}` in the lane's output namespace).

Set `FA` to `https://<local-forgejo>/api/v1/repos/<owner>/<lane-repo>/actions` and supply `FORGEJO_TOKEN` with the required fixture repo permissions. Request run info to correlate concurrent dispatches; take `RUN_ID` from the 201 response's `.id` (not `.run_number`):

```bash
body=$(jq -cn --arg ref "$FIXTURE_REF" --arg fail "$BENCH_FAIL" \
  '{ref:$ref,return_run_info:true,inputs:{bench_fail:$fail}}')
curl -fsS -H "Authorization: token $FORGEJO_TOKEN" \
  -H 'Content-Type: application/json' -d "$body" "$FA/workflows/bench.yml/dispatches"
curl -fsS -H "Authorization: token $FORGEJO_TOKEN" "$FA/runs/$RUN_ID"
curl -fsS -H "Authorization: token $FORGEJO_TOKEN" "$FA/runs/$RUN_ID/jobs"
curl -fsS -H "Authorization: token $FORGEJO_TOKEN" \
  "$FA/jobs/$JOB_ID/logs?step=$STEP_NUMBER&format=text"
```

Read `.status` and check `.commit_sha`. For agent C find the job ID and the failed named `test` step's `.number` in the jobs array, then fetch that step's plain-text log until it contains the marker. Smoke-test the step filter and terminal states on the pinned server before timing; do not use a UI scrape or the next item in a shared run list.

### KiCI independent mode only

Pin the orchestrator, SDK/compiler and agent releases/images together. Follow the [independent deployment](https://docs.kici.dev/operator/orchestrator/getting-started/#independent-mode) with local PostgreSQL and `KICI_MODE=independent` (the container uses `node packages/orchestrator/dist/standalone.js`). Register local Docker-capable agents with `kici-admin agent register`, set `KICI_ORCHESTRATOR_URL` to the local orchestrator's `/ws` WebSocket URL and `KICI_AGENT_TOKEN` to the registration token, and supply the pinned `KICI_RUNTIME_IMAGE` as required by the [agent configuration](https://docs.kici.dev/operator/agent/configuration/). Allocate 64 total eligible slots with the matched host budget. Do not configure Platform tokens, relay, dashboard, or **KiCI hosted MCP**. Block hosted egress and verify trigger, execution and result retrieval still work.

Configure a [universal-git Forgejo source](https://docs.kici.dev/user/providers/universal-git/) with `kici-admin source add generic --preset forgejo`, HMAC verification, the local clone URL template and a fixture-scoped clone credential. Route directly to `/webhook/$KICI_ORG/generic/$KICI_SOURCE`; verify the source's signature header (the default is `X-Signature-256`). Commit each workflow and its compiled `.kici/kici.lock.json` (`kici compile`) using the pinned SDK; deliver an untimed real push webhook to seed registration. Use one push-triggered container job with the named steps above, including `checkout: false` for A. For agent C use a separate lane repo with `BENCH_FAIL=1` in its job environment; use the corresponding failing-C lane for the other arms too. Do not time `kici run --local` or `kici run remote`: neither measures the normal local Git webhook/checkout path.

**Image/builder parity gate:** Check the pinned release against the [container job requirements](https://docs.kici.dev/user/container-jobs/); glibc-only releases reject the stock Alpine images. For those releases leave stock-image KiCI cells pending and run an additional matched glibc profile on **all** arms: pin one `debian:bookworm-slim` digest for A, the matching Go patch in `golang:1.25-bookworm` for B/C, and a pinned glibc tools image containing the same D client version for the selected builder. Do not change D's Dockerfile or base image. For D, if the KiCI job cannot use the stock trusted socket, use a supported dedicated private builder endpoint with identical authentication and commands (apart from endpoint configuration) in every arm of the matched profile. If that is not possible, leave D pending; do not use another builder or weaken sandbox policy to fill the cell. Disclose KiCI workflow-source fetch/SDK setup, clone behavior and any adapter differences; setup performed by the runner counts in the timing.

For each lane save a genuine local Forgejo push delivery for its pinned branch and commit, preserving `ref`, `after`, and repository/provider fields. Before each submit, give the synthetic benchmark event a new `X-Forgejo-Delivery` UUID and add it to the body as `bench_sample_id` (also available to tag the D output); recompute the configured HMAC over the exact transmitted bytes. Verify the signed delivery creates **one** new registered workflow run at the expected commit. Keep the real webhook and all other trigger producers quiet during measurement. Record a source rate limit above the planned harness burst rate for the matched profile; preserve the production limits for the trigger check. Use the previous run ID for that lane as a watermark (snapshot before the batch); include discovery of the new ID in the timed loop.

```bash
# KICI_PUSH_BODY is the saved lane payload with the unique nonce already added.
# KICI_WEBHOOK_SIGNATURE is sha256=<hex HMAC of those exact bytes>.
curl -fsS -H 'Content-Type: application/json' -H 'X-Gitea-Event: push' \
  -H "X-Forgejo-Delivery: $DELIVERY_ID" -H "X-Signature-256: $KICI_WEBHOOK_SIGNATURE" \
  --data-binary "@$KICI_PUSH_BODY" "$KICI_ADMIN_URL/webhook/$KICI_ORG/generic/$KICI_SOURCE"
curl -fsS -H "Authorization: Bearer $KICI_ADMIN_TOKEN" --get \
  --data-urlencode "repo=$LANE_REPO" --data-urlencode 'workflowName=bench' \
  --data-urlencode 'limit=2' "$KICI_ADMIN_URL/api/v1/admin/runs"
curl -fsS -H "Authorization: Bearer $KICI_ADMIN_TOKEN" \
  "$KICI_ADMIN_URL/api/v1/admin/runs/$RUN_ID/structured"
curl -fsS -H "Authorization: Bearer $KICI_ADMIN_TOKEN" \
  "$KICI_ADMIN_URL/api/v1/admin/runs/$RUN_ID/jobs/$JOB_ID/steps/$STEP_INDEX/logs?limit=500"
```

In `.runs[]` take the sole new `.runId` newer than the lane's previous observation (IDs are opaque, so compare list order, not UUID values). Validate `.sha` via the structured result. Use `.status` (`success`, `failed`, `cancelled` are terminal); for agent C use the failed `test` step (`.stepName.value`, `.exitCode`, `.stepIndex`) and `.jobId` from the [structured result](https://docs.kici.dev/operator/orchestrator/agent-run-result-api/). Follow `nextCursor` for log pages and inspect `.lines[].value` as untrusted text. Use a scoped `run.read` token for reads, not the bootstrap token. Direct HTTP/CLI capability is the comparison; hosted MCP is excluded, not a fallback for gaps.

## Target-host results

Each latency cell is p50/p95/p99 in milliseconds; throughput cells additionally report successful completions/minute at the given concurrency. Enter one table per session and profile when measured. On Mac Studio fill separate copies for `mac-native` and `linux-on-mac`; never pool the tracks. No target-host data has been collected.

### AMD EPYC 7742 — 2 × 64 cores, 512 GB RAM (`linux-epyc`)

| Workload / metric                                       | Cheetah (Phases 1–6)         | Forgejo Actions              | KiCI independent mode        |
| ------------------------------------------------------- | ---------------------------- | ---------------------------- | ---------------------------- |
| A serial, cold                                          | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| A serial, warm                                          | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| B serial, cold                                          | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| B serial, warm                                          | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| C serial, cold                                          | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| C serial, warm                                          | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| D serial, cold                                          | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| D serial, warm                                          | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| A–D throughput, 1 concurrent (one result per pipeline)  | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| A–D throughput, 8 concurrent (one result per pipeline)  | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| A–D throughput, 32 concurrent (one result per pipeline) | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| A–D throughput, 64 concurrent (one result per pipeline) | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| Agent C, submit → readable result                       | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| Agent C, terminal observed → readable result            | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |

### Mac Studio — Apple Silicon (`mac-native` or `linux-on-mac`; record which)

| Workload / metric                                       | Cheetah (Phases 1–6)         | Forgejo Actions              | KiCI independent mode        |
| ------------------------------------------------------- | ---------------------------- | ---------------------------- | ---------------------------- |
| A serial, cold                                          | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| A serial, warm                                          | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| B serial, cold                                          | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| B serial, warm                                          | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| C serial, cold                                          | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| C serial, warm                                          | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| D serial, cold                                          | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| D serial, warm                                          | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| A–D throughput, 1 concurrent (one result per pipeline)  | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| A–D throughput, 8 concurrent (one result per pipeline)  | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| A–D throughput, 32 concurrent (one result per pipeline) | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| A–D throughput, 64 concurrent (one result per pipeline) | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| Agent C, submit → readable result                       | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |
| Agent C, terminal observed → readable result            | PENDING (run on target host) | PENDING (run on target host) | PENDING (run on target host) |

## Licence, architecture and operational trade-offs

| Dimension                        | Cheetah (Phases 1–6)                                                                                                                            | Forgejo Actions                                                                                                                                                                                | KiCI independent mode                                                                                                                                                                                                                                                                               |
| -------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Licence/boundary                 | Apache-2.0 baseline; no new root Go dependencies.                                                                                               | GPL-3.0-or-later; **separate comparison service only**. Use its network API. Never import, vendor, embed, or link Forgejo Actions into Cheetah binaries.                                       | [Per-component licences](https://github.com/kici-dev/kici-public/blob/main/LICENSES.md): Apache-2.0 SDK/developer CLI; AGPL-3.0-only orchestrator, engine, agent and admin CLI. Separate local processes, review obligations for the pinned packages. Strictly independent; no hosted MCP adoption. |
| Architecture/operations          | Local forge integration, Cheetah server/queue + agents; keep existing DB, policy and operational playbooks.                                     | Forge-integrated scheduler + external Actions runner; account for Git forge coupling, Actions permissions and runner upgrades.                                                                 | Local webhook ingress, orchestrator/PostgreSQL + agents; operate credentials, compiled workflow registrations, pools and log storage without the hosted control plane.                                                                                                                              |
| Agent API / MCP ergonomics       | REST run/step/log IDs and P0.3 baseline; measure polling, response sizes and log decoding. A separate MCP adapter is not required by this test. | Dispatch/run/job/log REST; correlate by ID and check step metadata, log readiness and scopes. No MCP assumed.                                                                                  | Structured results and scoped logs API/local `kici-admin`; assess run discovery, paging, provenance tags and token scope. Hosted MCP is out of scope, including for results retrieval.                                                                                                              |
| Cache / warm pool / Microsandbox | Match Phase 4 builder choices, Phase 5 Docker/Microsandbox isolation and Phase 6 cache/pool decisions where deployed.                           | Verify image/cache parity and cold reset; do not equate Actions cache or a persistent runner with snapshot restore or Microsandbox isolation.                                                  | Verify source/module/image/builder cache state, agent reuse and isolation; container pools or Firecracker are not proof of Phase 5 Microsandbox or Phase 6 warm-pool parity.                                                                                                                        |
| Migration cost                   | Estimate the smallest local fix, including rollout, maintenance and rollback.                                                                   | Comparison cost only here. Estimate workflow translations, forge/repo coupling, secrets, runner/permissions, logs and rollback for a decision on the architecture, not permission to adopt it. | Estimate SDK workflow rewrites, webhook/registration changes, secret and policy migration, agent integration, operator access and rollback without hosted services.                                                                                                                                 |

## Go / no-go

Predeclare the production-required tracks and cells, and use these limits before collecting comparison data. The limits below are **decision thresholds, not measurements**.

| Trigger metric                        | Threshold X (breach required in both sessions on the same production track/cell)                                                                   |
| ------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| Serial A/B/C/D client p95             | Warm above 1/5/10/120 s, respectively; cold above 5/30/60/300 s, respectively.                                                                     |
| Warm throughput, A/B/C/D at 1/8/32/64 | For any required level `c`, below `60 × c / T` completions/min, with batch budget `T` = 5/15/30/240 s respectively, or per-pipeline p95 above `T`. |
| Warm agent C p95                      | Submit → readable result above 12 s, or terminal observed → readable result above 1 s.                                                             |

**No-go unless all gates pass.** Confirm a reproducible breach in the deployed Cheetah configuration (with applicable Phase 1–6 improvements), and use traces to rule out a saturated load generator, fixture forge/registry, or a configuration error. The candidate must meet the breached threshold and improve the offending metric by at least 25% (latency down or throughput up) in **both** matched sessions. Across all other required A–D, concurrency and agent cells, require correct outcomes, no more than 10% p95 or p99 latency regression or throughput loss, and no loss of required security, isolation, durability or result visibility. For latency also check p99 in the improved cell against that 10% ceiling. No decision on mismatched or missing cells; a supplemental profile is evidence only if the intended deployment uses it and Cheetah still breaches there.

Finally document the cheapest Cheetah remediation and candidate migration in person-days and operational cost over the same 12-month horizon (workflow, secrets/policy, cache, agent integration, dual-run, on-call and rollback). Stay on Cheetah if a local fix can close the breach for less effort than migration, or if the estimates overlap and a migration advantage is not established. A passing comparison authorizes only a separate decision review and a rollback-ready pilot for an eligible candidate, not automatic replacement. Forgejo Actions remains a separate comparison service only; KiCI hosted MCP remains excluded regardless of scores.

| Decision field                                                                           | Record                                                                                                                                             |
| ---------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| Status                                                                                   | No-go by default; no measured post-Phase-6 trigger recorded.                                                                                       |
| Owner, review date, production tracks and required cells                                 | PENDING (run on target host)                                                                                                                       |
| Breached cells, trace evidence, host manifest and raw artifact paths                     | PENDING (run on target host)                                                                                                                       |
| Candidate parity, reliability and gate outcomes                                          | PENDING (run on target host)                                                                                                                       |
| Cheetah remediation versus migration effort, operational costs and rejected alternatives | Record before any pilot decision.                                                                                                                  |
| Licence/operational sign-off, pilot scope and rollback                                   | Record before approval. Keep Cheetah configuration and runners available; roll back on a parity, security, reliability or performance-gate breach. |
