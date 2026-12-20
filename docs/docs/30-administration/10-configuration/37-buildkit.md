# Persistent BuildKit

A long-lived BuildKit builder reuses image layers and Dockerfile `RUN --mount=type=cache` directories across workflows and Cheetah agent restarts. A local writable OCI registry can store the built images and a copy of the layer cache. This is an opt-in deployment: Cheetah does not start or configure either service.

## Configure the agent host

Use the [BuildKit deployment example](https://github.com/wsoltysiak-byte/Cheetah/tree/main/contrib/deploy/buildkit) on a Linux host running a Docker backend. It includes Compose configuration for Apache-2.0 BuildKit and Distribution, persistent storage for both, and a Pipeline D workflow to verify cache hits. By default, workflow steps connect through a Unix socket on the same host; host registry clients use `127.0.0.1:5001`.

Give the dedicated agent the `buildkit=local` [label](./30-agent.md#agent_labels), restrict it to the intended repositories using [agent filters](./30-agent.md#agent-filters), and enable **Trusted Volumes** only for projects you trust. Access to the BuildKit socket allows a step to submit builds to a privileged daemon, even if the socket directory is mounted read-only. Keep the socket and writable registry away from untrusted jobs. If you enable TCP for BuildKit, require mTLS and restrict network access; do not expose the HTTP registry to other hosts without TLS and authentication.

## Use it in a workflow

Run `buildctl` in a build step and point `BUILDKIT_HOST` at `unix:///run/buildkit/buildkitd.sock`, with the host's `/var/lib/cheetah/buildkit-socket` mounted at `/run/buildkit`. Pass `--import-cache` and `--export-cache` with `type=registry` and the same cache reference on `local-registry:5000`, separate from the published image tag. These references are resolved by the builder, not the step container. Enable `--progress=plain` and look for `CACHED` on an unchanged build step in the second run.

The [registry mirror](./35-registry-mirror.md) caches upstream image pulls; it is not a destination for image or cache pushes. The [agent build cache mounts](./36-build-cache.md) serve tools that run directly in workflow steps. Dockerfile cache mounts live on the BuildKit builder and are not included in registry cache exports. To run the same pipeline functions locally and in CI, see the [persistent Dagger engine](./38-dagger.md).
