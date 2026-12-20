// Copyright 2023 Woodpecker Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package docker

import (
	"time"

	"github.com/urfave/cli/v3"
)

const (
	cacheMountsFlag      = "backend-docker-cache-mounts"
	warmPoolFlag         = "backend-docker-warm-pool"
	warmPoolMaxSizeFlag  = warmPoolFlag + "-max-size"
	warmPoolPerImageFlag = warmPoolFlag + "-per-image"
	warmPoolIdleTTLFlag  = warmPoolFlag + "-idle-ttl"
	warmPoolImagesFlag   = warmPoolFlag + "-images"
)

var Flags = []cli.Flag{
	&cli.StringFlag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_HOST", "WOODPECKER_BACKEND_DOCKER_HOST", "DOCKER_HOST"),
		Name:    "backend-docker-host",
		Usage:   "path to docker socket or url to the docker server",
	},
	&cli.StringFlag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_API_VERSION", "WOODPECKER_BACKEND_DOCKER_API_VERSION", "DOCKER_API_VERSION"),
		Name:    "backend-docker-api-version",
		Usage:   "the version of the API to reach, leave empty for latest.",
	},
	&cli.StringFlag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_CERT_PATH", "WOODPECKER_BACKEND_DOCKER_CERT_PATH", "DOCKER_CERT_PATH"),
		Name:    "backend-docker-cert",
		Usage:   "path to load the TLS certificates for connecting to docker server",
	},
	&cli.BoolFlag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_TLS_VERIFY", "WOODPECKER_BACKEND_DOCKER_TLS_VERIFY", "DOCKER_TLS_VERIFY"),
		Name:    "backend-docker-tls-verify",
		Usage:   "enable or disable TLS verification for connecting to docker server",
		Value:   true,
	},
	&cli.BoolFlag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_ENABLE_IPV6", "WOODPECKER_BACKEND_DOCKER_ENABLE_IPV6"),
		Name:    "backend-docker-ipv6",
		Usage:   "backend docker enable IPV6",
		Value:   false,
	},
	&cli.StringFlag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_NETWORK", "WOODPECKER_BACKEND_DOCKER_NETWORK"),
		Name:    "backend-docker-network",
		Usage:   "backend docker network",
	},
	&cli.StringFlag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_VOLUMES", "WOODPECKER_BACKEND_DOCKER_VOLUMES"),
		Name:    "backend-docker-volumes",
		Usage:   "backend docker volumes (comma separated)",
	},
	&cli.BoolFlag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_WARM_POOL", "WOODPECKER_BACKEND_DOCKER_WARM_POOL"),
		Name:    warmPoolFlag,
		Usage:   "reuse prepared Docker containers for eligible command steps on Linux",
	},
	&cli.IntFlag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_WARM_POOL_MAX_SIZE", "WOODPECKER_BACKEND_DOCKER_WARM_POOL_MAX_SIZE"),
		Name:    warmPoolMaxSizeFlag,
		Usage:   "maximum number of warm Docker containers, including leased containers",
		Value:   8, //nolint:mnd
	},
	&cli.IntFlag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_WARM_POOL_PER_IMAGE", "WOODPECKER_BACKEND_DOCKER_WARM_POOL_PER_IMAGE"),
		Name:    warmPoolPerImageFlag,
		Usage:   "maximum number of warm Docker containers per image across all repositories",
		Value:   2, //nolint:mnd
	},
	&cli.DurationFlag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_WARM_POOL_IDLE_TTL", "WOODPECKER_BACKEND_DOCKER_WARM_POOL_IDLE_TTL"),
		Name:    warmPoolIdleTTLFlag,
		Usage:   "how long an idle warm Docker container is retained",
		Value:   10 * time.Minute, //nolint:mnd
	},
	&cli.StringSliceFlag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_WARM_POOL_IMAGES", "WOODPECKER_BACKEND_DOCKER_WARM_POOL_IMAGES"),
		Name:    warmPoolImagesFlag,
		Usage:   "exact comma-separated image references eligible for warm pooling; empty allows none",
	},
	&cli.StringSliceFlag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_CACHE_MOUNTS", "WOODPECKER_BACKEND_DOCKER_CACHE_MOUNTS"),
		Name:    cacheMountsFlag,
		Usage:   "repository-scoped Linux build cache mounts (host-path:container-path[:ro|rw])",
	},
	&cli.BoolFlag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_WORKSPACE_TMPFS", "WOODPECKER_BACKEND_DOCKER_WORKSPACE_TMPFS"),
		Name:    "backend-docker-workspace-tmpfs",
		Usage:   "store the workflow workspace in tmpfs on Linux Docker hosts",
	},
	&cli.StringFlag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_WORKSPACE_TMPFS_SIZE", "WOODPECKER_BACKEND_DOCKER_WORKSPACE_TMPFS_SIZE"),
		Name:    "backend-docker-workspace-tmpfs-size",
		Usage:   "maximum tmpfs workspace size in bytes or with a k, m, or g suffix (e.g. 512m); empty uses the host default",
	},
	&cli.StringFlag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_APPARMOR_PROFILE", "WOODPECKER_BACKEND_DOCKER_APPARMOR_PROFILE"),
		Name:    "backend-docker-apparmor-profile",
		Usage:   "AppArmor profile applied to backend Docker containers",
	},
	&cli.Int64Flag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_STOP_TIMEOUT", "WOODPECKER_BACKEND_DOCKER_STOP_TIMEOUT"),
		Name:    "backend-docker-stop-timeout",
		Usage:   "seconds Cheetah waits for a container to stop gracefully before forcefully killing it",
		Value:   20, //nolint:mnd
	},
	//
	// resource limit parameters
	//
	&cli.Int64Flag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_LIMIT_MEM_SWAP", "WOODPECKER_BACKEND_DOCKER_LIMIT_MEM_SWAP", "CHEETAH_LIMIT_MEM_SWAP", "WOODPECKER_LIMIT_MEM_SWAP"),
		Name:    "backend-docker-limit-mem-swap",
		Usage:   "maximum memory used for swap in bytes",
	},
	&cli.Int64Flag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_LIMIT_MEM", "WOODPECKER_BACKEND_DOCKER_LIMIT_MEM", "CHEETAH_LIMIT_MEM", "WOODPECKER_LIMIT_MEM"),
		Name:    "backend-docker-limit-mem",
		Usage:   "maximum memory allowed in bytes",
	},
	&cli.Int64Flag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_LIMIT_SHM_SIZE", "WOODPECKER_BACKEND_DOCKER_LIMIT_SHM_SIZE", "CHEETAH_LIMIT_SHM_SIZE", "WOODPECKER_LIMIT_SHM_SIZE"),
		Name:    "backend-docker-limit-shm-size",
		Usage:   "docker /dev/shm allowed in bytes",
	},
	&cli.Int64Flag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_LIMIT_CPU_QUOTA", "WOODPECKER_BACKEND_DOCKER_LIMIT_CPU_QUOTA", "CHEETAH_LIMIT_CPU_QUOTA", "WOODPECKER_LIMIT_CPU_QUOTA"),
		Name:    "backend-docker-limit-cpu-quota",
		Usage:   "impose a cpu quota",
	},
	&cli.Int64Flag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_LIMIT_CPU_SHARES", "WOODPECKER_BACKEND_DOCKER_LIMIT_CPU_SHARES", "CHEETAH_LIMIT_CPU_SHARES", "WOODPECKER_LIMIT_CPU_SHARES"),
		Name:    "backend-docker-limit-cpu-shares",
		Usage:   "change the cpu shares",
	},
	&cli.StringFlag{
		Sources: cli.EnvVars("CHEETAH_BACKEND_DOCKER_LIMIT_CPU_SET", "WOODPECKER_BACKEND_DOCKER_LIMIT_CPU_SET", "CHEETAH_LIMIT_CPU_SET", "WOODPECKER_LIMIT_CPU_SET"),
		Name:    "backend-docker-limit-cpu-set",
		Usage:   "set the cpus allowed to execute containers",
	},
}
