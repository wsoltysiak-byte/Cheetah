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

package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
)

const (
	trusted   = "trusted"
	untrusted = "untrusted"
)

// Mount is a resolved bind mount for one build cache directory.
type Mount struct {
	Source, Target string
	ReadOnly       bool
}

type key struct {
	repoID              int64
	trust, arch         string
	toolchain, lockfile string
}

var token = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

func (k key) build() (string, error) {
	if k.repoID <= 0 || (k.trust != trusted && k.trust != untrusted) {
		return "", fmt.Errorf("cache key requires a repository ID and trust namespace")
	}
	for _, field := range []struct{ name, value string }{
		{"arch", k.arch}, {"toolchain", k.toolchain}, {"lockfile", k.lockfile},
	} {
		if field.value == "" && field.name != "arch" {
			continue
		}
		if !token.MatchString(field.value) || strings.Contains(field.value, "..") {
			return "", fmt.Errorf("invalid cache %s %q: use a safe path component", field.name, field.value)
		}
	}
	return digest(strconv.FormatInt(k.repoID, 10), k.trust, k.arch, k.toolchain, k.lockfile), nil
}

func digest(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

type entryRef struct {
	root, name string
}

type resolvedMount struct {
	Mount
	entryRef
	relative string
}

func (m *Manager) resolve(step *types.Step, arch string) ([]resolvedMount, error) {
	// Older servers don't send cache metadata. Do not route those workflows
	// using CI_* variables: those can be supplied by pipeline configuration.
	if m == nil || step.Cache == nil || step.Cache.RepoID <= 0 {
		return nil, nil
	}
	namespace, forceReadOnly := trusted, false
	if !step.Cache.Trusted {
		switch m.mode {
		case off:
			return nil, nil
		case isolated:
			namespace = untrusted
		case readonly:
			forceReadOnly = true
		}
	}
	if arch == "" {
		arch = runtime.GOARCH
	}

	mounts := make([]resolvedMount, 0, len(m.specs))
	for _, s := range m.specs {
		k := key{repoID: step.Cache.RepoID, trust: namespace, arch: arch}
		if strings.Contains(s.template, "{toolchain}") {
			k.toolchain = step.Environment["CI_CACHE_TOOLCHAIN"]
		}
		if strings.Contains(s.template, "{lockfile}") {
			k.lockfile = step.Environment["CI_CACHE_LOCKFILE"]
		}
		id, err := k.build()
		if err != nil {
			return nil, err
		}
		tail := strings.NewReplacer(
			"{repo_id}", strconv.FormatInt(k.repoID, 10),
			"{trust}", k.trust,
			"{arch}", k.arch,
			"{toolchain}", optional(k.toolchain),
			"{lockfile}", optional(k.lockfile),
		).Replace(s.template)
		// Key every mount even if the template already contains repo_id/trust:
		// concatenated or omitted placeholders cannot alias another namespace.
		name := digest(s.template, s.target, id)
		relative := filepath.Join(name, "data", tail)
		mounts = append(mounts, resolvedMount{
			Mount:    Mount{Source: filepath.Join(s.root, relative), Target: s.target, ReadOnly: s.readOnly || forceReadOnly},
			entryRef: entryRef{root: s.root, name: name},
			relative: relative,
		})
	}
	return mounts, nil
}

func optional(value string) string {
	if value == "" {
		return "default"
	}
	return value
}
