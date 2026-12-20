# Registry mirror

A pull-through registry mirror caches container image layers between pulls. The first pull downloads from the upstream registry; later pulls, including from a different node using the same mirror, can reuse the cached layers. This is separate from the images already stored on each node and from the [agent Git mirror](./30-agent.md#git-mirror).

Configure the mirror on the runtime that pulls images, not in Cheetah:

- **Docker backend:** configure `registry-mirrors` in the Docker daemon used by the agent. This setting applies only to Docker Hub.
- **Kubernetes backend with containerd:** configure `hosts.toml` for the upstream registry on each worker node that runs workflow pods.

The [registry mirror deployment example](https://github.com/wsoltysiak-byte/Cheetah/tree/main/contrib/deploy/registry-mirror) includes an Apache-2.0 Distribution cache, runtime config examples, and steps to verify a cache hit. Its HTTP endpoint is for loopback only. Use HTTPS with a certificate trusted by each runtime and restrict access to trusted clients when sharing a mirror. A mirror using upstream credentials can expose private images to its clients; do not share it across trust boundaries.

Set [`pull: true`](../../20-usage/20-workflow-syntax.md#pull) to request a pull even when the image is already on the node. The mirror can still serve cached layers. It checks the upstream on tag pulls but may serve a cached tag if the upstream is unavailable. A digest pins the image version for reproducible workflows.
