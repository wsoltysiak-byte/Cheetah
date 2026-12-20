# Build cache mounts

Build cache mounts keep dependency and compiler caches on the agent host between workflows. The second run of a workflow can then reuse downloaded modules, packages and compiled objects instead of fetching and building them again. Cache mounts are off by default and require a Linux or macOS agent. With Docker, the Linux daemon must be able to access the cache directories at the same paths as the agent.

Configure them with [`CHEETAH_BACKEND_DOCKER_CACHE_MOUNTS`](./11-backends/10-docker.md#backend_docker_cache_mounts) or [`CHEETAH_BACKEND_K8S_CACHE_MOUNTS`](./11-backends/20-kubernetes.md#backend_k8s_cache_mounts). Each value is a comma-separated list of mounts:

```text
<host-path>:<container-path>[:ro|rw]
```

```ini
CHEETAH_BACKEND_DOCKER_CACHE_MOUNTS=/var/cache/cheetah/{repo_id}/go:/cache/go,/var/cache/cheetah/{repo_id}/npm:/cache/npm
CHEETAH_CACHE_UNTRUSTED_MODE=readonly
CHEETAH_CACHE_MAX_SIZE=50g
```

Both paths must be absolute. Mounts are read-write unless they end with `:ro`. Each step of a workflow gets the same cache directories.

## Placeholders and keys

The host path can contain these placeholders:

| Placeholder   | Value                                                                    |
| ------------- | ------------------------------------------------------------------------ |
| `{repo_id}`   | Cheetah repository ID                                                    |
| `{trust}`     | `trusted` or `untrusted`                                                 |
| `{arch}`      | CPU architecture of the agent, e.g. `amd64`                              |
| `{toolchain}` | step variable `CI_CACHE_TOOLCHAIN`, e.g. `go1.24`, otherwise `default`   |
| `{lockfile}`  | step variable `CI_CACHE_LOCKFILE`, e.g. a lockfile hash, otherwise `default` |

`CI_CACHE_TOOLCHAIN` and `CI_CACHE_LOCKFILE` may only contain letters, digits, `.`, `_` and `-`, must start with a letter or digit and must not contain `..`. A step with an invalid value fails to start.

The repository, trust level and architecture always become part of the cache key, plus the toolchain and lockfile values when the mount uses those placeholders. Cheetah stores each cache below the path before the first placeholder:

```text
/var/cache/cheetah/.cheetah-cache-v1/<key>/data/<rest of the host path>
```

This means two repositories never share a cache directory, even when a mount has no `{repo_id}` placeholder. Do not put other data in the `.cheetah-cache-v1` directory.

## Untrusted workflows

A workflow is trusted when its repository is trusted (all of network, volumes and security in the [project settings](../../20-usage/75-project-settings.md#trusted)) and it does not run for a pull request from a fork. All other workflows are untrusted. The server sends this to the agent; pipeline variables such as `CI_REPO_TRUSTED` cannot change it. Agents connected to a server without this support mount no caches.

`CHEETAH_CACHE_UNTRUSTED_MODE` controls what untrusted workflows get:

- `readonly` (default): the repository's trusted cache, mounted read-only. Untrusted workflows get warm caches but cannot change them. Tools that must write into their cache directory fail, so point them at a writable directory in that case.
- `isolated`: a separate read-write cache that trusted workflows never use.
- `off`: no cache mounts.

## Size cap and eviction

With `CHEETAH_CACHE_MAX_SIZE` (e.g. `512m`, `50g`; binary units) set, the agent checks the total size of its cache directories after a workflow has been cleaned up, at most once per minute. When the total exceeds the cap, it removes whole cache entries that are not in use, least recently used first. A cache in use by a running workflow is never removed. If an agent stops without cleaning up its workflows, their caches can be removed after seven days.

The cap applies to the caches of one agent. Agents that share a cache directory each enforce their own cap on all of it.

## Storage

Put caches that are small and used often on tmpfs, and large caches on local NVMe storage. Caches are not shared between hosts unless the host path is on shared storage. Agents can safely share a cache directory on the same host or on shared storage that supports `flock`.

## Using caches in workflows

Point the tools in your steps at the container paths:

```yaml
steps:
  - name: test
    image: golang:1.24
    environment:
      GOCACHE: /cache/go/build
      GOMODCACHE: /cache/go/mod
      CI_CACHE_TOOLCHAIN: go1.24
    commands:
      - go test ./...
```

| Tool          | Variable                            |
| ------------- | ----------------------------------- |
| Go            | `GOCACHE`, `GOMODCACHE`             |
| npm           | `npm_config_cache`                  |
| Cargo         | `CARGO_HOME`                        |
| pip           | `PIP_CACHE_DIR`                     |
| ccache        | `CCACHE_DIR`                        |

Tools write their caches while they run, and parallel workflows of a repository share the same cache. Use tools that tolerate concurrent use of their cache directory, which applies to all of the tools listed above.
