# Persistent Dagger engine

A long-lived Dagger engine runs the same module functions locally and in Cheetah workflows. It keeps build results and tool caches between workflows and agent restarts. This is opt-in: Cheetah does not start or configure the engine. Use the Apache-2.0 engine, CLI and SDK without Dagger Cloud.

## Configure the agent host

Use the [Dagger deployment example](https://github.com/wsoltysiak-byte/Cheetah/tree/main/contrib/dagger) on a Linux host running a Docker backend. It pins the engine and CLI to `v0.20.3`, uses the matching Go SDK, and stores engine state on a named volume at `/var/lib/dagger`. Keep that volume across engine container replacements to retain the cache and avoid running overlayfs on the container's writable layer.

Give the dedicated agent the `dagger=local` [label](./30-agent.md#agent_labels), restrict it to the intended repositories with [agent filters](./30-agent.md#agent-filters), and enable **Trusted Volumes** only for projects you trust. The engine runs privileged. A read-only socket mount still allows steps to submit builds; do not share the socket or engine cache across trust boundaries. The example publishes no TCP port. The `tcp://` transport is plaintext and unauthenticated; never expose it outside loopback or a firewall-restricted, trusted private network.

Set `DO_NOT_TRACK=1` on the engine and clients. Do not configure Dagger Cloud credentials, endpoints, or runners.

## Use it in a workflow

Mount the host's `/var/lib/cheetah/dagger-socket` at `/run/dagger` in the step and set `_EXPERIMENTAL_DAGGER_RUNNER_HOST=unix:///run/dagger/buildkitd.sock`. This is an experimental Dagger setting; it is not a Cheetah agent option. The step only needs the CLI and socket, not privileged execution or the host Docker socket.

Run `dagger call check --source=.` from the sample module directory, both in CI and on a developer machine. The example's local wrapper can use that same socket if present or let the CLI provision its normal local engine. Compare the function result, then rerun the same commit after restarting the Cheetah agent to check for cache hits in the Dagger progress log.

The engine resolves registry endpoints from its own network. The [registry mirror](./35-registry-mirror.md) can serve upstream pulls but cannot accept pushes. [Agent build cache mounts](./36-build-cache.md) serve tools running directly in workflow steps; Dagger manages its own caches. Prefer [plain BuildKit](./37-buildkit.md) for simple Dockerfile builds that do not need shared pipeline functions or a separate privileged Dagger service.
