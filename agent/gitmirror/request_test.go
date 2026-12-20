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

package gitmirror

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{
		"":        0,
		"1024":    1024,
		"500m":    500 << 20,
		"20g":     20 << 30,
		"20G":     20 << 30,
		"1.5GiB":  3 << 29,
		"2 tb":    2 << 40,
		"64k":     64 << 10,
		" 10mb  ": 10 << 20,
	} {
		got, err := ParseSize(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{"abc", "10x", "-1g", "g", "1e30t"} {
		_, err := ParseSize(in)
		assert.Error(t, err, in)
	}
}

func TestIsGitPluginImage(t *testing.T) {
	assert.True(t, IsGitPluginImage("docker.io/woodpeckerci/plugin-git:2.12.1"))
	assert.True(t, IsGitPluginImage("plugin-git"))
	assert.True(t, IsGitPluginImage("registry:5000/mirror/plugin-git@sha256:abc"))
	assert.False(t, IsGitPluginImage("alpine/git"))
	assert.False(t, IsGitPluginImage("example.com/plugin-git-fork:1"))
}

func TestRequestFromEnvironment(t *testing.T) {
	sha := strings.Repeat("a", 40)
	base := func() map[string]string {
		return map[string]string{
			"CI_FORGE_URL":           "https://github.com",
			"CI_REPO_ID":             "7",
			"CI_REPO_CLONE_URL":      "https://github.com/o/r.git",
			"CI_COMMIT_SHA":          sha,
			"CI_COMMIT_REF":          "refs/pull/3/head",
			"CI_COMMIT_BRANCH":       "feature",
			"CI_REPO_DEFAULT_BRANCH": "main",
			"CI_PIPELINE_EVENT":      "push",
			"CI_NETRC_MACHINE":       "github.com",
			"CI_NETRC_USERNAME":      "user",
			"CI_NETRC_PASSWORD":      "pass",
			"PLUGIN_DEPTH":           "0",
			"HTTPS_PROXY":            "http://proxy:3128",
		}
	}

	t.Run("default clone step", func(t *testing.T) {
		req, err := RequestFromEnvironment(base())
		require.NoError(t, err)
		assert.Equal(t, Request{
			Forge:        "https://github.com",
			RepoID:       "7",
			Remote:       "https://github.com/o/r.git",
			Commit:       sha,
			CommitRef:    "refs/pull/3/head",
			Branch:       "feature",
			Depth:        1, // partial clone by default
			Submodules:   true,
			LFS:          true,
			ObjectFormat: "sha1",
			Machine:      "github.com",
			Username:     "user",
			Password:     "pass",
			Env:          []string{"HTTPS_PROXY=http://proxy:3128"},
		}, req)
	})

	t.Run("tag event fetches tags with full depth", func(t *testing.T) {
		env := base()
		env["CI_PIPELINE_EVENT"] = "tag"
		req, err := RequestFromEnvironment(env)
		require.NoError(t, err)
		assert.True(t, req.Tags)
		assert.Equal(t, 0, req.Depth)
	})

	t.Run("explicit settings", func(t *testing.T) {
		env := base()
		env["PLUGIN_PARTIAL"] = "false"
		env["PLUGIN_DEPTH"] = "50"
		env["PLUGIN_RECURSIVE"] = "false"
		env["PLUGIN_LFS"] = "false"
		env["PLUGIN_REF"] = "refs/heads/main"
		env["PLUGIN_BRANCH"] = "main"
		env["CI_COMMIT_SHA"] = strings.Repeat("b", 64)
		req, err := RequestFromEnvironment(env)
		require.NoError(t, err)
		assert.Equal(t, 50, req.Depth)
		assert.False(t, req.Submodules)
		assert.False(t, req.LFS)
		assert.Equal(t, "refs/heads/main", req.Ref)
		assert.Equal(t, "main", req.Branch)
		assert.Equal(t, "sha256", req.ObjectFormat)
	})

	for key, value := range map[string]string{
		"PLUGIN_SPARSE":             "src",
		"PLUGIN_USE_SSH":            "true",
		"PLUGIN_SKIP_VERIFY":        "true",
		"PLUGIN_MERGE_PULL_REQUEST": "true",
		"PLUGIN_DEPTH":              "-1",
		"PLUGIN_TAGS":               "maybe",
		"PLUGIN_OBJECT_FORMAT":      "md5",
	} {
		t.Run("unsupported "+key, func(t *testing.T) {
			env := base()
			env[key] = value
			_, err := RequestFromEnvironment(env)
			assert.ErrorIs(t, err, ErrUnsupported)
		})
	}
}
