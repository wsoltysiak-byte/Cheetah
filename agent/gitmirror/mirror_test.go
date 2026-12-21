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
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io/fs"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fixture is an upstream bare repository with a work tree to commit from.
type fixture struct {
	t    *testing.T
	bare string
	work string
	n    int
}

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

func testGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(gitEnv(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

func newFixture(t *testing.T, root, name string) *fixture {
	t.Helper()
	requireGit(t)
	f := &fixture{t: t, bare: filepath.Join(root, name+".git"), work: filepath.Join(t.TempDir(), name)}
	testGit(t, "", "init", "--quiet", "--bare", "--initial-branch=main", f.bare)
	testGit(t, "", "init", "--quiet", "--initial-branch=main", f.work)
	testGit(t, f.work, "remote", "add", "origin", f.bare)
	return f
}

// commit writes a file, commits and pushes it to main, returning the SHA.
func (f *fixture) commit(file, content string) string {
	f.t.Helper()
	f.n++
	path := filepath.Join(f.work, file)
	require.NoError(f.t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(f.t, os.WriteFile(path, []byte(content), 0o644))
	testGit(f.t, f.work, "add", "--all")
	testGit(f.t, f.work, "commit", "--quiet", "-m", "commit "+strconv.Itoa(f.n))
	testGit(f.t, f.work, "push", "--quiet", "--force", "origin", "main")
	return testGit(f.t, f.work, "rev-parse", "HEAD")
}

func newManager(t *testing.T, dir string, maxSize int64) *Manager {
	t.Helper()
	m, err := New(Config{Dir: dir, MaxSize: maxSize})
	require.NoError(t, err)
	return m
}

func request(f *fixture, commit string) Request {
	return Request{
		Forge:        "https://forge.example.com",
		RepoID:       filepath.Base(f.bare),
		Remote:       f.bare,
		Commit:       commit,
		Branch:       "main",
		ObjectFormat: "sha1",
		Workspace:    f.t.TempDir(),
	}
}

func head(t *testing.T, ws string) string {
	t.Helper()
	return testGit(t, ws, "rev-parse", "HEAD")
}

func hasObject(dir, sha string) bool {
	cmd := exec.Command("git", "cat-file", "-e", sha)
	cmd.Dir = dir
	cmd.Env = gitEnv()
	return cmd.Run() == nil
}

func TestColdThenWarmCheckout(t *testing.T) {
	f := newFixture(t, t.TempDir(), "repo")
	first := f.commit("README.md", "hello")
	m := newManager(t, t.TempDir(), 0)

	var out bytes.Buffer
	cold := request(f, first)
	res, err := m.Checkout(t.Context(), cold, &out)
	require.NoError(t, err)
	assert.True(t, res.Cold)
	assert.True(t, res.Fetched)
	assert.Equal(t, first, head(t, cold.Workspace))
	assert.Contains(t, out.String(), "cold")
	content, err := os.ReadFile(filepath.Join(cold.Workspace, "README.md"))
	require.NoError(t, err)
	assert.Equal(t, "hello", string(content))
	assert.Equal(t, "main", testGit(t, cold.Workspace, "branch", "--show-current"))
	assert.Equal(t, f.bare, testGit(t, cold.Workspace, "remote", "get-url", "origin"))
	assert.NoFileExists(t, filepath.Join(cold.Workspace, ".git", "objects", "info", "alternates"))

	warm := request(f, first)
	start := time.Now()
	res, err = m.Checkout(t.Context(), warm, nil)
	require.NoError(t, err)
	t.Logf("warm checkout took %s", time.Since(start))
	assert.False(t, res.Cold)
	assert.False(t, res.Fetched, "a known commit must not contact upstream")
	assert.Equal(t, first, head(t, warm.Workspace))

	second := f.commit("README.md", "hello again")
	next := request(f, second)
	res, err = m.Checkout(t.Context(), next, nil)
	require.NoError(t, err)
	assert.False(t, res.Cold)
	assert.True(t, res.Fetched)
	assert.Equal(t, second, head(t, next.Workspace))
}

func TestCrossRepoIsolation(t *testing.T) {
	upstreams := t.TempDir()
	x := newFixture(t, upstreams, "x")
	y := newFixture(t, upstreams, "y")
	xCommit := x.commit("x.txt", "secret of x")
	yCommit := y.commit("y.txt", "content of y")
	m := newManager(t, t.TempDir(), 0)

	xReq := request(x, xCommit)
	_, err := m.Checkout(t.Context(), xReq, nil)
	require.NoError(t, err)
	yReq := request(y, yCommit)
	_, err = m.Checkout(t.Context(), yReq, nil)
	require.NoError(t, err)

	xMirror := filepath.Join(m.Dir(), Key(xReq.Forge, xReq.RepoID, xReq.Remote))
	yMirror := filepath.Join(m.Dir(), Key(yReq.Forge, yReq.RepoID, yReq.Remote))
	assert.NotEqual(t, xMirror, yMirror)
	assert.True(t, hasObject(xMirror, xCommit))
	assert.False(t, hasObject(yMirror, xCommit), "x commit leaked into y mirror")
	assert.False(t, hasObject(yReq.Workspace, xCommit), "x commit visible in y workspace")
	assert.False(t, hasObject(xReq.Workspace, yCommit), "y commit visible in x workspace")

	// asking y's mirror for x's commit must not find it
	stolen := request(y, xCommit)
	_, err = m.Checkout(t.Context(), stolen, nil)
	require.Error(t, err)
	assert.False(t, hasObject(yMirror, xCommit))
	entries, err := os.ReadDir(stolen.Workspace)
	require.NoError(t, err)
	assert.Empty(t, entries, "failed checkout must leave the workspace empty")

	// the same repo ID on another forge is another mirror
	assert.NotEqual(t, Key("forge-a", "1", "u"), Key("forge-b", "1", "u"))
	assert.NotEqual(t, Key("a", "1b", "u"), Key("a1", "b", "u"))
}

// newAuthServer serves the repositories in root over smart HTTP, requiring
// basic auth with the given credentials.
func newAuthServer(t *testing.T, root, user, password string) *httptest.Server {
	t.Helper()
	gitBinary, err := exec.LookPath("git")
	require.NoError(t, err)
	backend := &cgi.Handler{
		Path:       gitBinary,
		Args:       []string{"http-backend"},
		Env:        []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull},
		InheritEnv: []string{"PATH"},
	}
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != want {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func assertNoSecret(t *testing.T, dir string, secrets ...string) {
	t.Helper()
	require.NoError(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, secret := range secrets {
			assert.NotContains(t, string(content), secret, "secret stored in %s", path)
		}
		return nil
	}))
}

func TestCredentialsAreNeverStored(t *testing.T) {
	upstreams := t.TempDir()
	f := newFixture(t, upstreams, "private")
	commit := f.commit("main.go", "package main")
	const user, password = "ci-user", "s3cr3t-t0ken-value"
	srv := newAuthServer(t, upstreams, user, password)
	remote := srv.URL + "/private.git"
	host := strings.TrimPrefix(srv.URL, "http://")

	t.Run("netrc credentials", func(t *testing.T) {
		m := newManager(t, t.TempDir(), 0)
		req := request(f, commit)
		req.Remote = remote
		req.Machine, req.Username, req.Password = strings.Split(host, ":")[0], user, password
		var out bytes.Buffer
		_, err := m.Checkout(t.Context(), req, &out)
		require.NoError(t, err)
		assert.Equal(t, commit, head(t, req.Workspace))

		mirror := filepath.Join(m.Dir(), Key(req.Forge, req.RepoID, remote))
		config, err := os.ReadFile(filepath.Join(mirror, "config"))
		require.NoError(t, err)
		assert.Contains(t, string(config), remote)
		assertNoSecret(t, mirror, password)
		assertNoSecret(t, req.Workspace, password)
		assert.NotContains(t, out.String(), password)
	})

	t.Run("credentials embedded in the URL", func(t *testing.T) {
		m := newManager(t, t.TempDir(), 0)
		req := request(f, commit)
		req.Remote = "http://" + user + ":" + password + "@" + host + "/private.git"
		_, err := m.Checkout(t.Context(), req, nil)
		require.NoError(t, err)
		assert.Equal(t, commit, head(t, req.Workspace))
		assertNoSecret(t, m.Dir(), password, user+":")
		assertNoSecret(t, req.Workspace, password, user+":")
		assert.Equal(t, remote, testGit(t, req.Workspace, "remote", "get-url", "origin"))
	})

	t.Run("credentials for another host are not sent", func(t *testing.T) {
		m := newManager(t, t.TempDir(), 0)
		req := request(f, commit)
		req.Remote = remote
		req.Machine, req.Username, req.Password = "other.example.com", user, password
		_, err := m.Checkout(t.Context(), req, nil)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), password)
	})
}

