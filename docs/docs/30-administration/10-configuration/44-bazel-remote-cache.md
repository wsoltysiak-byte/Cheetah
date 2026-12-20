# Cache Bazel builds across workflows

Deploy a Bazel remote cache only if a repository builds with Bazel and would benefit from reusing action results and build outputs across jobs or agent nodes. This is a separate service, not remote execution or Cheetah's [build cache mounts](./36-build-cache.md). Cheetah does not provision or configure it automatically.

## Deploy the cache

Use the [Bazel remote cache deployment example](https://github.com/wsoltysiak-byte/Cheetah/tree/main/contrib/deploy/bazel-remote). It runs `buchgr/bazel-remote-cache:v2.6.4` ([Apache-2.0](https://github.com/buchgr/bazel-remote/blob/v2.6.4/LICENSE)) as a non-root service with a dedicated NVMe data directory and no new Go dependencies. Its HTTP and gRPC host ports default to `127.0.0.1`; this example has no authentication and is for trusted host clients. Size the cache to the repository's working set and leave free space beyond the configured eviction target.

## Use it in a workflow

Import the example `bazelrc.cheetah` in the repository's `.bazelrc`. Use the repository's existing Bazel toolchain in the build or test step. Select one transport and trust profile in the step's `commands`. For example, a trusted main or release step using gRPC runs:

```sh
bazel test --config=cheetah-grpc-trusted --remote_cache=grpcs://bazel-cache.ci.example:9092 //...
```

Use `cheetah-grpc-readonly` in eligible PR steps. For HTTP, use `cheetah-http-trusted` or `cheetah-http-readonly` with an `https://` endpoint. The profiles set a 30-second timeout and enable transfer compression for gRPC. Use the loopback defaults only when Bazel runs directly on the cache host. Docker workflow steps need a private endpoint reachable from the step, with TLS trusted by its Bazel client. Put the endpoint and writer credentials in operator-controlled configuration; never make writer credentials available to PR steps.

If only some agents can reach the cache, target them with [agent labels](./30-agent.md#agent_labels) and restrict them to the intended repositories with [agent filters](./30-agent.md#agent-filters). A scheduling label is not access control. Enforce access at the network and cache endpoint; Cheetah's local cache trust settings do not apply to this service.

## Separate repositories and trust tiers

Use a separate cache instance and data directory per repository, or separate per-repository and per-trust-tier storage namespaces with independently enforced permissions. Never let untrusted fork PRs write to the remote action cache used by trusted main or release jobs. The read-only profiles set `--remote_upload_local_results=false`, but that is only a client setting. Require write authorization on the service or gateway and deny untrusted jobs direct access to the writable backend.

Allow PRs to read a repository's trusted cache only if all reachable artifacts are safe to disclose to those PRs. Otherwise, run those builds without the remote cache. Do not share write credentials or writable storage across the trust boundary.
