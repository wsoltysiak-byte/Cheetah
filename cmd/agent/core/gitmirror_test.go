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
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/wsoltysiak-byte/cheetah/v3/agent/gitmirror"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/local"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types/mocks"
)

// runAgentApp parses fresh git mirror flags and runs action. Flag instances
// keep their parsed value, so each run needs new ones.
func runAgentApp(t *testing.T, action func(c *cli.Command) error) {
	t.Helper()
	app := &cli.Command{
		Name:   "cheetah-agent",
		Flags:  gitMirrorFlags(),
		Action: func(_ context.Context, c *cli.Command) error { return action(c) },
	}
	require.NoError(t, app.Run(t.Context(), []string{"cheetah-agent"}))
}

func TestGitMirrorFlags(t *testing.T) {
	t.Run("registered on the agent and disabled by default", func(t *testing.T) {
		app := GenApp(nil)
		app.Action = func(_ context.Context, c *cli.Command) error {
			assert.False(t, c.Bool("git-mirror"))
			assert.Empty(t, c.String("git-mirror-dir"))
			assert.Empty(t, c.String("git-mirror-max-size"))
			opts, err := gitMirrorRunnerOptions(c, local.New())
			assert.NoError(t, err)
			assert.Empty(t, opts)
			return nil
		}
		require.NoError(t, app.Run(t.Context(), []string{"cheetah-agent"}))
	})

	t.Run("disabled", func(t *testing.T) {
		runAgentApp(t, func(c *cli.Command) error {
			assert.False(t, c.Bool("git-mirror"))
			opts, err := gitMirrorRunnerOptions(c, local.New())
			assert.NoError(t, err)
			assert.Empty(t, opts)
			return nil
		})
	})

	t.Run("cheetah variables", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("CHEETAH_AGENT_GIT_MIRROR", "true")
		t.Setenv("CHEETAH_AGENT_GIT_MIRROR_DIR", dir)
		t.Setenv("CHEETAH_AGENT_GIT_MIRROR_MAX_SIZE", "20g")
		runAgentApp(t, func(c *cli.Command) error {
			assert.True(t, c.Bool("git-mirror"))
			cfg, err := gitMirrorConfig(c)
			assert.NoError(t, err)
			assert.Equal(t, gitmirror.Config{Dir: dir, MaxSize: 20 << 30}, cfg)
			return nil
		})
	})

	t.Run("legacy woodpecker variables", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("WOODPECKER_AGENT_GIT_MIRROR", "true")
		t.Setenv("WOODPECKER_AGENT_GIT_MIRROR_DIR", dir)
		t.Setenv("WOODPECKER_AGENT_GIT_MIRROR_MAX_SIZE", "500m")
		runAgentApp(t, func(c *cli.Command) error {
			assert.True(t, c.Bool("git-mirror"))
			cfg, err := gitMirrorConfig(c)
			assert.NoError(t, err)
			assert.Equal(t, gitmirror.Config{Dir: dir, MaxSize: 500 << 20}, cfg)
			return nil
		})
	})

	t.Run("default directory", func(t *testing.T) {
		cache := t.TempDir()
		t.Setenv("XDG_CACHE_HOME", cache)
		t.Setenv("HOME", cache)
		t.Setenv("LocalAppData", cache)
		runAgentApp(t, func(c *cli.Command) error {
			cfg, err := gitMirrorConfig(c)
			assert.NoError(t, err)
			userCache, err := os.UserCacheDir()
			require.NoError(t, err)
			assert.Equal(t, filepath.Join(userCache, "cheetah", "git-mirror"), cfg.Dir)
			assert.Zero(t, cfg.MaxSize)
			return nil
		})
	})

	t.Run("invalid size stops the agent", func(t *testing.T) {
		t.Setenv("CHEETAH_AGENT_GIT_MIRROR", "true")
		t.Setenv("CHEETAH_AGENT_GIT_MIRROR_MAX_SIZE", "lots")
		runAgentApp(t, func(c *cli.Command) error {
			_, err := gitMirrorRunnerOptions(c, local.New())
			assert.ErrorContains(t, err, "CHEETAH_AGENT_GIT_MIRROR_MAX_SIZE")
			return nil
		})
	})
}

func TestGitMirrorRunnerOptions(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := filepath.Join(t.TempDir(), "mirrors")
	t.Setenv("CHEETAH_AGENT_GIT_MIRROR", "true")
	t.Setenv("CHEETAH_AGENT_GIT_MIRROR_DIR", dir)

	runAgentApp(t, func(c *cli.Command) error {
		container := mocks.NewMockBackend(t)
		container.On("Name").Return("docker").Maybe()
		opts, err := gitMirrorRunnerOptions(c, container)
		assert.NoError(t, err)
		assert.Empty(t, opts, "container backends keep the clone plugin")
		assert.NoDirExists(t, dir)

		var backend types.Backend = local.New()
		opts, err = gitMirrorRunnerOptions(c, backend)
		assert.NoError(t, err)
		assert.Len(t, opts, 1)
		assert.DirExists(t, dir)
		return nil
	})
}
