// Copyright 2022 Woodpecker Authors
// Copyright 2019 Laszlo Fogas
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

package core

import (
	"context"
	"errors"
	"time"

	"github.com/urfave/cli/v3"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/envx"
)

//nolint:mnd
var flags = append([]cli.Flag{
	&cli.StringFlag{
		Sources: cli.EnvVars("CHEETAH_SERVER", "WOODPECKER_SERVER"),
		Name:    "server",
		Usage:   "server grpc address, supports unix socket via unix:// prefix",
		Value:   "localhost:9000",
	},
	&cli.StringFlag{
		Name:  "grpc-token",
		Usage: "server-agent shared token",
		Sources: cli.NewValueSourceChain(
			cli.File(envx.Get("CHEETAH_AGENT_SECRET_FILE")),
			cli.EnvVar("CHEETAH_AGENT_SECRET"), cli.EnvVar("WOODPECKER_AGENT_SECRET"),
		),
		Config: cli.StringConfig{
			TrimSpace: true,
		},
		// remove the secret from the environment so that processes started by
		// the agent, like local backend steps, do not inherit it
		Action: func(context.Context, *cli.Command, string) error {
			return errors.Join(
				envx.Unset("CHEETAH_AGENT_SECRET"),
				envx.Unset("CHEETAH_AGENT_SECRET_FILE"),
			)
		},
	},
	&cli.BoolFlag{
		Sources: cli.EnvVars("CHEETAH_GRPC_SECURE", "WOODPECKER_GRPC_SECURE"),
		Name:    "grpc-secure",
		Usage:   "should the connection to CHEETAH_SERVER be made using a secure transport (tls)",
	},
	&cli.BoolFlag{
		Sources: cli.EnvVars("CHEETAH_GRPC_SKIP_VERIFY", "WOODPECKER_GRPC_SKIP_VERIFY"),
		Name:    "grpc-skip-insecure",
		Usage:   "should the grpc server certificate be verified, only valid when CHEETAH_GRPC_SECURE is true",
		Value:   true, // TODO change to false in next major to enable verification by default
	},
	// TODO remove this flag in next major
	&cli.BoolFlag{
		Sources: cli.EnvVars("CHEETAH_GRPC_VERIFY", "WOODPECKER_GRPC_VERIFY"),
		Name:    "grpc-skip-insecure-deprecated",
		Usage:   "should the grpc server certificate be verified, only valid when CHEETAH_GRPC_SECURE is true",
		Value:   true,
	},
	&cli.DurationFlag{
		Sources: cli.EnvVars("CHEETAH_RETRY_TIMEOUT", "WOODPECKER_RETRY_TIMEOUT"),
		Name:    "retry-timeout",
		Usage:   "how long the agent keeps retrying to reconnect to the server after the gRPC connection is lost before giving up, set to 0 to retry forever",
		Value:   2 * time.Minute,
	},
	&cli.IntFlag{
		Sources: cli.EnvVars("CHEETAH_LOG_ENTRY_STREAM_BUFFER_SIZE", "WOODPECKER_LOG_ENTRY_STREAM_BUFFER_SIZE"),
		Name:    "log-entry-stream-buffer-size",
		Usage:   "how many log lines an agent can buffer before it blocks io.Pipe, expect one log-entry to be 1 MB in worst case.",
		Value:   100,
	},
	&cli.StringFlag{
		Sources: cli.EnvVars("CHEETAH_HOSTNAME", "WOODPECKER_HOSTNAME"),
		Name:    "hostname",
		Usage:   "agent hostname",
	},
	&cli.StringFlag{
		Sources: cli.EnvVars("CHEETAH_AGENT_CONFIG_FILE", "WOODPECKER_AGENT_CONFIG_FILE"),
		Name:    "agent-config",
		Usage:   "agent config file path, if set empty the agent will be stateless and unregister on termination",
		Value:   "/etc/cheetah/agent.conf",
	},
	&cli.StringSliceFlag{
		Sources: cli.EnvVars("CHEETAH_AGENT_LABELS", "WOODPECKER_AGENT_LABELS", "CHEETAH_FILTER_LABELS", "WOODPECKER_FILTER_LABELS"), // remove CHEETAH_FILTER_LABELS in v4.x
		Name:    "labels",
		Aliases: []string{"filter"}, // remove in v4.x
		Usage:   "List of labels to filter tasks on. An agent must be assigned every tag listed in a task to be selected.",
		Config: cli.StringConfig{
			TrimSpace: true,
		},
	},
	&cli.IntFlag{
		Sources: cli.EnvVars("CHEETAH_MAX_WORKFLOWS", "WOODPECKER_MAX_WORKFLOWS", "CHEETAH_MAX_PROCS", "WOODPECKER_MAX_PROCS"), // cspell:words PROCS
		Name:    "max-workflows",
		Usage:   "agent parallel workflows",
		Value:   1,
	},
	&cli.BoolFlag{
		Sources: cli.EnvVars("CHEETAH_AGENT_SINGLE_WORKFLOW", "WOODPECKER_AGENT_SINGLE_WORKFLOW"),
		Name:    "single-workflow",
		Usage:   "exit the agent after first workflow",
		Value:   false,
	},
	&cli.BoolFlag{
		Sources: cli.EnvVars("CHEETAH_HEALTHCHECK", "WOODPECKER_HEALTHCHECK"),
		Name:    "healthcheck",
		Usage:   "enable healthcheck endpoint",
		Value:   true,
	},
	&cli.StringFlag{
		Sources: cli.EnvVars("CHEETAH_HEALTHCHECK_ADDR", "WOODPECKER_HEALTHCHECK_ADDR"),
		Name:    "healthcheck-addr",
		Usage:   "healthcheck endpoint address",
		Value:   ":3000",
	},
	&cli.DurationFlag{
		Sources: cli.EnvVars("CHEETAH_KEEPALIVE_TIME", "WOODPECKER_KEEPALIVE_TIME"),
		Name:    "keepalive-time",
		Usage:   "after a duration of this time of no activity, the agent pings the server to check if the transport is still alive",
	},
	&cli.DurationFlag{
		Sources: cli.EnvVars("CHEETAH_KEEPALIVE_TIMEOUT", "WOODPECKER_KEEPALIVE_TIMEOUT"),
		Name:    "keepalive-timeout",
		Usage:   "after pinging for a keepalive check, the agent waits for a duration of this time before closing the connection if no activity",
		Value:   time.Second * 20,
	},
	&cli.StringFlag{
		Sources: cli.EnvVars("CHEETAH_BACKEND", "WOODPECKER_BACKEND"),
		Name:    "backend-engine",
		Usage:   "backend to run pipelines on",
		Value:   "auto-detect",
	},
	&cli.IntFlag{
		Sources: cli.EnvVars("CHEETAH_CONNECT_RETRY_COUNT", "WOODPECKER_CONNECT_RETRY_COUNT"),
		Name:    "connect-retry-count",
		Usage:   "number of times to retry connecting to the server",
		Value:   5,
	},
	&cli.DurationFlag{
		Sources: cli.EnvVars("CHEETAH_CONNECT_RETRY_DELAY", "WOODPECKER_CONNECT_RETRY_DELAY"),
		Name:    "connect-retry-delay",
		Usage:   "duration to wait before retrying to connect to the server",
		Value:   time.Second * 2,
	},
}, gitMirrorFlags()...)

