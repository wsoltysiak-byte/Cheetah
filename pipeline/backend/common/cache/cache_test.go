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

//go:build linux || darwin

package cache

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
)

func newManager(t *testing.T, mode, maxSize string, mounts ...string) *Manager {
	t.Helper()
	m, err := New(mounts, mode, maxSize)
	require.NoError(t, err)
	require.NotNil(t, m)
	return m
}

func cacheStep(repoID int64, trusted bool) *types.Step {
	return &types.Step{Cache: &types.CacheContext{RepoID: repoID, Trusted: trusted}, Environment: map[string]string{}}
}

func acquireOne(t *testing.T, m *Manager, task string, step *types.Step) Mount {
	t.Helper()
	mounts, err := m.Acquire(task, step, "amd64")
	require.NoError(t, err)
	require.Len(t, mounts, 1)
	return mounts[0]
}

// isWithin reports whether path is dir or below it.
func isWithin(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

func TestNewValidation(t *testing.T) {
	m, err := New(nil, "", "")
	assert.NoError(t, err)
	assert.Nil(t, m, "no mounts disables caching")

	_, err = New(nil, "writable", "")
	assert.ErrorContains(t, err, `invalid cache-untrusted-mode "writable"`)
	_, err = New(nil, readonly, "lots")
	assert.ErrorContains(t, err, `invalid cache-max-size "lots"`)
	_, err = New(nil, readonly, "0")
	assert.ErrorContains(t, err, "positive size")

	for _, spec := range []string{
		"/cache",
		"cache:/root/.cache",
		"/cache:root/.cache",
		"/cache/../etc:/root/.cache",
		"/cache/./x:/root/.cache",
		"/:/root/.cache",
		"/cache:/",
		"/cache:/root/.cache:rx",
		"/cache\\x:/root/.cache",
		"/cache/\x00:/root/.cache",
		"/cache/{repo}:/root/.cache",
		"/cache/{repo_id:/root/.cache",
		"/{repo_id}:/root/.cache",
		"/cache:/root/{repo_id}",
		"/cache/.cheetah-cache-v1/x:/root/.cache",
	} {
		_, err := New([]string{spec}, readonly, "")
		assert.Error(t, err, spec)
	}
	_, err = New([]string{"/a:/root/.cache", "/b:/root/.cache:ro"}, readonly, "")
	assert.ErrorContains(t, err, "duplicate cache mount target")
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{"": 0, "512": 512, "512m": 512 << 20, "50g": 50 << 30, "1.5GiB": 3 << 29, "2T": 2 << 40} {
		got, err := parseSize(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{"-1g", "1x", "g", "NaN", "100000000t"} {
		_, err := parseSize(in)
		assert.Error(t, err, in)
	}
}

func TestReposNeverShareDirectories(t *testing.T) {
	base := t.TempDir()
	for _, spec := range []string{
		base + ":/root/.cache",                      // no placeholder: scoped automatically
		base + "/{repo_id}/go:/root/go",             // repo placeholder
		base + "/shared-{arch}:/root/.cache/ccache", // only a non-repo placeholder
	} {
		m := newManager(t, readonly, "", spec)
		one := acquireOne(t, m, "task-1", cacheStep(1, true))
		two := acquireOne(t, m, "task-2", cacheStep(2, true))
		assert.NotEqual(t, one.Source, two.Source, spec)
		assert.False(t, isWithin(one.Source, two.Source) || isWithin(two.Source, one.Source), spec)
		assert.True(t, isWithin(one.Source, base), spec)
		assert.DirExists(t, one.Source)

		require.NoError(t, os.WriteFile(filepath.Join(one.Source, "secret"), []byte("repo 1"), 0o600))
		assert.NoFileExists(t, filepath.Join(two.Source, "secret"))
	}

	// Repo IDs that concatenate to the same text still get different entries.
	m := newManager(t, readonly, "", base+"/{repo_id}{trust}:/root/.cache")
	assert.NotEqual(t, acquireOne(t, m, "a", cacheStep(1, true)).Source, acquireOne(t, m, "b", cacheStep(11, true)).Source)
}

func TestPlaceholdersAreSanitized(t *testing.T) {
	base := t.TempDir()
	m := newManager(t, readonly, "", base+"/{repo_id}/{toolchain}/{lockfile}:/root/.cache")

	step := cacheStep(7, true)
	mount := acquireOne(t, m, "task", step)
	assert.True(t, strings.HasSuffix(mount.Source, "/data/7/default/default"), mount.Source)

	step.Environment["CI_CACHE_TOOLCHAIN"] = "go1.24"
	step.Environment["CI_CACHE_LOCKFILE"] = "3f2a9c"
	mount = acquireOne(t, m, "task", step)
	assert.True(t, strings.HasSuffix(mount.Source, "/data/7/go1.24/3f2a9c"), mount.Source)

	for _, value := range []string{"..", "../../etc", "a/b", `a\b`, "a\x00b", ".hidden", strings.Repeat("x", 129)} {
		step.Environment["CI_CACHE_TOOLCHAIN"] = value
		_, err := m.Acquire("task", step, "amd64")
		assert.ErrorContains(t, err, "invalid cache toolchain", value)
	}

	// Values that are not used by the mount spec do not matter.
	plain := newManager(t, readonly, "", base+"/plain:/root/.cache")
	_, err := plain.Acquire("task", step, "amd64")
	assert.NoError(t, err)

	_, err = plain.Acquire("task", cacheStep(7, true), "../amd64")
	assert.ErrorContains(t, err, "invalid cache arch")
}

func TestCacheKeyComposition(t *testing.T) {
	base := key{repoID: 1, trust: trusted, arch: "amd64"}
	baseKey, err := base.build()
	require.NoError(t, err)

	variants := []key{
		{repoID: 2, trust: trusted, arch: "amd64"},
		{repoID: 1, trust: untrusted, arch: "amd64"},
		{repoID: 1, trust: trusted, arch: "arm64"},
		{repoID: 1, trust: trusted, arch: "amd64", toolchain: "go1.24"},
		{repoID: 1, trust: trusted, arch: "amd64", lockfile: "abc"},
		// field values cannot be shifted between fields
		{repoID: 1, trust: trusted, arch: "amd64", toolchain: "abc"},
	}
	seen := map[string]key{baseKey: base}
	for _, k := range variants {
		got, err := k.build()
		require.NoError(t, err)
		prev, dup := seen[got]
		assert.False(t, dup, "%+v collides with %+v", k, prev)
		seen[got] = k
	}

	again, err := base.build()
	require.NoError(t, err)
	assert.Equal(t, baseKey, again, "keys are stable")

	for _, k := range []key{
		{trust: trusted, arch: "amd64"},
		{repoID: 1, trust: "maybe", arch: "amd64"},
		{repoID: 1, trust: trusted},
	} {
		_, err := k.build()
		assert.Error(t, err, "%+v", k)
	}
}

func TestUntrustedRunsCannotWriteTrustedCache(t *testing.T) {
	base := t.TempDir()
	spec := base + "/{repo_id}:/root/.cache"

	t.Run("readonly", func(t *testing.T) {
		m := newManager(t, readonly, "", spec)
		trustedMount := acquireOne(t, m, "trusted", cacheStep(1, true))
		untrustedMount := acquireOne(t, m, "untrusted", cacheStep(1, false))
		assert.False(t, trustedMount.ReadOnly)
		assert.True(t, untrustedMount.ReadOnly)
		assert.Equal(t, trustedMount.Source, untrustedMount.Source, "untrusted runs read the trusted cache")
	})

	t.Run("isolated", func(t *testing.T) {
		m := newManager(t, isolated, "", spec)
		trustedMount := acquireOne(t, m, "trusted", cacheStep(1, true))
		untrustedMount := acquireOne(t, m, "untrusted", cacheStep(1, false))
		assert.False(t, untrustedMount.ReadOnly)
		assert.False(t, isWithin(untrustedMount.Source, trustedMount.Source) || isWithin(trustedMount.Source, untrustedMount.Source))

		require.NoError(t, os.WriteFile(filepath.Join(untrustedMount.Source, "poison"), nil, 0o600))
		assert.NoFileExists(t, filepath.Join(trustedMount.Source, "poison"))
	})

	t.Run("off", func(t *testing.T) {
		m := newManager(t, off, "", spec)
		mounts, err := m.Acquire("untrusted", cacheStep(1, false), "amd64")
		require.NoError(t, err)
		assert.Empty(t, mounts)
		assert.False(t, m.HasLease("untrusted"))
		assert.Len(t, must(m.Acquire("trusted", cacheStep(1, true), "amd64")), 1)
	})

	t.Run("operator read-only mounts stay read-only for trusted runs", func(t *testing.T) {
		m := newManager(t, isolated, "", base+"/ro:/root/.cache:ro")
		assert.True(t, acquireOne(t, m, "trusted", cacheStep(1, true)).ReadOnly)
	})
}

func must(mounts []Mount, err error) []Mount {
	if err != nil {
		panic(err)
	}
	return mounts
}

func TestTrustComesOnlyFromServerMetadata(t *testing.T) {
	m := newManager(t, readonly, "", t.TempDir()+":/root/.cache")

	// Without server cache metadata, pipeline-controlled variables are not trusted.
	spoofed := &types.Step{Environment: map[string]string{"CI_REPO_ID": "1", "CI_REPO_TRUSTED": "true"}}
	mounts, err := m.Acquire("task", spoofed, "amd64")
	require.NoError(t, err)
	assert.Empty(t, mounts)

	spoofed.Cache = &types.CacheContext{RepoID: 1, Trusted: false}
	assert.True(t, acquireOne(t, m, "task", spoofed).ReadOnly)

	var disabled *Manager
	mounts, err = disabled.Acquire("task", cacheStep(1, true), "amd64")
	assert.NoError(t, err)
	assert.Empty(t, mounts)
	assert.False(t, disabled.HasLease("task"))
	assert.NoError(t, disabled.Release("task"))
}

func writeCache(t *testing.T, mount Mount, size int) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(mount.Source, "blob"), make([]byte, size), 0o600))
}

