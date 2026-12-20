// Copyright 2026 Cheetah Authors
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

// Package profile applies opt-in hardware defaults to agent and server flags.
package profile

import (
	"fmt"
	"slices"
	"strings"

	"github.com/urfave/cli/v3"
)

const (
	// MacM4Pro32GB tunes Cheetah for an M4 Pro with 32 GB of unified memory.
	MacM4Pro32GB = "mac-m4-pro-32gb"
	flagName     = "profile"
)

// Flag returns a new hardware profile flag for the command.
func Flag() cli.Flag {
	return &cli.StringFlag{
		Sources: cli.EnvVars("CHEETAH_PROFILE", "WOODPECKER_PROFILE"),
		Name:    flagName,
		Usage:   "optional hardware tuning profile (supported: " + MacM4Pro32GB + "); applies defaults only for flags not explicitly set",
	}
}

// ApplyAgent fills in unset agent and backend flags after CLI and env parsing.
func ApplyAgent(c *cli.Command) error {
	return apply(c, []flagDefault{
		{"max-workflows", "4"},
		{"log-entry-stream-buffer-size", "64"},
		{"backend-docker-workspace-tmpfs", "true"},
		{"backend-docker-workspace-tmpfs-size", "2g"},
		// Tune pool limits without enabling the pool or allowlisting images.
		{"backend-docker-warm-pool-max-size", "4"},
		{"backend-docker-warm-pool-per-image", "1"},
		{"backend-docker-warm-pool-idle-ttl", "5m"},
		{"cache-max-size", "16GiB"},
		{"git-mirror-max-size", "8GiB"},
		{"backend-microsandbox-cpus", "2"},
		{"backend-microsandbox-memory-mb", "2048"},
	})
}

// ApplyServer fills in unset server flags after CLI and env parsing.
func ApplyServer(c *cli.Command) error {
	return apply(c, []flagDefault{
		{"db-max-open-connections", "4"},
	})
}

type flagDefault struct {
	name, value string
}

func apply(c *cli.Command, defaults []flagDefault) error {
	if !hasFlag(c, flagName) {
		return nil
	}
	raw := c.String(flagName)
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return nil
	case MacM4Pro32GB:
	default:
		return fmt.Errorf("unknown profile %q (supported: %s)", raw, MacM4Pro32GB)
	}

	// cli.Set marks a flag as set, so only fill flags that have neither a CLI
	// value nor a value from Sources. Some commands omit optional backends.
	for _, d := range defaults {
		if hasFlag(c, d.name) && !c.IsSet(d.name) {
			if err := c.Set(d.name, d.value); err != nil {
				return fmt.Errorf("apply profile %s to --%s: %w", MacM4Pro32GB, d.name, err)
			}
		}
	}
	return nil
}

func hasFlag(c *cli.Command, name string) bool {
	return slices.ContainsFunc(c.Flags, func(f cli.Flag) bool {
		return slices.Contains(f.Names(), name)
	})
}
