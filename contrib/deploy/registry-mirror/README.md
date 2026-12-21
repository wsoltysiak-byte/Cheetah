# Registry pull-through mirror

A local pull-through cache for container images, so agent hosts do not download the same layers from Docker Hub or GHCR on every cold pull. No Cheetah code change is involved.

This example runs [Distribution](https://github.com/distribution/distribution) (the `registry` image, Apache-2.0), pinned to `3.1.4`. Check the license and release notes again before changing the pin.

| File           | Purpose                                                                                       |
| -------------- | --------------------------------------------------------------------------------------------- |
| `compose.yaml` | Docker Hub cache on `127.0.0.1:5000`; optional GHCR cache on `127.0.0.1:5002` (commented out) |
| `hub.yaml`     | Docker Hub proxy: filesystem storage, `proxy.remoteurl`, 7 day TTL                            |
| `ghcr.yaml`    | GHCR proxy with its own config and storage                                                    |
| `daemon.json`  | Docker daemon snippet                                                                         |
| `hosts.toml`   | containerd `docker.io` host config                                                            |

## Scope and trust

- The quickstart listens on loopback over plain HTTP. It serves only containers/processes on the same host. Do not publish it on a LAN with HTTP.
- To share one mirror between hosts, put it behind HTTPS with a certificate trusted by every Docker daemon/containerd node (or add your CA to those hosts), and restrict network access. Do not use `skip_verify` or insecure-registry settings for a shared mirror.
- The Docker Hub config above is anonymous: it caches only public images. If you add `proxy.username`/`proxy.password`, everything that account can pull becomes readable by all mirror clients. Add authentication in front of the mirror first, and keep credentials out of version control (use `REGISTRY_PROXY_USERNAME`/`REGISTRY_PROXY_PASSWORD` or a secret manager).
- Private images from other registries are not covered by the Docker daemon setting; see GHCR below.
- The mirror cannot hide an image from a client that can reach it: anyone with network access can pull any image cached by it.
- Docker Hub mirrors remain subject to Docker's usage policy and rate limits. Cache storage is unbounded unless the TTL scheduler removes entries; size the volume accordingly.

## Start

```sh
cd contrib/deploy/registry-mirror
docker compose up -d
curl -fsS http://127.0.0.1:5000/v2/ && echo ok
```

`delete.enabled: true` is required in `hub.yaml` for the TTL scheduler to remove expired content. TTL applies to cached blobs and manifests; an expired item is fetched again on the next pull.

## Docker daemon (agent with the Docker backend)

Merge `daemon.json` into `/etc/docker/daemon.json` and restart the daemon:

```json
{
  "registry-mirrors": ["http://127.0.0.1:5000"],
  "insecure-registries": ["127.0.0.1:5000"]
}
```

Listing the loopback mirror in `insecure-registries` keeps the HTTP example working regardless of the daemon's default insecure-registry handling. For a shared HTTPS mirror, use only `"registry-mirrors": ["https://mirror.example.com"]` (domain root only, no path) and no `insecure-registries`.

`registry-mirrors` applies only to Docker Hub (`docker.io`, including images with no registry prefix). The daemon falls back to Docker Hub if the mirror is unreachable.

Restart the daemon, then check `docker info` lists the mirror under `Registry Mirrors`.

## containerd (Kubernetes backend nodes, `nerdctl`, `ctr`)

Enable host configuration if it is not already set (containerd 2.x; for 1.x the plugin is `io.containerd.grpc.v1.cri`):

```toml
version = 3

[plugins."io.containerd.cri.v1.images".registry]
  config_path = "/etc/containerd/certs.d"
```

Install the host file and restart containerd:

```sh
sudo install -D -m 0644 hosts.toml /etc/containerd/certs.d/docker.io/hosts.toml
sudo systemctl restart containerd
```

`hosts.toml` tries the mirror first and the upstream (`server`) if it fails. The `http://127.0.0.1` host is for this loopback example only; for a shared mirror use an `https://` host and, for a private CA, `ca = "mirror-ca.crt"`.

`ctr` does not read the CRI plugin's `config_path`; use `ctr images pull --hosts-dir /etc/containerd/certs.d docker.io/library/alpine:3.20`.

## Verify the cache (not just a node-local image)

A fast second pull can just be Docker's local image store. Delete the image first and prove the layer came from the mirror.

```sh
IMG=alpine:3.20   # use an image you do not already have

# Run the commands in order. Repeat only the three "delete, pull, compare" lines.
docker image rm "$IMG" 2>/dev/null || true
docker pull "$IMG"            # miss: mirror fetches from Docker Hub

metric() {
  docker compose exec -T hub wget -qO- http://127.0.0.1:5001/metrics |
    grep -E '^registry_proxy_(hits|misses)_total\{type="blob"\}'
}
metric                         # note hits and misses

docker image rm "$IMG"
docker pull "$IMG"             # must be served by the mirror
metric                         # hits increased, misses unchanged
```

On the second pull `registry_proxy_hits_total{type="blob"}` rises while `registry_proxy_misses_total{type="blob"}` stays unchanged. In `docker compose logs hub`, messages such as `error statting local store, serving from upstream: unknown blob` are informational and mean a miss.

For containerd: `nerdctl image rm`/`ctr images rm` the image, pull it again, and compare the same metrics. Use `crictl rmi` on Kubernetes nodes.

To prove a fresh node is served without re-downloading from Docker Hub, run the delete-and-pull on a second host that points at the same mirror and watch `registry_proxy_hits_total`. Use `--platform` if hosts differ in architecture, because each platform has its own blobs.

### Cheetah workflow check

Use a one-step workflow with `image: alpine:3.20` and `pull: true`. After deleting the image on the agent host, the step pulls through the mirror. Run again and check hits as above. In the logs/timing, `image_pull_*` covers the whole pull; compare with and without the mirror to measure gain.

## Stale tags and `pull: true`

By default Cheetah pulls only when the image is missing. A tag already on the node is reused without asking the mirror or Docker Hub; that is unrelated to the mirror. `pull: true` (Docker) or `imagePullPolicy: Always` (Kubernetes) makes the runtime pull again. The mirror then asks the upstream whether the tag changed, re-caches new content and serves it; unchanged layers come from the mirror. If the upstream is unreachable the mirror can answer with its last cached tag, so an outage can hide upstream updates. Pin a digest (`image: alpine@sha256:...`) when you need reproducible builds. To drop a stale entry, wait for the TTL or stop the mirror and remove its volume.

## GHCR cache (optional)

Uncomment the `ghcr` service and the `ghcr-cache` volume in `compose.yaml`. It uses `ghcr.yaml`, a separate Distribution instance with independent storage, because one proxy instance has exactly one `remoteurl`. Do not point it at `registry-1.docker.io`, and do not mix upstreams in one cache volume.

The Docker daemon `registry-mirrors` setting does not apply to GHCR. Pull through the cache by name:

```sh
docker pull 127.0.0.1:5002/org/image:tag
```

For Cheetah, set the step image to `127.0.0.1:5002/org/image:tag` (add `127.0.0.1:5002` to `insecure-registries` for this loopback HTTP example). For containerd, put `hosts.toml` in `/etc/containerd/certs.d/ghcr.io/` with `server = "https://ghcr.io"` and a `[host."http://127.0.0.1:5002"]` entry.

Only public GHCR images are cached by this config. If you add GHCR credentials, the same warning applies: any client of the cache can read the private packages they allow. Use a separate authenticated, TLS-protected mirror for that.

## Operate

- Stop: `docker compose down` keeps cached data; `docker compose down -v` deletes it. If you can no longer trust cached data, stop the mirror, delete the volume, start again.
- Only one registry process per storage volume. Do not share a cache volume between instances.
- Logs: `docker compose logs hub`. Debug/metrics port `5001` is bound inside the container only.
- Upgrade: change the pinned tag in `compose.yaml`, then `docker compose pull && docker compose up -d`.

## References

- [Distribution mirror recipe](https://distribution.github.io/distribution/recipes/mirror/) and [configuration](https://distribution.github.io/distribution/about/configuration/)
- [Docker Hub mirror](https://docs.docker.com/docker-hub/image-library/mirror/)
- [containerd registry hosts](https://github.com/containerd/containerd/blob/main/docs/hosts.md)