func TestForcePush(t *testing.T) {
	f := newFixture(t, t.TempDir(), "repo")
	f.commit("a.txt", "a")
	before := f.commit("b.txt", "b")
	m := newManager(t, t.TempDir(), 0)

	req := request(f, "")
	req.Ref = "refs/heads/main"
	res, err := m.Checkout(t.Context(), req, nil)
	require.NoError(t, err)
	assert.Equal(t, before, res.Commit)

	// rewrite main upstream
	testGit(t, f.work, "commit", "--quiet", "--amend", "-m", "rewritten")
	testGit(t, f.work, "push", "--quiet", "--force", "origin", "main")
	after := testGit(t, f.work, "rev-parse", "HEAD")
	require.NotEqual(t, before, after)

	req = request(f, "")
	req.Ref = "refs/heads/main"
	res, err = m.Checkout(t.Context(), req, nil)
	require.NoError(t, err)
	assert.Equal(t, after, res.Commit)
	assert.Equal(t, after, head(t, req.Workspace))

	mirror := filepath.Join(m.Dir(), Key(req.Forge, req.RepoID, req.Remote))
	assert.Equal(t, after, testGit(t, "", "--git-dir="+mirror, "rev-parse", "refs/heads/main"))

	bySHA := request(f, after)
	_, err = m.Checkout(t.Context(), bySHA, nil)
	require.NoError(t, err)
	assert.Equal(t, after, head(t, bySHA.Workspace))
}

