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

package docker

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/mount"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/common/cache"
	backend_types "github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
)

const (
	cheetahCacheMountsEnv    = "CHEETAH_BACKEND_DOCKER_CACHE_MOUNTS"
	woodpeckerCacheMountsEnv = "WOODPECKER_BACKEND_DOCKER_CACHE_MOUNTS"
)

func clearCacheEnv(t *testing.T) {
	t.Helper()
	for _, env := range []string{
		cheetahCacheMountsEnv, woodpeckerCacheMountsEnv,
		"CHEETAH_CACHE_UNTRUSTED_MODE", "WOODPECKER_CACHE_UNTRUSTED_MODE",
		"CHEETAH_CACHE_MAX_SIZE", "WOODPECKER_CACHE_MAX_SIZE",
	} {
		t.Setenv(env, "")
		require.NoError(t, os.Unsetenv(env))
	}
}

func TestConfigFromCliCacheMounts(t *testing.T) {
	clearCacheEnv(t)
	spec := filepath.Join(t.TempDir(), "{repo_id}") + ":/cache"
	for _, tt := range []struct {
		name    string
		env     string
		args    []string
		wantErr string
	}{
		{name: "default"},
		{name: "cheetah env", env: cheetahCacheMountsEnv},
		{name: "woodpecker env", env: woodpeckerCacheMountsEnv},
		{name: "cli", args: []string{"--" + cacheMountsFlag, spec}},
		{name: "invalid mount", args: []string{"--" + cacheMountsFlag, "relative:/cache"}, wantErr: cacheMountsFlag},
		{name: "invalid mode", args: []string{"--cache-untrusted-mode=rw"}, wantErr: "cache-untrusted-mode"},
		{name: "invalid size", args: []string{"--cache-max-size=-5g"}, wantErr: "cache-max-size"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.env != "" {
				t.Setenv(tt.env, spec)
			}
			var conf config
			cmd := &cli.Command{
				Flags: append(freshFlags(t, Flags), cache.PolicyFlags()...),
				Action: func(_ context.Context, c *cli.Command) error {
					var err error
					conf, err = configFromCli(c)
					return err
				},
			}
			err := cmd.Run(t.Context(), append([]string{"agent"}, tt.args...))
			switch {
			case tt.wantErr != "":
				require.ErrorContains(t, err, tt.wantErr)
			case tt.env != "" || len(tt.args) != 0:
				require.NoError(t, err)
				require.NotNil(t, conf.cache)
			default:
				require.NoError(t, err)
				require.Nil(t, conf.cache)
			}
		})
	}
}

func TestLoadCacheMountsRequireLinuxDaemon(t *testing.T) {
	clearCacheEnv(t)
	srv := httptest.NewServer(&fakeDaemon{osType: osTypeWindows})
	t.Cleanup(srv.Close)
	host := "--backend-docker-host=tcp://" + srv.Listener.Addr().String()

	info, err := load(t, host)
	require.NoError(t, err)
	assert.Equal(t, "windows/amd64", info.Platform)

	_, err = load(t, host, "--"+cacheMountsFlag, t.TempDir()+":/cache")
	require.ErrorContains(t, err, "build cache mounts require a Linux Docker daemon")
}

