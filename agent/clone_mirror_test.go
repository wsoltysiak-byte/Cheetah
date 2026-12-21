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

package agent

import (
	"bytes"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wsoltysiak-byte/cheetah/v3/agent/gitmirror"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/local"
	backend_types "github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types/mocks"
	"github.com/wsoltysiak-byte/cheetah/v3/rpc"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/constant"
)

// fakePluginGit stands in for plugin-git: a plain fetch of the pipeline commit.
const fakePluginGit = `#!/bin/sh
set -e
git init -q
git fetch -q "$CI_REPO_CLONE_URL" "$CI_COMMIT_SHA"
git checkout -q --detach FETCH_HEAD
echo fallback-clone
`

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

type mirrorTestEnv struct {
	backend  backend_types.Backend
	host     backend_types.HostWorkspaceProvider
	mirror   *gitmirror.Manager
	upstream string
	commit   string
}

func newMirrorTestEnv(t *testing.T) *mirrorTestEnv {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake plugin-git is a shell script")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "plugin-git"), []byte(fakePluginGit), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	upstream := filepath.Join(t.TempDir(), "repo.git")
	work := t.TempDir()
	runGit(t, "", "init", "--quiet", "--bare", upstream)
	runGit(t, work, "init", "--quiet")
	require.NoError(t, os.WriteFile(filepath.Join(work, "README.md"), []byte("hello"), 0o644))
	runGit(t, work, "add", "README.md")
	runGit(t, work, "commit", "--quiet", "-m", "init")
	runGit(t, work, "push", "--quiet", upstream, "HEAD:refs/heads/main")

	engine := local.New()
	_, err := engine.Load(t.Context())
	require.NoError(t, err)
	mirror, err := gitmirror.New(gitmirror.Config{Dir: t.TempDir()})
	require.NoError(t, err)

	host, ok := engine.(backend_types.HostWorkspaceProvider)
	require.True(t, ok, "the local backend must provide a host workspace")
	runner := NewRunner(nil, rpc.Filter{}, "host", 1, &State{}, engine, WithGitMirror(mirror))
	return &mirrorTestEnv{
		backend:  runner.backend,
		host:     host,
		mirror:   mirror,
		upstream: upstream,
		commit:   runGit(t, work, "rev-parse", "HEAD"),
	}
}

func (e *mirrorTestEnv) cloneStep(extra map[string]string) *backend_types.Step {
	env := map[string]string{
		"CI_FORGE_URL":      "https://forge.example.com",
		"CI_REPO_ID":        "1",
		"CI_REPO_CLONE_URL": e.upstream,
		"CI_COMMIT_SHA":     e.commit,
		"CI_COMMIT_BRANCH":  "main",
		"CI_PIPELINE_EVENT": "push",
		"PLUGIN_DEPTH":      "0",
	}
	maps.Copy(env, extra)
	return &backend_types.Step{
		Name:        "clone",
		UUID:        "clone-step",
		Type:        backend_types.StepTypeClone,
		Image:       constant.DefaultClonePlugin,
		Environment: env,
	}
}

// runClone runs a clone step in a new workflow and returns its output and
// the commit checked out in the workspace.
func (e *mirrorTestEnv) runClone(t *testing.T, step *backend_types.Step) (string, string) {
	t.Helper()
	ctx := t.Context()
	task := t.Name()
	require.NoError(t, e.backend.SetupWorkflow(ctx, &backend_types.Config{}, task))
	defer func() { assert.NoError(t, e.backend.DestroyWorkflow(ctx, &backend_types.Config{}, task)) }()

	require.NoError(t, e.backend.StartStep(ctx, step, task))
	logs, err := e.backend.TailStep(ctx, step, task)
	require.NoError(t, err)
	var out bytes.Buffer
	_, err = io.Copy(&out, logs)
	require.NoError(t, err)
	state, err := e.backend.WaitStep(ctx, step, task)
	require.NoError(t, err)
	require.NoError(t, e.backend.DestroyStep(ctx, step, task))
	require.Equal(t, 0, state.ExitCode, out.String())

	ws, err := e.host.HostWorkspace(task)
	require.NoError(t, err)
	return out.String(), runGit(t, ws, "rev-parse", "HEAD")
}

func TestGitMirrorServesLocalCloneSteps(t *testing.T) {
	e := newMirrorTestEnv(t)

	out, head := e.runClone(t, e.cloneStep(nil))
	assert.Equal(t, e.commit, head)
	assert.Contains(t, out, "from cold mirror")
	assert.NotContains(t, out, "fallback-clone")

	// the mirror outlives DestroyWorkflow and serves the next workflow warm
	out, head = e.runClone(t, e.cloneStep(nil))
	assert.Equal(t, e.commit, head)
	assert.Contains(t, out, "from warm mirror")
}

func TestGitMirrorFallsBackToClonePlugin(t *testing.T) {
	e := newMirrorTestEnv(t)

	t.Run("unsupported setting", func(t *testing.T) {
		out, head := e.runClone(t, e.cloneStep(map[string]string{"PLUGIN_SPARSE": "docs"}))
		assert.Equal(t, e.commit, head)
		assert.Contains(t, out, "fallback-clone")
		assert.NotContains(t, out, "git mirror")
	})

	t.Run("corrupt mirror", func(t *testing.T) {
		_, _ = e.runClone(t, e.cloneStep(nil))
		mirror := filepath.Join(e.mirror.Dir(), gitmirror.Key("https://forge.example.com", "1", e.upstream))
		require.NoError(t, filepath.WalkDir(filepath.Join(mirror, "objects"), func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() || strings.HasSuffix(path, ".idx") || filepath.Base(filepath.Dir(path)) == "info" {
				return err
			}
			require.NoError(t, os.Chmod(path, 0o600))
			return os.WriteFile(path, []byte("corrupt"), 0o600)
		}))

		out, head := e.runClone(t, e.cloneStep(nil))
		assert.Equal(t, e.commit, head)
		assert.Contains(t, out, "falling back to the clone plugin")
		assert.Contains(t, out, "fallback-clone")

		out, head = e.runClone(t, e.cloneStep(nil))
		assert.Equal(t, e.commit, head)
		assert.Contains(t, out, "from cold mirror", "the corrupt mirror is recreated")
	})
}

func TestWithGitMirrorNeedsHostWorkspace(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	mirror, err := gitmirror.New(gitmirror.Config{Dir: t.TempDir()})
	require.NoError(t, err)

	container := mocks.NewMockBackend(t)
	runner := NewRunner(nil, rpc.Filter{}, "host", 1, &State{}, container, WithGitMirror(mirror))
	assert.Same(t, container, runner.backend, "backends without host workspace keep the clone plugin")

	runner = NewRunner(nil, rpc.Filter{}, "host", 1, &State{}, local.New(), WithGitMirror(nil))
	_, wrapped := runner.backend.(*gitMirrorBackend)
	assert.False(t, wrapped)

	runner = NewRunner(nil, rpc.Filter{}, "host", 1, &State{}, local.New(), WithGitMirror(mirror))
	_, wrapped = runner.backend.(*gitMirrorBackend)
	assert.True(t, wrapped)
}
