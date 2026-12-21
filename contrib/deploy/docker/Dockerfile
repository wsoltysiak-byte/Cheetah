# syntax=docker/dockerfile:1.7
# Build with the repository root as the context. Targets: server, agent, cli.
FROM --platform=$BUILDPLATFORM node:24-bookworm-slim AS web-build
WORKDIR /src/web
RUN npm install --global pnpm@12.26.0
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
RUN --mount=type=cache,target=/pnpm-store pnpm install --frozen-lockfile --store-dir=/pnpm-store
COPY web/ ./
RUN pnpm build

FROM --platform=$BUILDPLATFORM golang:1.27-bookworm AS go-source
WORKDIR /src
ENV GOTOOLCHAIN=local
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .

FROM go-source AS server-build
ARG BUILDARCH TARGETOS TARGETARCH
# The native compiler is already in the Go image. For a foreign target, install
# its cross compiler and libc development headers, not a target userspace.
RUN if [ "$BUILDARCH" != "$TARGETARCH" ]; then \
      case "$TARGETARCH" in \
        amd64) triplet=x86-64-linux-gnu ;; \
        arm64) triplet=aarch64-linux-gnu ;; \
        *) echo "Unsupported server architecture: $TARGETARCH" >&2; exit 1 ;; \
      esac; \
      apt-get update && apt-get install -y --no-install-recommends \
        "gcc-$triplet" "libc6-dev-$TARGETARCH-cross" && rm -rf /var/lib/apt/lists/*; \
    fi
COPY --from=web-build /src/web/dist/ ./web/dist/
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    set -eu; \
    case "$TARGETARCH:$BUILDARCH" in \
      amd64:amd64|arm64:arm64) cc=gcc ;; \
      amd64:*) cc=x86_64-linux-gnu-gcc ;; \
      arm64:*) cc=aarch64-linux-gnu-gcc ;; \
      *) echo "Unsupported server architecture: $TARGETARCH" >&2; exit 1 ;; \
    esac; \
    GOOS="$TARGETOS" GOARCH="$TARGETARCH" CGO_ENABLED=1 CC="$cc" \
      go build -mod=readonly -buildvcs=false -trimpath \
        -tags 'sqlite sqlite_omit_load_extension netgo osusergo' \
        -ldflags '-s -w -linkmode external -extldflags -static' -o /out/cheetah-server ./cmd/server

FROM go-source AS agent-build
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    GOOS="$TARGETOS" GOARCH="$TARGETARCH" CGO_ENABLED=0 \
      go build -mod=readonly -buildvcs=false -trimpath -ldflags '-s -w' -o /out/cheetah-agent ./cmd/agent

FROM go-source AS cli-build
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    GOOS="$TARGETOS" GOARCH="$TARGETARCH" CGO_ENABLED=0 \
      go build -mod=readonly -buildvcs=false -trimpath -ldflags '-s -w' -o /out/cheetah-cli ./cmd/cli

FROM alpine:3.25 AS alpine-target
FROM --platform=$BUILDPLATFORM alpine:3.25 AS runtime-files
COPY --from=alpine-target / /rootfs/
RUN addgroup -g 10001 cheetah && adduser -D -H -u 10001 -G cheetah cheetah && \
    cp /etc/passwd /etc/group /rootfs/etc/ && \
    mkdir -p /rootfs/home/cheetah /rootfs/var/lib/cheetah \
        /rootfs/var/cache/cheetah /rootfs/var/cache/cheetah-git && \
    chown -R 10001:10001 /rootfs/home/cheetah /rootfs/var/lib/cheetah \
        /rootfs/var/cache/cheetah /rootfs/var/cache/cheetah-git

FROM runtime-files AS agent-files
ARG TARGETARCH
# Install the target's Git and libraries with the native APK tool. Git needs
# no package scripts; Alpine already provides the CA certificate bundle.
RUN set -eu; \
    case "$TARGETARCH" in \
      amd64) arch=x86_64 ;; \
      arm64) arch=aarch64 ;; \
      *) echo "Unsupported agent architecture: $TARGETARCH" >&2; exit 1 ;; \
    esac; \
    apk --root /rootfs --arch "$arch" --no-cache --no-scripts --no-commit-hooks add git

FROM scratch AS runtime
COPY --from=runtime-files /rootfs/ /
ENV HOME=/home/cheetah
USER 10001:10001

FROM runtime AS server
COPY --from=server-build /out/cheetah-server /usr/local/bin/
ENV CHEETAH_IN_CONTAINER=true
EXPOSE 8000 9000
HEALTHCHECK --interval=10s --timeout=3s --start-period=30s --retries=6 CMD ["/usr/local/bin/cheetah-server", "ping"]
ENTRYPOINT ["/usr/local/bin/cheetah-server"]

FROM scratch AS agent
COPY --from=agent-files /rootfs/ /
COPY --from=agent-build /out/cheetah-agent /usr/local/bin/
ENV HOME=/home/cheetah CHEETAH_AGENT_CONFIG_FILE=/var/lib/cheetah/agent.conf
USER 10001:10001
HEALTHCHECK --interval=10s --timeout=3s --start-period=30s --retries=6 CMD ["/usr/local/bin/cheetah-agent", "ping"]
ENTRYPOINT ["/usr/local/bin/cheetah-agent"]

FROM runtime AS cli
COPY --from=cli-build /out/cheetah-cli /usr/local/bin/
ENTRYPOINT ["/usr/local/bin/cheetah-cli"]
