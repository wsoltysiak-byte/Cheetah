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

package core

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/rs/zerolog/log"
	"github.com/urfave/cli/v3"

	"github.com/wsoltysiak-byte/cheetah/v3/agent"
	"github.com/wsoltysiak-byte/cheetah/v3/agent/gitmirror"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
)

// gitMirrorConfig reads the git mirror flags.
func gitMirrorConfig(c *cli.Command) (gitmirror.Config, error) {
	maxSize, err := gitmirror.ParseSize(c.String("git-mirror-max-size"))
	if err != nil {
		return gitmirror.Config{}, fmt.Errorf("CHEETAH_AGENT_GIT_MIRROR_MAX_SIZE: %w", err)
	}
	dir := c.String("git-mirror-dir")
	if dir == "" {
		cacheDir, err := os.UserCacheDir()
		if err != nil {
			return gitmirror.Config{}, fmt.Errorf("CHEETAH_AGENT_GIT_MIRROR_DIR is not set and there is no user cache directory: %w", err)
		}
		dir = filepath.Join(cacheDir, "cheetah", "git-mirror")
	}
	return gitmirror.Config{Dir: dir, MaxSize: maxSize}, nil
}

// gitMirrorRunnerOptions sets up the git mirror when enabled. Invalid flags
// stop the agent; a mirror that cannot start only disables the feature, as
// clones then run through the clone plugin as usual.
func gitMirrorRunnerOptions(c *cli.Command, backend types.Backend) ([]agent.RunnerOption, error) {
	if !c.Bool("git-mirror") {
		return nil, nil
	}
	cfg, err := gitMirrorConfig(c)
	if err != nil {
		return nil, err
	}
	if _, ok := backend.(types.HostWorkspaceProvider); !ok {
		log.Warn().Str("backend", backend.Name()).Msg("git mirror is only supported by the local backend, clone steps use the clone plugin")
		return nil, nil
	}
	mirror, err := gitmirror.New(cfg)
	if err != nil {
		log.Error().Err(err).Msg("git mirror disabled, clone steps use the clone plugin")
		return nil, nil
	}
	log.Info().Str("dir", mirror.Dir()).Int64("max_size", cfg.MaxSize).Msg("git mirror enabled")
	return []agent.RunnerOption{agent.WithGitMirror(mirror)}, nil
}