func TestStartStepCacheMounts(t *testing.T) {
	for _, mode := range []string{"readonly", "isolated", "off", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			api := &fakeWorkflowAPI{}
			conf := config{volumes: []string{"/global:/global:ro"}}
			if mode != "disabled" {
				root := filepath.Join(t.TempDir(), "{repo_id}", "{trust}", "{arch}")
				var err error
				conf.cache, err = cache.New([]string{root + ":/cache/build:rw", root + ":/cache/other:ro"}, mode, "")
				require.NoError(t, err)
			}
			e := newWorkflowEngine(api, conf)
			e.info.Architecture = "aarch64"
			start := func(task string, identity *backend_types.CacheContext) []mount.Mount {
				volumes := []string{"workspace:/workspace", "sentinel"}
				step := &backend_types.Step{
					Name: "build", UUID: task, Image: "build:latest", Cache: identity,
					Volumes:     volumes[:1],
					Environment: map[string]string{"CI_REPO_ID": "17", "CI_REPO_TRUSTED": "true"},
				}
				require.NoError(t, e.StartStep(t.Context(), step, task))
				assert.Equal(t, []string{"workspace:/workspace", "sentinel"}, volumes)
				host := api.containerCreates[len(api.containerCreates)-1].HostConfig
				assert.Equal(t, []string{"workspace:/workspace", "/global:/global:ro"}, host.Binds)
				return host.Mounts
			}

			assert.Empty(t, start("spoofed", nil))
			assert.Empty(t, start("invalid", &backend_types.CacheContext{Trusted: true}))
			trusted := start("trusted", &backend_types.CacheContext{RepoID: 17, Trusted: true})
			if mode == "disabled" {
				assert.Empty(t, trusted)
				return
			}
			require.Len(t, trusted, 2)
			assert.Equal(t, mount.TypeBind, trusted[0].Type)
			assert.Equal(t, "/cache/build", trusted[0].Target)
			assert.False(t, trusted[0].ReadOnly)
			assert.True(t, strings.HasSuffix(trusted[0].Source, "/17/trusted/arm64"), trusted[0].Source)
			assert.DirExists(t, trusted[0].Source)
			assert.Equal(t, "/cache/other", trusted[1].Target)
			assert.True(t, trusted[1].ReadOnly)

			other := start("other-repo", &backend_types.CacheContext{RepoID: 42, Trusted: true})
			require.Len(t, other, 2)
			assert.NotEqual(t, trusted[0].Source, other[0].Source)
			assert.True(t, strings.HasSuffix(other[0].Source, "/42/trusted/arm64"), other[0].Source)

			untrusted := start("untrusted", &backend_types.CacheContext{RepoID: 17})
			if mode == "off" {
				assert.Empty(t, untrusted)
				return
			}
			require.Len(t, untrusted, 2)
			assert.True(t, untrusted[1].ReadOnly)
			if mode == "isolated" {
				assert.NotEqual(t, trusted[0].Source, untrusted[0].Source)
				assert.True(t, strings.HasSuffix(untrusted[0].Source, "/17/untrusted/arm64"), untrusted[0].Source)
				assert.False(t, untrusted[0].ReadOnly)
			} else {
				assert.Equal(t, trusted[0].Source, untrusted[0].Source)
				assert.True(t, untrusted[0].ReadOnly)
			}
		})
	}
}

func TestDestroyWorkflowCacheLease(t *testing.T) {
	for _, tt := range []struct {
		name       string
		removeErr  error
		keepLeased bool
	}{
		{name: "removed"},
		{name: "already gone", removeErr: errdefs.ErrNotFound},
		{name: "removal in progress", removeErr: errors.New("removal of container wp_build is already in progress"), keepLeased: true},
		{name: "not running", removeErr: errors.New("Container wp_build is not running"), keepLeased: true},
		{name: "daemon unreachable", removeErr: errors.New("connection refused"), keepLeased: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			manager, err := cache.New([]string{t.TempDir() + ":/cache"}, "readonly", "1")
			require.NoError(t, err)
			api := &fakeWorkflowAPI{removeStepErr: tt.removeErr}
			e := newWorkflowEngine(api, config{cache: manager})
			step := &backend_types.Step{Name: "build", UUID: "build", Cache: &backend_types.CacheContext{RepoID: 17, Trusted: true}}
			conf := workflowConfig()
			conf.Stages = []*backend_types.Stage{{Steps: []*backend_types.Step{step}}}
			ctx := t.Context()
			require.NoError(t, e.StartStep(ctx, step, "task"))
			require.Len(t, api.containerCreates[0].HostConfig.Mounts, 1)
			source := api.containerCreates[0].HostConfig.Mounts[0].Source
			file := filepath.Join(source, "artifact")
			require.NoError(t, os.WriteFile(file, []byte("cache payload"), 0o600))

			require.NoError(t, e.DestroyWorkflow(ctx, conf, "task"))
			if tt.keepLeased {
				assert.True(t, manager.HasLease("task"))
				assert.FileExists(t, file)

				api.removeStepErr = nil
				require.NoError(t, e.DestroyWorkflow(ctx, conf, "task"))
			}
			assert.False(t, manager.HasLease("task"))
			assert.NoDirExists(t, source, "over-cap cache is evicted once no container can use it")
		})
	}
}
