# Persistent BuildKit and local registry

A long-lived BuildKit builder for trusted image builds on a Linux agent host. BuildKit keeps layers and Dockerfile cache mounts on disk between workflows; a separate writable OCI registry stores published images and exported build layers. No Cheetah code change is involved.

This example uses [BuildKit](https://github.com/moby/buildkit) (`moby/buildkit:v0.21.1`, Apache-2.0) for both daemon and client, and [Distribution](https://github.com/distribution/distribution) (`registry:3.1.4`, Apache-2.0) for storage. Check the licences and release notes before changing the pins.

| File             | Purpose                                                                   |
| ---------------- | ------------------------------------------------------------------------- |
| `compose.yaml`   | Builder with a shared Unix socket; registry on `127.0.0.1:5001`           |
| `buildkitd.toml` | BuildKit disk cache and garbage collection policies; registry endpoints   |
| `registry.yaml`  | Writable registry with persistent filesystem storage and deletion enabled |
| `examples/`      | Pipeline D workflow and a small Go image to build                         |

## Scope and trust

- The builder is privileged. Treat access to its socket or TCP API as privileged host access. Give it only to trusted users and workflows; do not share a builder or its writable registry across trust boundaries. A read-only socket mount still allows requests to the daemon.
- Restrict the agent to the intended repositories with [agent filters](../../../docs/docs/30-administration/10-configuration/30-agent.md#agent-filters). A scheduling label alone is not an access control. Enable trusted volumes only for repositories whose workflow authors you trust.
- The example registry has no authentication. Only publish it on host loopback and only attach trusted services to the Compose network. For access from other hosts, require HTTPS with a trusted CA and authenticated pull/push access, restrict network access, and remove the plain HTTP settings for the shared endpoint.

## Start

On the Docker backend's host, using a current Docker Engine and Compose:

```sh
cd contrib/deploy/buildkit
sudo install -d -m 0700 /var/lib/cheetah/buildkit-socket
docker compose up -d
docker compose exec -T buildkit buildctl debug workers
curl -fsS http://127.0.0.1:5001/v2/ && echo ok
```

BuildKit writes its socket in the mounted directory. The registry is `local-registry:5000` **from the builder** and `127.0.0.1:5001` **from the host**. Port `5000` on the host is left free for the [registry mirror](../registry-mirror/). The registry receives image pushes and cache imports/exports from the daemon, not from the workflow step; the step only needs the BuildKit socket.

## Verify Pipeline D cache hits

1. Copy all four files in [`examples/`](./examples/), including `.cheetah.yml`, to the root of a trusted sample repository. On the Docker agent whose host runs the stack, add `buildkit=local` to `CHEETAH_AGENT_LABELS` and enable **Trusted Volumes** for the sample project in Cheetah.
2. Run Pipeline D on a fresh builder and registry. The first run executes the Go build and pushes the image and cache. A missing `:buildcache` on the first import is expected; the build should still succeed and export the cache.
3. Rerun the same commit on the same builder. In the plain progress log, check that the `RUN ... go build` vertex says `CACHED`, not just that the base image is already present. Check that cache import and export also complete.

From the host, verify both `latest` and `buildcache` exist and run the pushed image:

```sh
curl -fsS http://127.0.0.1:5001/v2/pipeline-d/hello/tags/list
docker pull 127.0.0.1:5001/pipeline-d/hello:latest
docker run --rm 127.0.0.1:5001/pipeline-d/hello:latest
```

The image prints `Hello from Pipeline D!`. Use separate image and cache references for other projects. Registry cache export saves build layers, not the contents of `RUN --mount=type=cache` directories. Those directories stay on the builder and help when a changed input makes the `RUN` step execute again.

## Verify state survives an agent restart

1. After a successful build, run `docker compose exec -T buildkit buildctl du` and note the populated builder cache.
2. Restart **only** the Cheetah agent using its service manager. Wait until it is connected again, then rerun `buildctl du` as above: the cached records should still be present.
3. To prove the next workflow uses builder-local state rather than restoring from the registry, temporarily remove the `--import-cache` line from the workflow and run it with the same `Dockerfile`, `go.mod`, and `main.go`. The Go build should still say `CACHED`. Restore the import line afterwards.

The builder and registry run separately from the agent. Their named volumes also survive `docker compose down` followed by `docker compose up -d`; `docker compose down -v` deletes them.

## TCP with mTLS (optional)

Prefer the socket for same-host steps. For TCP, replace the `[grpc]` socket address with `tcp://0.0.0.0:1234` **inside the container only after configuring mTLS**. Mount a server certificate, key, and client CA read-only, and set their container paths as `cert`, `key`, and `ca` under `[grpc.tls]`. Never bind TCP to `0.0.0.0` without mTLS: BuildKit otherwise accepts unauthenticated build requests.

Publish `127.0.0.1:1234:1234` for host-only clients. If workflow containers need to connect over TCP, their loopback is not the Docker host: use a reachable private interface with firewall rules restricted to trusted clients. Use an address in the server certificate's SAN, provision client credentials outside Git, and pass them with `buildctl --addr tcp://<builder>:1234 --tlsdir /run/buildkit-tls build ...`. The TLS directory contains `ca.pem`, `cert.pem`, and `key.pem`. See [BuildKit daemon configuration](https://github.com/moby/buildkit/blob/v0.21.1/docs/buildkitd.toml.md).

## Docker Hub mirror (optional)

The [pull-through mirror](../registry-mirror/) can serve Docker Hub base images but cannot accept image or cache pushes. With both stacks on the same Docker host, uncomment the `docker.io` and `hub:5000` sections in `buildkitd.toml`. Add the following `compose.override.yaml` to attach only the builder to the mirror's network, replacing `registry-mirror_default` if the mirror uses a different Compose project name:

```yaml
services:
  buildkit:
    networks:
      - default
      - mirror
networks:
  mirror:
    external: true
    name: registry-mirror_default
```

Run `docker compose up -d --force-recreate buildkit` to apply the changes. `hub:5000` is the mirror's service address on the shared network; host `127.0.0.1:5000` is not reachable as loopback from the builder container. Keep image and cache exports pointed at `local-registry:5000`.

## Operate

- Check logs with `docker compose logs buildkit local-registry` and builder cache usage with `docker compose exec -T buildkit buildctl du`. Adjust both the worker settings and the final GC policy in `buildkitd.toml` to suit the disk. The GC target is not a hard quota.
- Registry storage is separate and has no automatic TTL. Delete obsolete manifests and [run Distribution garbage collection](https://distribution.github.io/distribution/about/garbage-collection/) with registry writes stopped. Enabling deletion does not schedule garbage collection.