func TestTagsCommitAndDepth(t *testing.T) {
	f := newFixture(t, t.TempDir(), "repo")
	first := f.commit("v.txt", "1")
	testGit(t, f.work, "tag", "-a", "v1", "-m", "release 1")
	testGit(t, f.work, "push", "--quiet", "origin", "v1")
	second := f.commit("v.txt", "2")
	third := f.commit("v.txt", "3")
	m := newManager(t, t.TempDir(), 0)

	t.Run("shallow", func(t *testing.T) {
		req := request(f, third)
		req.Depth = 1
		_, err := m.Checkout(t.Context(), req, nil)
		require.NoError(t, err)
		assert.Equal(t, third, head(t, req.Workspace))
		assert.Equal(t, "true", testGit(t, req.Workspace, "rev-parse", "--is-shallow-repository"))
		assert.Equal(t, "1", testGit(t, req.Workspace, "rev-list", "--count", "HEAD"))
	})

	t.Run("older commit with full history", func(t *testing.T) {
		req := request(f, second)
		_, err := m.Checkout(t.Context(), req, nil)
		require.NoError(t, err)
		assert.Equal(t, second, head(t, req.Workspace))
		assert.Equal(t, "false", testGit(t, req.Workspace, "rev-parse", "--is-shallow-repository"))
		assert.Equal(t, "2", testGit(t, req.Workspace, "rev-list", "--count", "HEAD"))
		assert.Empty(t, testGit(t, req.Workspace, "tag"))
	})

	t.Run("tag ref with tags", func(t *testing.T) {
		req := request(f, "")
		req.Ref = "refs/tags/v1"
		req.Tags = true
		res, err := m.Checkout(t.Context(), req, nil)
		require.NoError(t, err)
		assert.Equal(t, first, res.Commit)
		assert.Equal(t, first, head(t, req.Workspace))
		assert.Equal(t, "v1", testGit(t, req.Workspace, "tag"))
	})
}

