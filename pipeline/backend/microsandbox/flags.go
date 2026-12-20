// Copyright 2026 Cheetah Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package microsandbox

import "github.com/urfave/cli/v3"

const (
	flagBinary        = "backend-microsandbox-binary"
	flagServerURL     = "backend-microsandbox-server-url"
	flagImage         = "backend-microsandbox-image"
	flagAllowedImages = "backend-microsandbox-allowed-images"
	flagPullPolicy    = "backend-microsandbox-pull-policy"
	flagCPUs          = "backend-microsandbox-cpus"
	flagMemory        = "backend-microsandbox-memory-mb"
	flagEgressPolicy  = "backend-microsandbox-egress-policy"
	flagEgressAllow   = "backend-microsandbox-egress-allow"
	flagWorkspace     = "backend-microsandbox-workspace-dir"
	flagSnapshot      = "backend-microsandbox-snapshot"
)

var Flags = []cli.Flag{
	&cli.StringFlag{
		Name:    flagBinary,
		Sources: cli.EnvVars("CHEETAH_BACKEND_MICROSANDBOX_BINARY", "WOODPECKER_BACKEND_MICROSANDBOX_BINARY"),
		Usage:   "path to the local Microsandbox CLI",
		Value:   defaultBinary,
	},
	&cli.StringFlag{
		Name:    flagServerURL,
		Sources: cli.EnvVars("CHEETAH_BACKEND_MICROSANDBOX_SERVER_URL", "WOODPECKER_BACKEND_MICROSANDBOX_SERVER_URL"),
		Usage:   "Microsandbox server URL (must be empty for the local CLI runtime)",
	},
	&cli.StringFlag{
		Name:    flagImage,
		Sources: cli.EnvVars("CHEETAH_BACKEND_MICROSANDBOX_IMAGE", "WOODPECKER_BACKEND_MICROSANDBOX_IMAGE"),
		Usage:   "OCI image for the workflow VM; bake the required step tools into this image",
		Value:   defaultImage,
	},
	&cli.StringSliceFlag{
		Name:    flagAllowedImages,
		Sources: cli.EnvVars("CHEETAH_BACKEND_MICROSANDBOX_ALLOWED_IMAGES", "WOODPECKER_BACKEND_MICROSANDBOX_ALLOWED_IMAGES"),
		Usage:   "allow only these OCI image names or repository prefixes for the VM and workflow steps",
	},
	&cli.StringFlag{
		Name:    flagPullPolicy,
		Sources: cli.EnvVars("CHEETAH_BACKEND_MICROSANDBOX_PULL_POLICY", "WOODPECKER_BACKEND_MICROSANDBOX_PULL_POLICY"),
		Usage:   "image pull policy: if-missing, always, or never",
		Value:   defaultPull,
	},
	&cli.IntFlag{
		Name:    flagCPUs,
		Sources: cli.EnvVars("CHEETAH_BACKEND_MICROSANDBOX_CPUS", "WOODPECKER_BACKEND_MICROSANDBOX_CPUS"),
		Usage:   "number of virtual CPUs per workflow VM",
		Value:   defaultCPUs,
	},
	&cli.IntFlag{
		Name:    flagMemory,
		Sources: cli.EnvVars("CHEETAH_BACKEND_MICROSANDBOX_MEMORY_MB", "WOODPECKER_BACKEND_MICROSANDBOX_MEMORY_MB"),
		Usage:   "memory in MB per workflow VM",
		Value:   defaultMemoryMB,
	},
	&cli.StringFlag{
		Name:    flagEgressPolicy,
		Sources: cli.EnvVars("CHEETAH_BACKEND_MICROSANDBOX_EGRESS_POLICY", "WOODPECKER_BACKEND_MICROSANDBOX_EGRESS_POLICY"),
		Usage:   "workflow VM egress policy: none, allowlist, or public",
		Value:   string(EgressNone),
	},
	&cli.StringSliceFlag{
		Name:    flagEgressAllow,
		Sources: cli.EnvVars("CHEETAH_BACKEND_MICROSANDBOX_EGRESS_ALLOW", "WOODPECKER_BACKEND_MICROSANDBOX_EGRESS_ALLOW"),
		Usage:   "allowlisted DNS names, optionally with a TCP port (e.g. forge.example:443)",
	},
	&cli.StringFlag{
		Name:    flagWorkspace,
		Sources: cli.EnvVars("CHEETAH_BACKEND_MICROSANDBOX_WORKSPACE_DIR", "WOODPECKER_BACKEND_MICROSANDBOX_WORKSPACE_DIR"),
		Usage:   "parent of private workflow workspaces (defaults to the system temporary directory)",
	},
	&cli.StringFlag{
		Name:    flagSnapshot,
		Sources: cli.EnvVars("CHEETAH_BACKEND_MICROSANDBOX_SNAPSHOT", "WOODPECKER_BACKEND_MICROSANDBOX_SNAPSHOT"),
		Usage:   "operator-vetted, credential-free template snapshot to cold-boot instead of pulling an image",
	},
}

func configFromCLI(c *cli.Command) Config {
	return Config{
		Binary:        c.String(flagBinary),
		ServerURL:     c.String(flagServerURL),
		Image:         c.String(flagImage),
		AllowedImages: c.StringSlice(flagAllowedImages),
		PullPolicy:    c.String(flagPullPolicy),
		CPUs:          c.Int(flagCPUs),
		MemoryMB:      c.Int(flagMemory),
		EgressPolicy:  EgressPolicy(c.String(flagEgressPolicy)),
		EgressAllow:   c.StringSlice(flagEgressAllow),
		WorkspaceDir:  c.String(flagWorkspace),
		Snapshot:      c.String(flagSnapshot),
	}
}
