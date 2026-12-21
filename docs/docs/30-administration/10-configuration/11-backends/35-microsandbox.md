---
toc_max_heading_level: 2
---

# Microsandbox

The Microsandbox backend runs the steps of each workflow inside a fresh microVM. It is opt-in: start a dedicated agent with `CHEETAH_BACKEND=microsandbox` (or `--backend-engine microsandbox`).

## Prerequisites

- On Linux amd64 or arm64, enable KVM and grant the agent user read/write access to `/dev/kvm`. The pinned Linux runtime requires glibc 2.28 or newer.
- On Apple Silicon, run the agent and runtime natively on macOS with Hypervisor.framework. The Linux Compose service is not the native macOS setup.
- Install and verify the [Microsandbox CLI v0.8.7](https://github.com/superradcompany/microsandbox/releases/tag/v0.8.7) and its runtime files for the agent platform. Ensure `msb` is on `PATH` or set its absolute path below. The backend invokes the local CLI, not a remote server.

See the [Microsandbox spike report](https://github.com/wsoltysiak-byte/Cheetah/blob/main/bench/results/phase5-microsandbox-spike.md) for runtime details and hardware verification status.

## Isolation and workflow compatibility

- **One VM per workflow:** the agent boots an operator-selected OCI image or a clean, credential-free disk snapshot. Steps share the same guest and private workspace; the VM, not an individual step, is the isolation boundary. The backend does not snapshot live workflows.
- **No Docker socket or arbitrary host mounts:** only the workflow workspace is mounted into the VM. Host devices, privileged steps, published ports, and custom network modes are not supported.
- **No guest egress by default:** `none` disables guest networking. Use `allowlist` to permit only required destinations (for example, a forge endpoint); select `public` only when its broader access is appropriate. Host-side image pulls are separate from guest egress.
- **Per-step secrets:** eligible secrets are injected only into the consuming exec through its stdin, not through host command-line arguments or workspace files. The transient launcher buffer is scrubbed after use. A step that receives a secret can still copy it; do not grant untrusted workflows secrets or assume steps in one VM are isolated from one another.
- **Idempotent teardown:** cleanup stops and removes the VM and then removes the workspace. The backend also attempts cleanup after failed setup, cancellation, or timeout; an already-removed VM is not an error.

A step's `image` does not switch the guest filesystem. Bake the tools and any guest entrypoints that your steps need into the workflow image. In particular, the default clone step requires `plugin-git` in the guest and network access to the forge. Use `skip_clone: true` for a self-contained, offline workflow.

## Backend configuration

Each setting supports both the `CHEETAH_` name and the `WOODPECKER_` alias shown below. Lists can be supplied as comma-separated values.

| Environment variables                                                                            | Default                    | Description                                                                                                   |
| ------------------------------------------------------------------------------------------------ | -------------------------- | ------------------------------------------------------------------------------------------------------------- |
| `CHEETAH_BACKEND_MICROSANDBOX_BINARY` / `WOODPECKER_BACKEND_MICROSANDBOX_BINARY`                 | `msb`                      | Name or path of the local CLI.                                                                                |
| `CHEETAH_BACKEND_MICROSANDBOX_SERVER_URL` / `WOODPECKER_BACKEND_MICROSANDBOX_SERVER_URL`         | Empty                      | Must remain empty for the local runtime.                                                                      |
| `CHEETAH_BACKEND_MICROSANDBOX_IMAGE` / `WOODPECKER_BACKEND_MICROSANDBOX_IMAGE`                   | `alpine:3.21`              | Guest OCI image. Use a vetted image with the required tools, preferably pinned by digest.                     |
| `CHEETAH_BACKEND_MICROSANDBOX_ALLOWED_IMAGES` / `WOODPECKER_BACKEND_MICROSANDBOX_ALLOWED_IMAGES` | Empty                      | Allowed image names or repository prefixes for the VM and declared step images. Empty means no allowlist.     |
| `CHEETAH_BACKEND_MICROSANDBOX_PULL_POLICY` / `WOODPECKER_BACKEND_MICROSANDBOX_PULL_POLICY`       | `if-missing`               | Image pull policy: `if-missing`, `always`, or `never`.                                                        |
| `CHEETAH_BACKEND_MICROSANDBOX_CPUS` / `WOODPECKER_BACKEND_MICROSANDBOX_CPUS`                     | `2`                        | Virtual CPUs per VM.                                                                                          |
| `CHEETAH_BACKEND_MICROSANDBOX_MEMORY_MB` / `WOODPECKER_BACKEND_MICROSANDBOX_MEMORY_MB`           | `2048`                     | Memory in MB per VM (minimum `128`).                                                                          |
| `CHEETAH_BACKEND_MICROSANDBOX_EGRESS_POLICY` / `WOODPECKER_BACKEND_MICROSANDBOX_EGRESS_POLICY`   | `none`                     | Guest egress policy: `none`, `allowlist`, or `public`.                                                        |
| `CHEETAH_BACKEND_MICROSANDBOX_EGRESS_ALLOW` / `WOODPECKER_BACKEND_MICROSANDBOX_EGRESS_ALLOW`     | Empty                      | For `allowlist`, specify at least one DNS name, optionally with a TCP port (such as `forge.example.com:443`). |
| `CHEETAH_BACKEND_MICROSANDBOX_WORKSPACE_DIR` / `WOODPECKER_BACKEND_MICROSANDBOX_WORKSPACE_DIR`   | System temporary directory | Parent directory for private workflow workspaces.                                                             |
| `CHEETAH_BACKEND_MICROSANDBOX_SNAPSHOT` / `WOODPECKER_BACKEND_MICROSANDBOX_SNAPSHOT`             | Empty                      | Operator-vetted, credential-free disk snapshot to cold-boot instead of pulling an image.                      |

## Route workflows by trust

Set `CHEETAH_TRUST_ROUTING=true` **on the server** to assign an agent label when a workflow enters the queue. A workflow is untrusted if it is from a fork, if any of the repository's Security, Volumes, or Network trust settings is off, or if the repository is listed in `CHEETAH_TRUST_ROUTING_SANDBOX_REPOS`. Otherwise it is trusted.

| Server environment variables                                                         | Default        | Description                                                                                                 |
| ------------------------------------------------------------------------------------ | -------------- | ----------------------------------------------------------------------------------------------------------- |
| `CHEETAH_TRUST_ROUTING` / `WOODPECKER_TRUST_ROUTING`                                 | `false`        | Enable server-side routing for newly queued workflows.                                                      |
| `CHEETAH_TRUST_ROUTING_LABEL_KEY` / `WOODPECKER_TRUST_ROUTING_LABEL_KEY`             | `backend`      | Agent label to enforce. Use a non-reserved key.                                                             |
| `CHEETAH_TRUST_ROUTING_TRUSTED_VALUE` / `WOODPECKER_TRUST_ROUTING_TRUSTED_VALUE`     | `docker`       | Label value for trusted workflows.                                                                          |
| `CHEETAH_TRUST_ROUTING_UNTRUSTED_VALUE` / `WOODPECKER_TRUST_ROUTING_UNTRUSTED_VALUE` | `microsandbox` | Label value for untrusted workflows.                                                                        |
| `CHEETAH_TRUST_ROUTING_SANDBOX_REPOS` / `WOODPECKER_TRUST_ROUTING_SANDBOX_REPOS`     | Empty          | Comma-separated `owner/repo` names to always sandbox, matched case-insensitively after trimming whitespace. |

The server always overwrites the routing label from workflow YAML or workflow defaults when routing is enabled. For example, adding `labels: {backend: docker}` to a fork pull request cannot send it to Docker. Other workflow labels still apply. Routing off leaves existing label behavior unchanged; enabling routing does not relabel already-queued tasks.

Run two agent processes: a Docker agent with `CHEETAH_BACKEND=docker` and `CHEETAH_AGENT_LABELS=backend=docker`, and a Microsandbox agent with `CHEETAH_BACKEND=microsandbox` and `CHEETAH_AGENT_LABELS=backend=microsandbox`. If you customize the server key or values, configure the same labels on the corresponding agents. Use distinct, non-empty, exact label values; do not advertise wildcard agents on the routing label. If no matching agent is available, workflows wait rather than fall back to another backend. Control who can register agents and which routing labels they advertise.

See the [dual-agent deployment example](https://github.com/wsoltysiak-byte/Cheetah/tree/main/contrib/deploy/microsandbox) for a Linux Compose setup, native Apple Silicon instructions, and a routing smoke test.