func TestEvictionKeepsActiveAndRecentEntries(t *testing.T) {
	base := t.TempDir()
	m := newManager(t, readonly, "1300", base+"/{repo_id}:/root/.cache")
	clock := time.Unix(1_700_000_000, 0)
	m.now = func() time.Time { return clock }

	oldest := acquireOne(t, m, "old", cacheStep(1, true))
	writeCache(t, oldest, 600)
	require.NoError(t, m.Release("old"))
	assert.False(t, m.HasLease("old"))

	clock = clock.Add(time.Minute)
	active := acquireOne(t, m, "active", cacheStep(2, true))
	writeCache(t, active, 600)

	clock = clock.Add(time.Minute)
	recent := acquireOne(t, m, "recent", cacheStep(3, true))
	writeCache(t, recent, 600)
	// The idle entry of repo 1 is the least recently used one; the leased entry
	// of repo 2 is older than repo 3 but must survive because it is in use.
	require.NoError(t, os.Chtimes(filepath.Join(filepath.Dir(filepath.Dir(active.Source)), usedFile), clock.Add(-time.Hour), clock.Add(-time.Hour)))
	require.NoError(t, m.Release("recent"))

	assert.NoDirExists(t, oldest.Source)
	assert.DirExists(t, active.Source)
	assert.DirExists(t, recent.Source)
	assert.True(t, m.HasLease("active"))

	// Once the active workflow ends and the cap is exceeded, the least recently used idle entry goes.
	clock = clock.Add(time.Minute)
	m.limit = 700
	require.NoError(t, m.Release("active"))
	assert.NoDirExists(t, recent.Source)
	assert.DirExists(t, active.Source)

	entries, err := os.ReadDir(filepath.Join(base, managedDir))
	require.NoError(t, err)
	for _, e := range entries {
		assert.False(t, strings.HasPrefix(e.Name(), evictPrefix), "eviction leftovers are removed")
	}
}

