---
toc_max_heading_level: 2
---

# Docker

This is the original backend used with Cheetah. The docker backend executes each step inside a separate container started on the agent.

On macOS, if neither `--backend-docker-host` nor `DOCKER_HOST` is set, the agent uses the first available socket in this order: `~/.orbstack/run/docker.sock`, `~/.colima/default/docker.sock`, `~/.docker/run/docker.sock`, `/var/run/docker.sock`.

## Private registries

Cheetah supports [Docker credentials](https://github.com/docker/docker-credential-helpers) to securely store registry credentials. Install your corresponding credential helper and configure it in your Docker config file passed via [`CHEETAH_DOCKER_CONFIG`](../10-server.md#docker_config).

To add your credential helper to the Cheetah server container you could use the following code to build a custom image:

```dockerfile
FROM ghcr.io/wsoltysiak-byte/cheetah-server:latest-alpine

RUN apk add -U --no-cache docker-credential-ecr-login
```

## Step specific configuration

### Run user

By default the docker backend starts the step container without the `--user` flag. This means the step container will use the default user of the container. To change this behavior you can set the `user` backend option to the preferred user/group:

```yaml
steps:
  - name: example
    image: alpine
    commands:
      - whoami
    backend_options:
      docker:
        user: 65534:65534
```

The syntax is the same as the [docker run](https://docs.docker.com/engine/reference/run/#user) `--user` flag.

## Tips and tricks

### Image cleanup

The agent **will not** automatically remove images from the host. This task should be managed by the host system. For example, you can use a cron job to periodically do clean-up tasks for the CI runner.

:::danger
The following commands **are destructive** and **irreversible** it is highly recommended that you test these commands on your system before running them in production via a cron job or other automation.
:::

- Remove all unused images

  <!-- cspell:ignore trunc -->

  ```bash
  docker image rm $(docker images --filter "dangling=true" -q --no-trunc)
  ```

- Remove Cheetah volumes

  ```bash
  docker volume rm $(docker volume ls --filter name=^wp_* --filter dangling=true  -q)
  ```

### Podman

There is no official support for Podman, but one can try to set the environment variable `DOCKER_HOST` to point to the Podman socket. It might work. See also the [Blog posts](https://github.com/wsoltysiak-byte/Cheetah).

## Environment variables

### BACKEND_DOCKER_NETWORK

- Name: `CHEETAH_BACKEND_DOCKER_NETWORK`
- Default: none

Set to the name of an existing network which will be attached to all your pipeline containers (steps). Please be careful as this allows the containers of different pipelines to access each other!

---

### BACKEND_DOCKER_ENABLE_IPV6

- Name: `CHEETAH_BACKEND_DOCKER_ENABLE_IPV6`
- Default: `false`

Enable IPv6 for the networks used by pipeline containers (steps). Make sure you configured your docker daemon to support IPv6.

---

### BACKEND_DOCKER_VOLUMES

- Name: `CHEETAH_BACKEND_DOCKER_VOLUMES`
- Default: none

List of default volumes separated by comma to be mounted to all pipeline containers (steps). For example to use custom CA
certificates installed on host and host timezone use `/etc/ssl/certs:/etc/ssl/certs:ro,/etc/timezone:/etc/timezone`.

---

### BACKEND_DOCKER_WORKSPACE_TMPFS

- Name: `CHEETAH_BACKEND_DOCKER_WORKSPACE_TMPFS`
- Default: `false`

Store each workflow's workspace in tmpfs instead of on disk. This requires a Linux Docker host. The backend uses `registry.k8s.io/pause:3.10` to keep the workspace mounted between steps; pre-pull this image if the Docker host cannot access the registry.

---

### BACKEND_DOCKER_WORKSPACE_TMPFS_SIZE

- Name: `CHEETAH_BACKEND_DOCKER_WORKSPACE_TMPFS_SIZE`
- Default: none (the Docker host's tmpfs default)

Cap the workspace at a positive integer in bytes or use a binary suffix (`k`, `m`, or `g`), for example `512m` or `2g`. If the workspace fills up, writes fail with `No space left on device`; the backend does not fall back to disk.

---

### Docker warm container pool

The pool is off by default and only runs on Linux Docker hosts. Each setting also accepts the corresponding `WOODPECKER_` alias.

| Environment variable                         | Default | Meaning                                                                                              |
| -------------------------------------------- | ------- | ---------------------------------------------------------------------------------------------------- |
| `CHEETAH_BACKEND_DOCKER_WARM_POOL`           | `false` | Enable reuse of prepared Docker containers.                                                          |
| `CHEETAH_BACKEND_DOCKER_WARM_POOL_MAX_SIZE`  | `8`     | Total container limit, including leased containers.                                                  |
| `CHEETAH_BACKEND_DOCKER_WARM_POOL_PER_IMAGE` | `2`     | Container limit per image across all repositories.                                                   |
| `CHEETAH_BACKEND_DOCKER_WARM_POOL_IDLE_TTL`  | `10m`   | Remove idle containers after this duration.                                                          |
| `CHEETAH_BACKEND_DOCKER_WARM_POOL_IMAGES`    | empty   | Comma-separated exact image references (for example, `alpine:3.22`). An empty list allows no images. |

Allowlist images you control that include `/bin/sh` and `sleep`, and support a
read-only root filesystem with temporary `/root`, `/run`, `/tmp`, and `/var/tmp`.
Only non-privileged, foreground
command steps from server-verified trusted repositories can use the pool.
Services, forced pulls, custom mounts and devices, network overrides, and images
that declare their own volumes use normal Docker containers instead.

A container never crosses repository boundaries. A container with a named
workflow workspace is also restricted to that workflow and is removed before
workspace teardown. The shared workflow workspace retains files between steps
as usual; do not write secrets there unless later steps should be able to read
them. Step environment variables are supplied only to Docker exec. The pool
stops containers between leases to terminate leftover processes and clear
temporary files, and detaches the workflow network before making a container
available again. Failed, canceled, or unsuccessfully cleaned containers are
removed rather than reused.

---

### BACKEND_DOCKER_APPARMOR_PROFILE

- Name: `CHEETAH_BACKEND_DOCKER_APPARMOR_PROFILE`
- Default: none

Set an AppArmor profile for pipeline containers (steps). If unset, Docker applies its default AppArmor behavior.

---

### BACKEND_DOCKER_LIMIT_MEM_SWAP

- Name: `CHEETAH_BACKEND_DOCKER_LIMIT_MEM_SWAP`
- Default: `0`

The maximum amount of memory a single pipeline container is allowed to swap to disk, configured in bytes. There is no limit if `0`.

---

### BACKEND_DOCKER_LIMIT_MEM

- Name: `CHEETAH_BACKEND_DOCKER_LIMIT_MEM`
- Default: `0`

The maximum amount of memory a single pipeline container can use, configured in bytes. There is no limit if `0`.

---

### BACKEND_DOCKER_LIMIT_SHM_SIZE

- Name: `CHEETAH_BACKEND_DOCKER_LIMIT_SHM_SIZE`
- Default: `0`

The maximum amount of memory of `/dev/shm` allowed in bytes. There is no limit if `0`.

---

### BACKEND_DOCKER_LIMIT_CPU_QUOTA

- Name: `CHEETAH_BACKEND_DOCKER_LIMIT_CPU_QUOTA`
- Default: `0`

The number of microseconds per CPU period that the container is limited to before throttled. There is no limit if `0`.

---

### BACKEND_DOCKER_LIMIT_CPU_SHARES

- Name: `CHEETAH_BACKEND_DOCKER_LIMIT_CPU_SHARES`
- Default: `0`

The relative weight vs. other containers.

---

### BACKEND_DOCKER_LIMIT_CPU_SET

- Name: `CHEETAH_BACKEND_DOCKER_LIMIT_CPU_SET`
- Default: none

Comma-separated list to limit the specific CPUs or cores a pipeline container can use.

Example: `CHEETAH_BACKEND_DOCKER_LIMIT_CPU_SET=1,2`

---

### BACKEND_DOCKER_STOP_TIMEOUT

- Name: `CHEETAH_BACKEND_DOCKER_STOP_TIMEOUT`
- Default: `20`

Seconds Cheetah waits for a container to stop gracefully before it kills it.

---

### BACKEND_DOCKER_CACHE_MOUNTS

- Name: `CHEETAH_BACKEND_DOCKER_CACHE_MOUNTS`
- Default: none (off)

Comma-separated list of build cache mounts in the form `<host-path>:<container-path>[:ro|rw]`, e.g. `/var/cache/cheetah/{repo_id}/go:/cache/go`. Each repository gets its own cache directories. Requires a Linux Docker daemon that sees the agent's filesystem under the same paths, e.g. an agent running on the Docker host or in a container that has the cache directory mounted at the same path. See [build cache mounts](../36-build-cache.md).

---

### CACHE_UNTRUSTED_MODE

- Name: `CHEETAH_CACHE_UNTRUSTED_MODE`
- Default: `readonly`

What untrusted workflows (untrusted repositories and pull requests from forks) get from build cache mounts: `readonly` mounts the trusted cache read-only, `isolated` uses a separate cache, `off` mounts no caches. See [untrusted workflows](../36-build-cache.md#untrusted-workflows).

---

### CACHE_MAX_SIZE

- Name: `CHEETAH_CACHE_MAX_SIZE`
- Default: none (unlimited)

Size cap of the build cache mounts, e.g. `50g`. When the caches grow larger, the least recently used caches that are not in use are removed. See [size cap and eviction](../36-build-cache.md#size-cap-and-eviction).
