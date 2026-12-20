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

// Package cache manages operator-configured, repository-scoped build cache mounts.
package cache

import (
	"fmt"
	"math"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/urfave/cli/v3"
)

const (
	readonly = "readonly"
	isolated = "isolated"
	off      = "off"

	modeFlag = "cache-untrusted-mode"
	sizeFlag = "cache-max-size"

	managedDir = ".cheetah-cache-v1"
)

// PolicyFlags returns fresh instances of the flags shared by cache-capable backends.
func PolicyFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{
			Name:    modeFlag,
			Usage:   "Cache access for untrusted workflows: readonly, isolated, or off",
			Value:   readonly,
			Sources: cli.EnvVars("CHEETAH_CACHE_UNTRUSTED_MODE", "WOODPECKER_CACHE_UNTRUSTED_MODE"),
		},
		&cli.StringFlag{
			Name:    sizeFlag,
			Usage:   "Build cache size cap (e.g. 50g or 512m); empty means unlimited",
			Sources: cli.EnvVars("CHEETAH_CACHE_MAX_SIZE", "WOODPECKER_CACHE_MAX_SIZE"),
		},
	}
}

// FromCLI validates one backend's mounts and the shared cache policy.
func FromCLI(c *cli.Command, mountFlag string) (*Manager, error) {
	mode := c.String(modeFlag)
	if mode == "" && c.IsSet(modeFlag) {
		return nil, fmt.Errorf("%s must be readonly, isolated, or off", modeFlag)
	}
	manager, err := New(c.StringSlice(mountFlag), mode, c.String(sizeFlag))
	if err != nil {
		return nil, fmt.Errorf("configure %s: %w", mountFlag, err)
	}
	return manager, nil
}

// New validates the cache configuration. No mounts means no manager or disk access.
func New(mounts []string, mode, maxSize string) (*Manager, error) {
	switch mode {
	case "":
		mode = readonly
	case readonly, isolated, off:
	default:
		return nil, fmt.Errorf("invalid %s %q: expected readonly, isolated, or off", modeFlag, mode)
	}
	limit, err := parseSize(maxSize)
	if err != nil {
		return nil, fmt.Errorf("invalid %s %q: %w", sizeFlag, maxSize, err)
	}
	if len(mounts) == 0 {
		return nil, nil
	}
	if !supported {
		return nil, fmt.Errorf("managed build cache mounts require a Linux or macOS agent")
	}

	m := &Manager{mode: mode, limit: limit, specs: make([]spec, 0, len(mounts))}
	roots := make(map[string]struct{}, len(mounts))
	targets := make(map[string]struct{}, len(mounts))
	for _, mount := range mounts {
		s, err := parseSpec(mount)
		if err != nil {
			return nil, fmt.Errorf("invalid cache mount %q: %w", mount, err)
		}
		if _, exists := targets[s.target]; exists {
			return nil, fmt.Errorf("duplicate cache mount target %q", s.target)
		}
		targets[s.target] = struct{}{}
		roots[s.root] = struct{}{}
		m.specs = append(m.specs, s)
	}
	for root := range roots {
		m.roots = append(m.roots, root)
	}
	sort.Strings(m.roots)
	return m, nil
}

type spec struct {
	root, template, target string
	readOnly               bool
}

var placeholder = regexp.MustCompile(`\{(?:repo_id|trust|arch|toolchain|lockfile)\}`)

func parseSpec(raw string) (spec, error) {
	host, rest, ok := strings.Cut(raw, ":")
	if !ok {
		return spec{}, fmt.Errorf("expected host-path:container-path[:ro|rw]")
	}
	target, access, hasAccess := strings.Cut(rest, ":")
	if hasAccess && access != "ro" && access != "rw" {
		return spec{}, fmt.Errorf("mount access must be ro or rw")
	}
	if !absolutePath(host) || !absolutePath(target) || strings.ContainsAny(target, "{}") {
		return spec{}, fmt.Errorf("host and container paths must be clean absolute Linux paths other than /")
	}
	if strings.ContainsAny(placeholder.ReplaceAllString(host, ""), "{}") {
		return spec{}, fmt.Errorf("unknown or malformed host path placeholder")
	}
	for _, component := range strings.Split(host, "/") {
		if component == managedDir {
			return spec{}, fmt.Errorf("host path cannot be inside %s", managedDir)
		}
	}
	// Everything before the first placeholder component is operator-owned.
	// The resolved remainder lives inside a keyed entry, never above another cache.
	base, template := host, ""
	if i := strings.IndexByte(host, '{'); i != -1 {
		boundary := strings.LastIndexByte(host[:i], '/')
		base, template = host[:boundary], host[boundary+1:]
		if base == "" {
			return spec{}, fmt.Errorf("host path needs a static base directory before placeholders")
		}
	}
	return spec{root: filepath.Join(base, managedDir), template: template, target: target, readOnly: access == "ro"}, nil
}

func absolutePath(p string) bool {
	return path.IsAbs(p) && p != "/" && path.Clean(p) == p && !strings.ContainsAny(p, "\\\x00")
}

// parseSize uses binary units, like the agent's Git mirror size cap.
func parseSize(s string) (int64, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return 0, nil
	}
	number := strings.TrimRight(s, "abcdefghijklmnopqrstuvwxyz")
	unit := s[len(number):]
	var shift uint
	switch strings.TrimSuffix(strings.TrimSuffix(unit, "b"), "i") {
	case "":
	case "k":
		shift = 10
	case "m":
		shift = 20
	case "g":
		shift = 30
	case "t":
		shift = 40
	default:
		return 0, fmt.Errorf("unknown unit %q", unit)
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(number), 64)
	bytes := math.Ldexp(value, int(shift))
	if err != nil || !(bytes >= 1 && bytes < math.MaxInt64) {
		return 0, fmt.Errorf("expected a positive size in bytes or with a binary unit (e.g. 512m)")
	}
	return int64(bytes), nil
}