func TestEvictionIgnoresStaleLeases(t *testing.T) {
	base := t.TempDir()
	m := newManager(t, readonly, "100", base+":/root/.cache")
	clock := time.Unix(1_700_000_000, 0)
	m.now = func() time.Time { return clock }

	crashed := acquireOne(t, m, "crashed", cacheStep(1, true))
	writeCache(t, crashed, 600)
	m.tasks = nil // the agent that leased it died

	clock = clock.Add(leaseTTL + time.Hour)
	other := acquireOne(t, m, "other", cacheStep(2, true))
	require.NoError(t, m.Release("other"))
	assert.NoDirExists(t, crashed.Source)
	assert.DirExists(t, filepath.Dir(other.Source))
}

func TestEvictionRemovesReadOnlyTrees(t *testing.T) {
	m := newManager(t, readonly, "1", t.TempDir()+":/root/go")
	clock := time.Unix(1_700_000_000, 0)
	m.now = func() time.Time { return clock }

	mount := acquireOne(t, m, "task", cacheStep(1, true))
	modDir := filepath.Join(mount.Source, "pkg", "mod")
	require.NoError(t, os.MkdirAll(modDir, 0o755))
	writeCache(t, Mount{Source: modDir}, 10)
	require.NoError(t, os.Chmod(modDir, 0o555)) // like the Go module cache
	require.NoError(t, m.Release("task"))
	assert.NoDirExists(t, mount.Source)
}