// gitMirrorFlags returns new instances of the agent git mirror flags.
func gitMirrorFlags() []cli.Flag {
	return []cli.Flag{
		&cli.BoolFlag{
			Sources: cli.EnvVars("CHEETAH_AGENT_GIT_MIRROR", "WOODPECKER_AGENT_GIT_MIRROR"),
			Name:    "git-mirror",
			Usage:   "serve clone steps from a persistent per-repository git mirror on the agent host (local backend only, falls back to the clone plugin)",
			Value:   false,
		},
		&cli.StringFlag{
			Sources:     cli.EnvVars("CHEETAH_AGENT_GIT_MIRROR_DIR", "WOODPECKER_AGENT_GIT_MIRROR_DIR"),
			Name:        "git-mirror-dir",
			Usage:       "directory holding the git mirrors, must not be shared with another agent",
			DefaultText: "<user cache dir>/cheetah/git-mirror",
		},
		&cli.StringFlag{
			Sources:     cli.EnvVars("CHEETAH_AGENT_GIT_MIRROR_MAX_SIZE", "WOODPECKER_AGENT_GIT_MIRROR_MAX_SIZE"),
			Name:        "git-mirror-max-size",
			Usage:       "total size cap of the git mirrors, e.g. 500m or 20g; least recently used idle mirrors are evicted",
			DefaultText: "unlimited",
		},
	}
}
