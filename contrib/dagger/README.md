# Persistent Dagger engine

A long-lived Dagger engine for trusted workflows on a Linux agent host. The engine keeps build results and tool caches between workflows, while the same module functions run locally before push. This is an opt-in deployment; Cheetah does not start or configure the engine.

This example uses the [Apache-2.0 Dagger engine, CLI and Go SDK](https://github.com/dagger/dagger/blob/v0.20.3/LICENSE), pinned together at `v0.20.3` by the image tag and the module's `engineVersion`. It does **not** use Dagger Cloud. Do not configure a Cloud token, endpoint, saved login, or Cloud runner. The engine and CI step set `DO_NOT_TRACK=1`; the local wrapper sets it and unsets inherited Cloud variables without printing their values. The CI step and wrapper also set `DAGGER_NO_UPDATE_CHECK=1` to skip the CLI's release check.

| File            | Purpose                                                             |
| --------------- | ------------------------------------------------------------------- |
| `compose.yaml`  | Privileged engine with shared Unix sockets and a named cache volume |
| `engine.json`   | Engine garbage collection policy                                    |
| `run-dagger.sh` | CLI wrapper for self-hosted use                                     |
| `example/`      | Standard-library Go app, Dagger module and Cheetah workflow         |

## Scope and trust

- Treat access to the engine socket as privileged host access. Give it only to trusted users and workflows; do not share the engine or its caches across trust boundaries. A read-only socket mount still allows requests to the engine.
- Restrict the agent to the intended repositories with [agent filters](../../docs/docs/30-administration/10-configuration/30-agent.md#agent-filters). A scheduling label alone is not an access control. Enable **Trusted Volumes** only for repositories whose workflow authors you trust.
- The engine needs privileges to execute containers. Keep the step itself unprivileged; it does not need the host's Docker socket.

## Start

On the Docker backend's Linux host, using a current Docker Engine and Compose:

```sh
cd contrib/dagger
sudo install -d -m 0700 /var/lib/cheetah/dagger-socket
docker compose up -d
docker compose logs dagger
```

The engine always serves its API on `/run/buildkit/buildkitd.sock` inside its container, so Compose mounts the host directory there and passes no extra listener flags. The engine writes `buildkitd.sock` in the mounted host directory; the CI container sees the socket at `/run/dagger/buildkitd.sock`. It must be able to traverse the host directory and access the socket; keep access restricted if the runtime remaps container UIDs. Mount the directory, not the socket file, so the client sees a replacement socket after an engine restart.

## Run the same checks locally and in Cheetah

With the [v0.20.3 CLI](https://github.com/dagger/dagger/releases/tag/v0.20.3) on `PATH` and a local container runtime available, run from this directory:

```sh
cd example
../run-dagger.sh call --progress=plain check --source=.
```

The wrapper runs `dagger call --progress=plain check --source=.`. If no runner is specified and `/run/dagger/buildkitd.sock` exists, it uses that socket; otherwise the CLI provisions its normal local engine. To use the Compose engine from the agent host, set `_EXPERIMENTAL_DAGGER_RUNNER_HOST=unix:///var/lib/cheetah/dagger-socket/buildkitd.sock` and run as a user allowed to access the socket. If you have saved Dagger Cloud credentials, use a separate `XDG_CONFIG_HOME` with no Dagger login.

1. Copy all of [`example/`](./example/), including `.cheetah.yml` and `.dagger/`, to the root of a trusted sample repository. On the Docker agent whose host runs the engine, add `dagger=local` to `CHEETAH_AGENT_LABELS` and enable **Trusted Volumes** for the sample project.
2. Run the workflow. It invokes the same `check` function against the mounted socket, and both runs should print `Go checks passed`. `check` runs `go vet`, `go test` and `go build` in the same Go container. Use `dagger call test --source=.` to run just the tests, or `dagger call build --source=. export --path=./hello` to export the Linux binary, with the same cloud-free client configuration.
3. Restart **only** the Cheetah agent and rerun the same commit. Check for cache hits in the Dagger progress log. The engine runs separately from the agent. The `dagger-cache` volume at `/var/lib/dagger` also survives `docker compose down` and `docker compose up -d`; `docker compose down -v` deletes it. Keep engine state on the named volume: overlayfs mounts are inefficient or unavailable when the state directory is itself on the container's overlay filesystem.

Dagger generates the Go module bindings and completes `.dagger/go.mod` when it loads the module; `../run-dagger.sh develop` is only needed if you also want those files on your development machine. Commit the resulting `.dagger/go.mod` and `.dagger/go.sum` to pin the module's dependencies; the generated bindings stay ignored. The sample app and Dagger module have separate `go.mod` files and are not part of Cheetah's Go module.

## Runner connections

`_EXPERIMENTAL_DAGGER_RUNNER_HOST` is a Dagger setting, not a Cheetah option. It is experimental and may change. The [v0.20.3 custom runner reference](https://github.com/dagger/dagger/blob/v0.20.3/docs/current_docs/reference/configuration/custom-runner.mdx#connection-interface) documents these endpoints:

| Scheme         | Example                                                  | Requirements                                                         |
| -------------- | -------------------------------------------------------- | -------------------------------------------------------------------- |
| `unix://`      | `unix:///run/dagger/buildkitd.sock`                      | Access to a local or mounted socket; the default for this workflow   |
| `tcp://`       | `tcp://127.0.0.1:1234`                                   | A TCP listener on the engine; none is published by this example      |
| `container://` | `container://dagger-engine`                              | Access to the local container runtime and a running engine container |
| `kube-pod://`  | `kube-pod://dagger-engine?namespace=ci&container=dagger` | `kubectl` access with permission to exec in the named pod            |

Dagger does not encrypt the `tcp://` connection or authenticate its clients. Queries, responses and credentials sent to the engine can travel in plaintext. Never expose this endpoint outside loopback or a firewall-restricted, trusted private network. If traffic must cross an untrusted network, v0.20.3 also accepts `tls://` endpoints; configure the engine's TCP listener with a server certificate and a client CA for mutual TLS. A workflow container's loopback is not the Docker host.

## Garbage collection and optional registries

The policies in `engine.json` reclaim old local sources and cache mounts first, then enforce the overall cache target. Tune the policy limits for the host disk; they are not a hard quota. Restart the engine after changing its configuration.

`engine.json` is strict JSON, so the optional settings are shown here rather than as comments in the file. To enable them, add the `registries` key alongside `gc` and keep only the entries you use:

```json
{
  "registries": {
    "local-registry:5000": { "http": true },
    "docker.io": { "mirrors": ["hub:5000"] },
    "hub:5000": { "http": true }
  }
}
```

`local-registry:5000` is the writable [BuildKit example registry](../deploy/buildkit/). `hub:5000` is the [P3.4 Docker Hub mirror](../deploy/registry-mirror/), for pulls only. Attach the Dagger service to the respective Compose network for each endpoint you enable. Addresses are resolved inside the engine container; the host's loopback addresses do not work there. Keep HTTP on dedicated trusted networks. Use HTTPS with a trusted CA and restrict access for shared endpoints.

## MCP (optional)

`dagger mcp` is hidden and experimental in v0.20.3 and supports stdio only. From the module directory, configure a local MCP client to launch `../run-dagger.sh --progress=plain mcp`. Dagger exposes module functions as MCP tools and instantiates the module without passing constructor arguments. A constructor with required, non-defaulted parameters needs defaults or a zero-argument wrapper module before it can be exposed this way. Only expose trusted modules and allow trusted clients to invoke them; tools can start builds on the engine.

## When to use BuildKit instead

For simple image builds, prefer a Dockerfile with [plain BuildKit](../deploy/buildkit/). It has fewer moving parts and avoids coupling the workflow to a privileged Dagger engine. Use Dagger when sharing test, build and other pipeline functions between local development and CI is worth the extra service.