func TestUnsupportedRepositoriesFallBack(t *testing.T) {
	f := newFixture(t, t.TempDir(), "repo")
	f.commit(".gitmodules", "[submodule \"lib\"]\n\tpath = lib\n\turl = https://example.com/lib.git\n")
	commit := f.commit("assets/.gitattributes", "*.bin filter=lfs diff=lfs merge=lfs -text\n")
	m := newManager(t, t.TempDir(), 0)

	for name, mutate := range map[string]func(*Request){
		"submodules": func(r *Request) { r.Submodules = true },
		"lfs":        func(r *Request) { r.LFS = true },
	} {
		t.Run(name, func(t *testing.T) {
			req := request(f, commit)
			mutate(&req)
			_, err := m.Checkout(t.Context(), req, nil)
			require.ErrorIs(t, err, ErrUnsupported)
			entries, err := os.ReadDir(req.Workspace)
			require.NoError(t, err)
			assert.Empty(t, entries)
		})
	}

	t.Run("features disabled", func(t *testing.T) {
		req := request(f, commit)
		_, err := m.Checkout(t.Context(), req, nil)
		require.NoError(t, err)
		assert.Equal(t, commit, head(t, req.Workspace))
	})

	t.Run("non-empty workspace", func(t *testing.T) {
		req := request(f, commit)
		require.NoError(t, os.WriteFile(filepath.Join(req.Workspace, "keep"), nil, 0o600))
		_, err := m.Checkout(t.Context(), req, nil)
		require.ErrorIs(t, err, ErrUnsupported)
		assert.FileExists(t, filepath.Join(req.Workspace, "keep"))
	})

	t.Run("ssh remote", func(t *testing.T) {
		req := request(f, commit)
		req.Remote = "git@example.com:owner/repo.git"
		_, err := m.Checkout(t.Context(), req, nil)
		require.ErrorIs(t, err, ErrUnsupported)
	})
}

// corruptObjects overwrites every object and pack file of a mirror, keeping
// pack indexes so the objects still appear to exist.
func corruptObjects(t *testing.T, mirror string) {
	t.Helper()
	require.NoError(t, filepath.WalkDir(filepath.Join(mirror, "objects"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || strings.HasSuffix(path, ".idx") || strings.Contains(path, string(filepath.Separator)+"info"+string(filepath.Separator)) {
			return err
		}
		require.NoError(t, os.Chmod(path, 0o600))
		return os.WriteFile(path, bytes.Repeat([]byte("corrupt!"), 16), 0o600)
	}))
}

func TestCorruptMirrorFallsBackAndRecovers(t *testing.T) {
	f := newFixture(t, t.TempDir(), "repo")
	commit := f.commit("file.txt", "content")
	m := newManager(t, t.TempDir(), 0)

	_, err := m.Checkout(t.Context(), request(f, commit), nil)
	require.NoError(t, err)
	mirror := filepath.Join(m.Dir(), Key("https://forge.example.com", "repo.git", f.bare))
	corruptObjects(t, mirror)

	var out bytes.Buffer
	req := request(f, commit)
	_, err = m.Checkout(t.Context(), req, &out)
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrUnsupported)
	assert.Contains(t, out.String(), "corrupt")
	assert.NoDirExists(t, mirror, "corrupt mirror must be removed")
	entries, err := os.ReadDir(req.Workspace)
	require.NoError(t, err)
	assert.Empty(t, entries)

	// the caller falls back to a normal clone into the same workspace
	testGit(t, req.Workspace, "clone", "--quiet", f.bare, ".")
	assert.Equal(t, commit, head(t, req.Workspace))

	// the next checkout recreates the mirror
	again := request(f, commit)
	res, err := m.Checkout(t.Context(), again, nil)
	require.NoError(t, err)
	assert.True(t, res.Cold)
	assert.Equal(t, commit, head(t, again.Workspace))
}

func TestInvalidMirrorIsRecreated(t *testing.T) {
	f := newFixture(t, t.TempDir(), "repo")
	commit := f.commit("file.txt", "content")
	m := newManager(t, t.TempDir(), 0)
	req := request(f, commit)
	mirror := filepath.Join(m.Dir(), Key(req.Forge, req.RepoID, req.Remote))
	require.NoError(t, os.MkdirAll(mirror, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(mirror, "HEAD"), []byte("garbage"), 0o600))

	res, err := m.Checkout(t.Context(), req, nil)
	require.NoError(t, err)
	assert.True(t, res.Cold)
	assert.Equal(t, commit, head(t, req.Workspace))
}

