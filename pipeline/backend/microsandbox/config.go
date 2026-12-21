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

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/distribution/reference"
)

type EgressPolicy string

const (
	EgressNone      EgressPolicy = "none"
	EgressAllowlist EgressPolicy = "allowlist"
	EgressPublic    EgressPolicy = "public"

	defaultBinary   = "msb"
	defaultImage    = "alpine:3.21"
	defaultPull     = "if-missing"
	defaultCPUs     = 2
	defaultMemoryMB = 2048
	minMemoryMB     = 128
)

type Config struct {
	Binary        string
	ServerURL     string
	Image         string
	AllowedImages []string
	PullPolicy    string
	CPUs          int
	MemoryMB      int
	EgressPolicy  EgressPolicy
	EgressAllow   []string
	WorkspaceDir  string
	Snapshot      string
}

func defaultConfig() Config {
	return Config{
		Binary:       defaultBinary,
		Image:        defaultImage,
		PullPolicy:   defaultPull,
		CPUs:         defaultCPUs,
		MemoryMB:     defaultMemoryMB,
		EgressPolicy: EgressNone,
	}
}

func (c Config) Validate() error {
	switch c.EgressPolicy {
	case EgressNone, EgressPublic:
	case EgressAllowlist:
		if len(c.EgressAllow) == 0 {
			return errors.New("microsandbox allowlist egress requires at least one host")
		}
		for _, host := range c.EgressAllow {
			if !validEgressHost(host) {
				return fmt.Errorf("invalid microsandbox egress host %q: expected a DNS name, optionally with a TCP port", host)
			}
		}
	default:
		return fmt.Errorf("unknown microsandbox egress policy %q", c.EgressPolicy)
	}
	if c.CPUs <= 0 {
		return errors.New("microsandbox CPUs must be greater than zero")
	}
	if c.MemoryMB < minMemoryMB {
		return fmt.Errorf("microsandbox memory must be at least %d MB", minMemoryMB)
	}
	switch c.PullPolicy {
	case "if-missing", "always", "never":
		return nil
	default:
		return fmt.Errorf("unknown microsandbox pull policy %q", c.PullPolicy)
	}
}

// The CLI accepts a comma-separated rule grammar. Accept names, not fragments
// of that grammar; otherwise an entry could inject a second rule or a profile.
var dnsName = regexp.MustCompile(`(?i)^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)

func validEgressHost(value string) bool {
	host, port, hasPort := strings.Cut(value, ":")
	if len(host) > 253 || !dnsName.MatchString(host) {
		return false
	}
	if !hasPort {
		return true
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n != 0
}

func (c Config) vetImage(image string) error {
	if _, err := reference.Parse(image); err != nil {
		return fmt.Errorf("invalid microsandbox OCI image %q: %w", image, err)
	}
	if len(c.AllowedImages) == 0 {
		return nil
	}
	for _, allowed := range c.AllowedImages {
		if image == allowed {
			return nil
		}
		if suffix, ok := strings.CutPrefix(image, allowed); ok && allowed != "" && suffix != "" &&
			(strings.HasSuffix(allowed, "/") || strings.ContainsRune("/:@", rune(suffix[0]))) {
			return nil
		}
	}
	return fmt.Errorf("microsandbox image %q is not allowed", image)
}

func sanitizeVolume(volume string) error {
	if strings.Contains(strings.ToLower(volume), "docker.sock") {
		return fmt.Errorf("microsandbox forbids Docker socket volume %q", volume)
	}
	delimiters := func(r rune) bool { return r == '/' || r == '\\' || r == ':' }
	if slices.Contains(strings.FieldsFunc(volume, delimiters), "..") {
		return fmt.Errorf("microsandbox forbids path traversal in volume %q", volume)
	}
	return nil
}
