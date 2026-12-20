// Copyright 2024 Woodpecker Authors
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
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/rs/zerolog/log"
	"github.com/urfave/cli/v3"

	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/common/cache"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/docker/pool"
)

const defaultDockerSocket = "/var/run/docker.sock"

func resolveDockerHost(goos string, c *cli.Command, detect func() string) string {
	if c != nil {
		if host := c.String("backend-docker-host"); host != "" || c.IsSet("backend-docker-host") {
			return host
		}
	}
	if goos != "darwin" {
		return ""
	}
	// Normally read via backend-docker-host's environment sources, but
	// availability can also be checked without a CLI command.
	if host, set := os.LookupEnv("DOCKER_HOST"); set {
		return host
	}
	return detect()
}

func defaultDarwinDockerHost() string {
	homeDir, _ := os.UserHomeDir()
	return resolveDefaultDockerHost(homeDir, os.Stat)
}

func resolveDefaultDockerHost(homeDir string, stat func(string) (os.FileInfo, error)) string {
	if homeDir != "" {
		for _, rel := range [...]string{
			".orbstack/run/docker.sock",
			".colima/default/docker.sock",
			".docker/run/docker.sock",
		} {
			socket := path.Join(homeDir, rel)
			if _, err := stat(socket); err == nil {
				return "unix://" + socket
			}
		}
	}
	if _, err := stat(defaultDockerSocket); err == nil {
		return "unix://" + defaultDockerSocket
	}
	return ""
}

type config struct {
	enableIPv6         bool
	network            string
	volumes            []string
	cache              *cache.Manager
	warmPool           *pool.Config
	workspaceTmpfs     bool
	workspaceTmpfsSize string
	apparmor           string
	resourceLimit      resourceLimit
	stopTimeout        int64
}

type resourceLimit struct {
	MemSwapLimit int64
	MemLimit     int64
	ShmSize      int64
	CPUQuota     int64
	CPUShares    int64
	CPUSet       string
}

func configFromCli(c *cli.Command) (config, error) {
	conf := config{
		enableIPv6:         c.Bool("backend-docker-ipv6"),
		network:            c.String("backend-docker-network"),
		workspaceTmpfs:     c.Bool("backend-docker-workspace-tmpfs"),
		workspaceTmpfsSize: c.String("backend-docker-workspace-tmpfs-size"),
		apparmor:           c.String("backend-docker-apparmor-profile"),
		resourceLimit: resourceLimit{
			MemSwapLimit: c.Int64("backend-docker-limit-mem-swap"),
			MemLimit:     c.Int64("backend-docker-limit-mem"),
			ShmSize:      c.Int64("backend-docker-limit-shm-size"),
			CPUQuota:     c.Int64("backend-docker-limit-cpu-quota"),
			CPUShares:    c.Int64("backend-docker-limit-cpu-shares"),
			CPUSet:       c.String("backend-docker-limit-cpu-set"),
		},
		stopTimeout: c.Int64("backend-docker-stop-timeout"),
	}

	volumes := strings.Split(c.String("backend-docker-volumes"), ",")
	conf.volumes = make([]string, 0, len(volumes))
	// Validate provided volume definitions
	for _, v := range volumes {
		if v == "" {
			continue
		}
		parts, err := splitVolumeParts(v)
		if err != nil {
			log.Error().Err(err).Msgf("can not parse volume config")
			return conf, fmt.Errorf("invalid volume '%s' provided in CHEETAH_BACKEND_DOCKER_VOLUMES: %w", v, err)
		}
		conf.volumes = append(conf.volumes, strings.Join(parts, ":"))
	}

	if c.Bool(warmPoolFlag) {
		conf.warmPool = &pool.Config{
			MaxSize:  c.Int(warmPoolMaxSizeFlag),
			PerImage: c.Int(warmPoolPerImageFlag),
			IdleTTL:  c.Duration(warmPoolIdleTTLFlag),
			Images:   c.StringSlice(warmPoolImagesFlag),
		}
		if err := conf.warmPool.Validate(); err != nil {
			return conf, fmt.Errorf("invalid Docker warm pool configuration: %w", err)
		}
	}

	var err error
	conf.cache, err = cache.FromCLI(c, cacheMountsFlag)
	return conf, err
}

// validTmpfsSize accepts a positive integer in bytes or Linux tmpfs binary units.
func validTmpfsSize(size string) bool {
	if size == "" || size[0] < '1' || size[0] > '9' {
		return false
	}

	const byteBits = 63
	bits := byteBits
	switch size[len(size)-1] {
	case 'k', 'K':
		bits -= 10
	case 'm', 'M':
		bits -= 20
	case 'g', 'G':
		bits -= 30
	}
	if bits != byteBits {
		size = size[:len(size)-1]
	}
	_, err := strconv.ParseUint(size, 10, bits)
	return err == nil
}