func TestFromCLI(t *testing.T) {
	run := func(env map[string]string, args ...string) (*Manager, error) {
		for _, name := range []string{"CHEETAH_CACHE_UNTRUSTED_MODE", "WOODPECKER_CACHE_UNTRUSTED_MODE", "CHEETAH_CACHE_MAX_SIZE", "WOODPECKER_CACHE_MAX_SIZE"} {
			t.Setenv(name, "")
			require.NoError(t, os.Unsetenv(name))
		}
		for k, v := range env {
			t.Setenv(k, v)
		}
		var m *Manager
		cmd := &cli.Command{
			Flags: append(PolicyFlags(), &cli.StringSliceFlag{Name: "mounts"}),
			Action: func(_ context.Context, c *cli.Command) (err error) {
				m, err = FromCLI(c, "mounts")
				return err
			},
		}
		err := cmd.Run(t.Context(), append([]string{"test"}, args...))
		return m, err
	}

	m, err := run(nil)
	assert.NoError(t, err)
	assert.Nil(t, m)

	m, err = run(map[string]string{"WOODPECKER_CACHE_UNTRUSTED_MODE": "isolated", "WOODPECKER_CACHE_MAX_SIZE": "1g"}, "--mounts", "/cache:/root/.cache")
	require.NoError(t, err)
	assert.Equal(t, isolated, m.mode)
	assert.Equal(t, int64(1<<30), m.limit)

	m, err = run(map[string]string{"CHEETAH_CACHE_UNTRUSTED_MODE": "off", "WOODPECKER_CACHE_UNTRUSTED_MODE": "isolated"}, "--mounts", "/cache:/root/.cache")
	require.NoError(t, err)
	assert.Equal(t, off, m.mode, "CHEETAH_* takes precedence")

	m, err = run(nil, "--mounts", "/cache:/root/.cache")
	require.NoError(t, err)
	assert.Equal(t, readonly, m.mode, "readonly is the default")

	_, err = run(map[string]string{"CHEETAH_CACHE_UNTRUSTED_MODE": "public"})
	assert.ErrorContains(t, err, `invalid cache-untrusted-mode "public"`)
	_, err = run(map[string]string{"CHEETAH_CACHE_UNTRUSTED_MODE": ""})
	assert.ErrorContains(t, err, "cache-untrusted-mode must be")
	_, err = run(map[string]string{"CHEETAH_CACHE_MAX_SIZE": "big"})
	assert.ErrorContains(t, err, "invalid cache-max-size")
	_, err = run(nil, "--mounts", "/cache/{nope}:/x")
	assert.ErrorContains(t, err, "configure mounts")
}
