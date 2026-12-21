# Phase 5 — Microsandbox spike and decision record (P5.1)

**Status: PENDING — no target-host runs.** Conditional GO for an opt-in implementation, not for production. CLI and feature findings below are from the [v0.8.7 release](https://github.com/superradcompany/microsandbox/releases/tag/v0.8.7) and its pinned source, not a hardware smoke test.

## License and supply chain

- [`zerocore-ai/microsandbox`](https://github.com/zerocore-ai/microsandbox) now resolves to `superradcompany/microsandbox`. Its [Apache-2.0 license](https://github.com/superradcompany/microsandbox/blob/v0.8.7/LICENSE) is compatible with Cheetah's Apache-2.0 license. Preserve Cheetah's LICENSE and NOTICE.
- [libkrun](https://github.com/libkrun/libkrun/blob/main/LICENSE) is Apache-2.0. The [pinned libkrunfw fork](https://github.com/superradcompany/libkrunfw/blob/f0493b6f1873ed6031bc0bb87568db0095a6d3b6/README.md#license) is **LGPL-2.1-only** for the library code; its bundled Linux kernel and kernel patches are **GPL-2.0-only**. Keep `msb` and its runtime libraries externally installed and separately updated: no bundling in Cheetah releases, no linking into Cheetah Go binaries. If a deployment redistributes the runtime, review its notices and corresponding-source obligations separately.
- Pin and verify the host-specific release artifacts before deployment; record hashes, runtime/kernel versions and vetted OCI image digests. Do not download the runtime on the job path or grant workflow code access to its installation or cache. The CLI route adds **zero Go dependencies** (`go.mod` and `go.sum` unchanged).

## Integration route

| Route                                                                                                                   | Decision                                                                                                                                                                                                                         |
| ----------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Official [Go SDK](https://github.com/superradcompany/microsandbox/blob/v0.8.7/sdk/go/README.md)                         | Typed lifecycle and streaming, but the local SDK requires CGO, a C toolchain and native FFI, and still needs the external runtime. This complicates Cheetah's static cross-compiled agent.                                       |
| [JSON-RPC server](https://github.com/superradcompany/microsandbox/blob/v0.2.4/microsandbox-server/lib/route.rs)         | Legacy/secondary server mode (`/api/v1/rpc` in v0.2.4), not the pinned local CLI contract. Adds daemon startup, authentication, upgrades and cleanup of sessions that outlive a client.                                          |
| [`msb` CLI](https://github.com/superradcompany/microsandbox/blob/v0.8.7/docs/cli/sandbox-commands.mdx) via Go `os/exec` | **Choose.** No new Go modules or CGO. Use direct argv, not a host shell, and `exec.CommandContext` for client process lifetime and cancellation. Treat the versioned CLI, exit codes and stream behavior as an adapter contract. |

Define an internal, transport-neutral `Runtime` with `Create(ctx, spec)`, `Exec(ctx, vm, spec)` (returns a step handle with streams, wait/exit and cancellation), `Stop(ctx, vm)` and `Remove(ctx, vm)`. An SDK or JSON-RPC adapter can replace the CLI without changing backend policy. Map [`types.Backend`](../../pipeline/backend/types/backend.go) as follows:

- `SetupWorkflow` creates and checks readiness (`msb create`, then `msb ping`); key all state by `taskUUID`. `StartStep` launches `msb exec --stream` without a PTY, with `-w` and step-local, non-secret `-e` values. `TailStep` streams that exec's stdout/stderr, `WaitStep` returns its exit status, and `DestroyStep` terminates and reaps that step's guest process tree without killing siblings. `msb logs` is for VM diagnostics, not an interleaved source for per-step logs.
- Killing an `msb` subprocess is **not** proof that guest work stopped. Verify guest cancellation and exit-code propagation, and fail the workflow and tear down its VM if the runtime cannot confirm step cleanup. `DestroyWorkflow` runs bounded `msb stop` and `msb rm` (forced removal if necessary) under a fresh cleanup context, even after partial setup, cancel or timeout. Already-absent state is success; other errors are visible and reconciled by workflow ID. Release the host workspace only after the guest is gone.

## Workflow decision and security invariants

**One fresh microVM per workflow.** A separate VM per step would provide a stronger step boundary and accommodate arbitrary OCI images, but would repeat boot and mount setup, and require extra work to preserve shared state and service connectivity. One VM matches the shared-workspace model, amortizes boot and supports independent execs for parallel DAG steps. The VM is the trust boundary, not an exec or a step.

- Use one operator-vetted, digest-pinned workflow base image (or a clean, version-matched snapshot of one) and a private `-v host:guest` workspace. Never reuse a used VM or snapshot a workflow after user code or credentials enter it. An operator-owned image policy maps supported step images to toolchains/entrypoints baked into the base, including an audited clone adapter for the clone step. `msb exec` does **not** switch OCI root filesystems. Reject unmapped images or unsupported image/plugin/service semantics before execution; never silently run on Docker. Pipeline B must still clone the pinned fixture and run its original build/test command.
- No host Docker socket, host IPC passthrough, arbitrary host paths or job-selected egress overrides. Egress is host-controlled: default `none` (`--no-net`, deny-all without extra rules); optional `allowlist` (explicit host/port rules with default deny) or `public` (`--net public`). Allow only the required forge endpoint for B; host-side OCI pulls are separate from guest egress.
- Inject eligible secrets **only** into the consuming exec's environment using an audited guest launcher that reads a framed payload over the exec stdin stream and then execs the command. Do not put secret values in CLI argv (`-e` is for non-secrets), sandbox config, files, command traces, logs or snapshots. Scrub transient buffers and reap descendants; redact captured output and verify runtime-side persistence behavior. A command given a secret can copy it, and same-guest steps are not isolated from each other. Do not send repo secrets to untrusted workflows or mix trust levels within a VM; use an approved secretless checkout for the initial untrusted pilot.

## Platform and feature matrix

| Feature                     | Pinned runtime support / rollout check                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| --------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Linux x86_64 (EPYC) / arm64 | Native KVM; agent user needs read/write access to `/dev/kvm`. v0.8.7 Linux binaries require glibc ≥ 2.28.                                                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| macOS arm64 (Mac Studio)    | Native Hypervisor.framework on Apple Silicon. Run the Cheetah agent natively; a Linux guest on Mac is a different track.                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| OCI images                  | Standard OCI registries; shared cached read-only image layers and a private copy-on-write layer per VM. `--pull if-missing` (default), `always`, or `never`. Verify native-arch resolution, cache reuse and digest enforcement.                                                                                                                                                                                                                                                                                                                                                      |
| Volumes and sizing          | `-v host:guest`, `--cpus`, `--memory` at create; confirm mount read/write behavior and resource limits on both tracks.                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| Networking                  | The pinned CLI uses `--no-net` and `--net-rule`, not `--net-allow`. Express a host/port allowlist with `--net-default-egress deny --net-rule 'allow@forge.example:tcp:443,allow@dns'`; strict HTTPS hostname rules require inspectable authority (see the [networking docs](https://github.com/superradcompany/microsandbox/blob/v0.8.7/docs/networking/overview.mdx)). Upstream's default public profile blocks private, host, loopback, link-local and metadata destinations. Verify the same denials under each permitted Cheetah policy; never publish ports for untrusted jobs. |

## Reproduction

Run each track separately on a dedicated native host, as the benchmark/agent user. Use Bash, Python 3, `curl` and `shasum`. Record host/OS, CPU, filesystem, runtime versions, registry/mirror and image digests. Keep raw stdout/stderr and artifacts; do not clear production caches. For the VM smoke pass, export `P5_SAMPLES=1` before running the block below; unset it and run the block again for collection in a new directory.

### VM microbenchmarks (either host)

The cold start includes registry fetch and layer materialization from an empty microsandbox image store; it does not flush OS or registry-side caches. The warm start is a **fresh VM** with a cached image and `--pull never`. Both time `create` through a successful `ping`. Exec times a no-op on the warm VM; teardown times a successful `stop` plus `rm`. Full snapshot resume uses a separately prepared, secret-free template (capture excluded), not a cached-image boot. The CSV records milliseconds; summarize each metric as nearest-rank p50/p95/p99 from 100 successful samples. A failed command invalidates the batch; retain the evidence and diagnose it before repeating.

```bash
set -euo pipefail
case "$(uname -s)/$(uname -m)" in
  Linux/x86_64)
    TRACK=linux-epyc
    test -c /dev/kvm && test -r /dev/kvm && test -w /dev/kvm || exit 1
    ;;
  Darwin/arm64)
    TRACK=mac-native
    test "$(sysctl -n kern.hv_support)" = 1 || exit 1
    ;;
  *) echo 'Use native Linux/KVM or Apple Silicon' >&2; exit 1 ;;
esac
umask 077
P5_ROOT=$(mktemp -d "${TMPDIR:-/tmp}/cheetah-p5.XXXXXX")
export P5_ROOT TRACK
mkdir "$P5_ROOT/install-home"
curl -fLSs https://github.com/superradcompany/microsandbox/releases/download/v0.8.7/install.sh \
  -o "$P5_ROOT/install.sh"
(cd "$P5_ROOT" && printf '%s  install.sh\n' \
  9816da4b7c3d7ac04bccbeb23f12ae908621d2a4e9d15b8c6ab665b9f9f81b71 | shasum -a 256 -c -)
# The pinned installer verifies the runtime archive against release checksums.
HOME="$P5_ROOT/install-home" MSB_HOME="$P5_ROOT/runtime" sh "$P5_ROOT/install.sh" --version v0.8.7
MSB_HOME="$P5_ROOT/runtime" "$P5_ROOT/runtime/bin/msb" --version

python3 -u - <<'PY' | tee "$P5_ROOT/$TRACK-vm.csv"
import os, shutil, subprocess, sys, tempfile, time
from contextlib import contextmanager
from pathlib import Path

root = Path(os.environ['P5_ROOT']).resolve()
image = 'docker.io/library/alpine@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2'
limits = ('--no-net', '--cpus', '2', '--memory', '1G')

def msb(home, *args, timeout=180):
    subprocess.run([home / 'bin' / 'msb', *args], check=True, timeout=timeout,
                   stdin=subprocess.DEVNULL, stdout=sys.stderr,
                   env={**os.environ, 'HOME': str(root / 'install-home'), 'MSB_HOME': str(home)})

def timed(sample, metric, fn):
    start = time.monotonic_ns()
    fn()
    print(f'{sample},{metric},{(time.monotonic_ns() - start) / 1e6:.3f}')

def boot(home, name, *flags):
    msb(home, 'create', '--name', name, *flags)
    msb(home, 'ping', name)

def teardown(home, name):
    msb(home, 'stop', '-t', '30', name, timeout=45)
    msb(home, 'rm', name, timeout=45)

@contextmanager
def sandbox(home, name):
    try:
        yield
    except BaseException:
        try:
            msb(home, 'rm', '--force', name, timeout=45)
        except (subprocess.SubprocessError, OSError) as err:
            print(f'Check {home} for leftover VM {name}: {err}', file=sys.stderr)
        raise

snapshot_home = root / 'runtime'
with sandbox(snapshot_home, 'template'):
    boot(snapshot_home, 'template', *limits, image)
    msb(snapshot_home, 'snap', 'create', 'clean', '--sandbox', 'template', '--name', 'ready', '--full')
    teardown(snapshot_home, 'template')
print('sample,metric,ms')
for i in range(1, int(os.environ.get('P5_SAMPLES', '100')) + 1):
    home = Path(tempfile.mkdtemp(prefix='sample-', dir=root))
    for part in ('bin', 'lib'):
        (home / part).symlink_to(snapshot_home / part, target_is_directory=True)
    workspace = home / 'work'
    workspace.mkdir()
    mount = ('-v', f'{workspace}:/work')
    with sandbox(home, 'cold'):
        timed(i, 'cold_boot', lambda: boot(home, 'cold', *limits, *mount, '--pull', 'if-missing', image))
        teardown(home, 'cold')
    with sandbox(home, 'warm'):
        timed(i, 'warm_boot', lambda: boot(home, 'warm', *limits, *mount, '--pull', 'never', image))
        timed(i, 'exec', lambda: msb(home, 'exec', 'warm', '--stream', '--no-stdin',
                                    '-w', '/work', '--', '/bin/true'))
        timed(i, 'teardown', lambda: teardown(home, 'warm'))
    shutil.rmtree(home)
    with sandbox(snapshot_home, 'restored'):
        timed(i, 'snapshot_resume', lambda: boot(snapshot_home, 'restored', '--no-net',
                                                '--from-snapshot', 'clean', '--checkpoint', 'ready'))
        teardown(snapshot_home, 'restored')
PY
```

### Pipelines A and B end to end (after P5.2)

On each track, activate two repos pointing at the same pinned Phase 0 fixture revision/ref, one for [A](../pipelines/a.yaml) and one for [B](../pipelines/b.yaml). Keep the same repos, Cheetah revision, forge placement, CPU/memory envelope, registry configuration, client and poll interval across arms. Record each arm's actual image digests, the clone implementation and the Docker daemon version/topology (on Mac, a Linux container runtime; count its VM overhead). A uses default-deny egress; B permits only the fixture forge and required DNS. Match effective egress in the Docker control. Use only one eligible agent at a time on the dedicated server and confirm both runs actually reach it. Prime both arms with one untimed A/B run; this is a warm-cache comparison, not a cold pipeline claim.

From the checkout root, set `CHEETAH_SERVER` (agent gRPC address), `CHEETAH_AGENT_SECRET_FILE` (shared-token file), `CHEETAH_BENCH_SERVER` (HTTP URL), `CHEETAH_BENCH_TOKEN` (push-capable PAT, supplied outside shell history), `REPO_A`, `REPO_B` (numeric IDs), and `FIXTURE_REF` (pinned branch). Export the `CHEETAH_*` variables. Use the same `P5_ROOT` and `TRACK` as above. Build once; run the remaining commands first with `ARM=docker`, then with `ARM=microsandbox`. Start the agent command in a separate terminal, with the same configuration, after stopping the previous arm's agent. In the microsandbox arm, explicitly opt in and configure the pinned binary, vetted base image/mapping, VM sizing and policies with the shipped P5.2 flags; those flags and the backend do not exist in P5.1. Do not substitute the default local benchmark mode.

The benchmark build needs a C compiler and the embedded `web/dist` files (see the [harness README](../README.md#local-mode-default)).

```bash
set -eu
CGO_ENABLED=0 go build -o "$P5_ROOT/cheetah-agent" ./cmd/agent
CGO_ENABLED=1 go build -o "$P5_ROOT/cheetah-bench" ./bench/cmd/cheetah-bench

# Agent terminal, once per arm (P5.2 configuration as described above):
ARM=docker # set to microsandbox for its arm
MSB_HOME="$P5_ROOT/runtime" CHEETAH_MAX_WORKFLOWS=1 \
  "$P5_ROOT/cheetah-agent" --backend-engine "$ARM" >"$P5_ROOT/$TRACK-$ARM-agent.log" 2>&1

# Client terminal, set ARM to the running arm and wait for the agent to register first:
set -eu
: "${CHEETAH_BENCH_SERVER:?set the external HTTP URL}" "${CHEETAH_BENCH_TOKEN:?set a PAT}"
for N in 1 100; do
  "$P5_ROOT/cheetah-bench" -pipelines a,b -repo-a "$REPO_A" -repo-b "$REPO_B" \
    -branch "$FIXTURE_REF" -commit "$(git rev-parse HEAD)" -runs "$N" \
    -concurrency= -agent-runs 0 -webhook-runs 0 -poll 20ms -timeout 1h \
    -out "$P5_ROOT" -name "phase5-$TRACK-$ARM-$N"
done
```

Use the `sequential` rows in the `-100.csv`/`.json` reports. The clock runs from the REST trigger to the first terminal result observed by polling, including queue and clone time. Require 100 successful results per pipeline/arm, matching checkout and test output, and retain the benchmark artifacts and logs.

## Hardware results

Each cell is p50 / p95 / p99 in ms. Compare only within a track; do not fill hardware cells with upstream claims or measurements from a substitute host.

| Metric / arm                      | Linux EPYC (KVM)                               | Mac Studio (Apple Silicon)                     |
| --------------------------------- | ---------------------------------------------- | ---------------------------------------------- |
| Cold VM boot (uncached OCI image) | PENDING (run on target KVM/Apple Silicon host) | PENDING (run on target KVM/Apple Silicon host) |
| Warm VM boot (cached OCI image)   | PENDING (run on target KVM/Apple Silicon host) | PENDING (run on target KVM/Apple Silicon host) |
| Full snapshot resume              | PENDING (run on target KVM/Apple Silicon host) | PENDING (run on target KVM/Apple Silicon host) |
| Exec latency (running VM)         | PENDING (run on target KVM/Apple Silicon host) | PENDING (run on target KVM/Apple Silicon host) |
| Teardown (stop + remove)          | PENDING (run on target KVM/Apple Silicon host) | PENDING (run on target KVM/Apple Silicon host) |
| Pipeline A — Docker               | PENDING (run on target KVM/Apple Silicon host) | PENDING (run on target KVM/Apple Silicon host) |
| Pipeline A — Microsandbox         | PENDING (run on target KVM/Apple Silicon host) | PENDING (run on target KVM/Apple Silicon host) |
| Pipeline B — Docker               | PENDING (run on target KVM/Apple Silicon host) | PENDING (run on target KVM/Apple Silicon host) |
| Pipeline B — Microsandbox         | PENDING (run on target KVM/Apple Silicon host) | PENDING (run on target KVM/Apple Silicon host) |

## Go / no-go

- **Conditional GO for P5.2/P5.3.** Register Microsandbox behind explicit `--backend-engine microsandbox`, default-off and not selected by auto-detect. Use separate Docker and Microsandbox agent processes and operator-controlled trust labels for fork PRs or sandbox-only repos. Keep trusted jobs on Docker; queue or reject untrusted jobs if no eligible sandbox agent is available. New configuration uses `CHEETAH_*` with the existing `WOODPECKER_*` fallback convention.
- **NO-GO for production until both hardware tracks are measured** and meet predeclared p95/p99 and reliability limits. Require A/B output parity, routing that cannot be bypassed by workflow text, verified mount/egress boundaries and isolation, no secret persistence, and no orphaned VMs after completion, cancel or timeout. Roll back by disabling the sandbox pilot and holding untrusted jobs, not by sending them to Docker.
