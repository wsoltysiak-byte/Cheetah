# Docker and Microsandbox agents

This example connects two agents to an existing Cheetah server. Only the Docker agent has access to the host Docker socket. The Microsandbox agent uses `/dev/kvm` instead and blocks guest network access by default.

## Prerequisites

- A Cheetah server with trust routing and an agent build that includes the Microsandbox backend.
- Docker and Compose. For both agents in Compose, use a Linux amd64 or arm64 host with virtualization enabled and `/dev/kvm` available to the Microsandbox agent. On Apple Silicon, run that agent **natively** with Hypervisor.framework; the Linux Compose service expects KVM.
- The [Microsandbox `msb` CLI v0.8.7](https://github.com/superradcompany/microsandbox/releases/tag/v0.8.7) and its runtime files for the agent's OS and architecture. Pin and verify the release before installing it. The Linux CLI requires glibc 2.28 or later; it is not included in the Cheetah Alpine image. See the [spike report](../../../bench/results/phase5-microsandbox-spike.md) for installation and hardware checks.

## Run on Linux

Build the Docker agent image from the Cheetah checkout root:

```sh
docker build -f docker/Dockerfile.agent.alpine.multiarch -t cheetah-agent:p5.3 .
```

Install the verified Linux `msb` release into a **fresh** `MSB_HOME` directory. Set `MSB_HOME` to its absolute path; it must contain `bin/msb` and the runtime files, but no credentials, VM state, or workspaces. Build a glibc-based image using the Cheetah agent binary and that installation:

```sh
docker build -t cheetah-agent-microsandbox:p5.3 -f - "${MSB_HOME:?Set the clean Microsandbox install directory}" <<'DOCKERFILE'
FROM cheetah-agent:p5.3 AS agent
FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY --from=agent /bin/cheetah-agent /bin/cheetah-agent
COPY . /opt/microsandbox/
ENV MSB_HOME=/opt/microsandbox CHEETAH_IN_CONTAINER=true
ENV PATH=/opt/microsandbox/bin:$PATH
ENTRYPOINT ["/bin/cheetah-agent"]
DOCKERFILE
```

Drain existing jobs, then set `CHEETAH_TRUST_ROUTING=true` **on the server** and restart it. Export `CHEETAH_SERVER` (the server's reachable gRPC address, such as `ci.example.com:9000`) and `CHEETAH_AGENT_SECRET` in the shell running Compose. Use `CHEETAH_GRPC_SECURE=true` for a TLS-enabled endpoint. From this directory, start both agents:

```sh
docker compose up -d
```

## Run on Apple Silicon

With the same server and agent connection settings, run `docker compose up -d cheetah-agent-docker` for the Docker agent. Install the native arm64 `msb` runtime on the host, add its `bin` directory to `PATH`, set `MSB_HOME` to that installation, then run the native Cheetah agent in a separate terminal:

```sh
CHEETAH_HOSTNAME=cheetah-agent-microsandbox \
CHEETAH_AGENT_CONFIG_FILE= \
CHEETAH_BACKEND=microsandbox \
CHEETAH_AGENT_LABELS=backend=microsandbox \
CHEETAH_BACKEND_MICROSANDBOX_EGRESS_POLICY=none \
  cheetah-agent agent
```

## Verify routing

Use a test repository with all three trust settings enabled (Security, Volumes, and Network), not listed in `CHEETAH_TRUST_ROUTING_SANDBOX_REPOS`. Use a clone-free smoke workflow to verify scheduling even with guest egress disabled:

```yaml
skip_clone: true
labels:
  backend: docker
steps:
  - name: routing-smoke-test
    image: alpine:3.21
    commands:
      - echo routing-ok
```

1. Push a commit or open a same-repository pull request. In the workflow details or agent logs, confirm it ran on `cheetah-agent-docker`.
2. Open a fork pull request with the same workflow, and approve it if your server requires approval. Confirm it ran on `cheetah-agent-microsandbox` despite the Docker label in the workflow.
3. Add the repository's `owner/repo` to `CHEETAH_TRUST_ROUTING_SANDBOX_REPOS` and restart the server. A new push should now land on `cheetah-agent-microsandbox` as well.

Keep exact, different routing label values on the two agents. Do not advertise a wildcard on the routing label or use labels as a substitute for controlling who can register agents. A task waits if no matching agent is available; it does not fall back to the other backend. See the [backend guide](../../../docs/docs/30-administration/10-configuration/11-backends/35-microsandbox.md) for clone requirements, egress settings, and custom labels.