func TestEvictLeastRecentlyUsed(t *testing.T) {
	upstreams := t.TempDir()
	repos := make(map[string]*fixture)
	commits := make(map[string]string)
	for _, name := range []string{"a", "b", "c"} {
		repos[name] = newFixture(t, upstreams, name)
		commits[name] = repos[name].commit("data.txt", strings.Repeat(name, 4096))
	}
	dir := t.TempDir()
	mirrorOf := func(name string) string {
		return filepath.Join(dir, Key("https://forge.example.com", name+".git", repos[name].bare))
	}

	// populate a and b without a cap, then make a the oldest
	unlimited := newManager(t, dir, 0)
	for _, name := range []string{"a", "b"} {
		_, err := unlimited.Checkout(t.Context(), request(repos[name], commits[name]), nil)
		require.NoError(t, err)
	}
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(filepath.Join(mirrorOf("a"), metadataFile), old, old))
	size := dirSize(mirrorOf("b"))

	// room for two mirrors: adding c evicts a, the least recently used
	capped := newManager(t, dir, size*5/2)
	_, err := capped.Checkout(t.Context(), request(repos["c"], commits["c"]), nil)
	require.NoError(t, err)
	assert.NoDirExists(t, mirrorOf("a"))
	assert.DirExists(t, mirrorOf("b"))
	assert.DirExists(t, mirrorOf("c"))

	// a mirror larger than the cap is kept while it is the latest
	tiny := newManager(t, dir, 1)
	assert.NoDirExists(t, mirrorOf("b"))
	assert.NoDirExists(t, mirrorOf("c"))
	_, err = tiny.Checkout(t.Context(), request(repos["a"], commits["a"]), nil)
	require.NoError(t, err)
	assert.DirExists(t, mirrorOf("a"))

	// an evicted mirror is recreated on demand
	res, err := tiny.Checkout(t.Context(), request(repos["b"], commits["b"]), nil)
	require.NoError(t, err)
	assert.True(t, res.Cold)
	assert.NoDirExists(t, mirrorOf("a"))
}

func TestConcurrentCheckoutsOfOneRepo(t *testing.T) {
	f := newFixture(t, t.TempDir(), "repo")
	commit := f.commit("file.txt", "content")
	m := newManager(t, t.TempDir(), 0)

	var wg sync.WaitGroup
	errs := make([]error, 6)
	reqs := make([]Request, len(errs))
	for i := range errs {
		reqs[i] = request(f, commit)
		wg.Go(func() {
			_, errs[i] = m.Checkout(t.Context(), reqs[i], nil)
		})
	}
	wg.Wait()
	for i, err := range errs {
		require.NoError(t, err)
		assert.Equal(t, commit, head(t, reqs[i].Workspace))
	}
	testGit(t, "", "--git-dir="+filepath.Join(m.Dir(), Key(reqs[0].Forge, reqs[0].RepoID, reqs[0].Remote)), "fsck", "--no-progress")
}

func TestCanceledCheckoutKeepsMirror(t *testing.T) {
	f := newFixture(t, t.TempDir(), "repo")
	commit := f.commit("file.txt", "content")
	m := newManager(t, t.TempDir(), 0)
	_, err := m.Checkout(t.Context(), request(f, commit), nil)
	require.NoError(t, err)

	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(nil)
	req := request(f, commit)
	_, err = m.Checkout(ctx, req, nil)
	require.Error(t, err)
	assert.DirExists(t, filepath.Join(m.Dir(), Key(req.Forge, req.RepoID, req.Remote)))
}

func TestNewRemovesLeftovers(t *testing.T) {
	requireGit(t)
	dir := t.TempDir()
	for _, name := range []string{tmpPrefix + "x", trashPrefix + "y"} {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, name, "objects"), 0o700))
	}
	newManager(t, dir, 0)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries)

	_, err = New(Config{})
	assert.Error(t, err)
	_, err = New(Config{Dir: dir, MaxSize: -1})
	assert.Error(t, err)
}

func TestRedactError(t *testing.T) {
	err := redactError(errors.New("fetch https://u:hunter2@host failed"), "hunter2")
	assert.NotContains(t, err.Error(), "hunter2")
	assert.ErrorIs(t, redactError(unsupported("x"), "y"), ErrUnsupported)
}
