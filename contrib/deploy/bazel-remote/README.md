# Bazel remote cache on local NVMe

Deploy this service only for repositories that build with Bazel. It stores action results and content-addressed build outputs (CAS) across jobs; it does not execute builds. The pinned [`buchgr/bazel-remote-cache:v2.6.4`](https://github.com/buchgr/bazel-remote/releases/tag/v2.6.4) image is [Apache-2.0-licensed](https://github.com/buchgr/bazel-remote/blob/v2.6.4/LICENSE). This deployment adds no Go dependencies to Cheetah.

## Start the cache

1. On the Docker host, verify that the intended NVMe filesystem is mounted (for example, `findmnt -T /mnt/nvme`). Create a dedicated data directory owned by UID and GID `65532`; the service runs as that user and can write only to the data mount on its persistent filesystem. Do not share that directory with another instance.

   ```sh
   sudo install -d -m 0750 -o 65532 -g 65532 /mnt/nvme/cheetah/bazel-remote
   ```

2. From this directory, start the service and check its HTTP status from the host:

   ```sh
   docker compose config --quiet
   docker compose up -d
   curl --fail http://127.0.0.1:8080/status
   ```

3. Copy [`bazelrc.cheetah`](./bazelrc.cheetah) into your Bazel checkout and add `import %workspace%/bazelrc.cheetah` to its `.bazelrc`, or copy the profiles directly. From a trusted host-side checkout, run `bazel build --config=cheetah-grpc-trusted //...`. Run the same build after `bazel clean` with `--config=cheetah-grpc-readonly` and check the Bazel summary for remote cache hits. Use `cheetah-http-trusted` and `cheetah-http-readonly` to test HTTP instead. Use cacheable targets and no local disk cache when checking remote hits.

## Configure and size storage

Set these variables in the environment or the Compose project's `.env` file:

| Variable                           | Default                          | Purpose                                                                                                                                       |
| ---------------------------------- | -------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------- |
| `CHEETAH_BAZEL_CACHE_DATA_DIR`     | `/mnt/nvme/cheetah/bazel-remote` | Existing directory on the Docker host's NVMe filesystem.                                                                                      |
| `CHEETAH_BAZEL_CACHE_MAX_SIZE_GIB` | `64`                             | Cache eviction target in GiB, not a filesystem quota.                                                                                         |
| `CHEETAH_BAZEL_CACHE_STORAGE_MODE` | `zstd`                           | On-disk CAS compression; set to `uncompressed` to trade disk space for lower compression cost.                                                |
| `CHEETAH_BAZEL_CACHE_IDLE_TIMEOUT` | `0s`                             | Disabled by default. A duration such as `30m` stops the cache after that period without requests. Start it again with `docker compose up -d`. |
| `CHEETAH_BAZEL_CACHE_METRICS`      | `false`                          | Set to `true` for Prometheus metrics at `/metrics` on the HTTP listener. Restrict that endpoint to operators on shared deployments.           |
| `CHEETAH_BAZEL_CACHE_BIND_IP`      | `127.0.0.1`                      | Host address for both published ports.                                                                                                        |
| `CHEETAH_BAZEL_CACHE_HTTP_PORT`    | `8080`                           | Host HTTP port.                                                                                                                               |
| `CHEETAH_BAZEL_CACHE_GRPC_PORT`    | `9092`                           | Host gRPC port.                                                                                                                               |

Start with enough NVMe space for each cache's working set and leave free space above the sum of the configured limits for in-flight uploads and other filesystem users. Monitor `/status`, NVMe free space, and Bazel cache hits; size up if useful entries are evicted before reuse. A cold or evicted cache means builds redo work; the cache is not an artifact store.

## Network and trust isolation

- The example accepts unauthenticated reads **and writes**. Keep the published ports on loopback for trusted host clients only, and do not attach untrusted containers to the cache's Docker network. A Cheetah step container's `127.0.0.1` is not the Docker host. For containerized or cross-host clients, use a reachable private endpoint, restrict it by network policy or firewall, and require authenticated TLS (`grpcs://` or `https://`). Do not expose this stack directly to the internet.
- Give each repository its own cache instance and data directory; use distinct Compose project names and host ports for colocated instances. If adapting the deployment to object storage, isolate buckets or prefixes by repository and trust tier with separate access policies. Do not rely on project labels, URL naming, or client flags as authorization.
- Only trusted main/release jobs should receive write access. Never let fork PRs write to an action cache trusted builds read. Use `--remote_upload_local_results=false` for untrusted PRs **and** enforce read-only access at the service or gateway; a PR can override Bazel flags or issue requests directly. For example, [bazel-remote authentication](https://github.com/buchgr/bazel-remote/blob/v2.6.4/README.md#authentication) can require a writer identity and allow unauthenticated reads on a dedicated endpoint whose contents are safe for all its readers. Never give PRs writer credentials or network access to an unauthenticated backend. If cache contents are not safe to disclose, disable remote-cache access for those PRs.

See the [Cheetah operator guide](../../../docs/docs/30-administration/10-configuration/44-bazel-remote-cache.md) for workflow wiring.
