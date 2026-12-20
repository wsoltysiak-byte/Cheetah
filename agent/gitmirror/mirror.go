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

// Package gitmirror keeps one bare git mirror per repository on the agent
// host and populates workflow workspaces from it, so a warm clone only
// transfers objects the mirror does not have yet.
//
// Mirrors live outside every workflow directory and survive DestroyWorkflow.
// Each repository gets its own directory keyed by a SHA-256 of forge, repo ID
// and the credential-free remote URL; workspaces are filled by a plain fetch
// from that one mirror (no alternates, no hardlinks), so objects of one
// repository never become visible to another. Credentials are handed to git
// through a transient command-line credential helper that reads them from
// the environment of that single process; they are never written to disk.
package gitmirror

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

const (
	metadataFile = "cheetah-mirror.json"
	tmpPrefix    = ".tmp-"
	trashPrefix  = ".trash-"
	// extraRefPrefix holds refs fetched besides branches and tags, e.g.
	// pull request heads, so the commits they point to are not pruned.
	extraRefPrefix = "refs/cheetah/"
	sha1HexLen     = 40
	sha256HexLen   = 64

	envUsername = "CHEETAH_GIT_MIRROR_USERNAME"
	envPassword = "CHEETAH_GIT_MIRROR_PASSWORD"
	// credentialHelper answers git's credential "get" from the environment of
	// the git process; "store" and "erase" are ignored, so nothing persists.
	credentialHelper = `!f() { test "$1" = get || exit 0; printf 'username=%s\npassword=%s\n' "$` + envUsername + `" "$` + envPassword + `"; }; f`
)

// Config configures a Manager.
type Config struct {
	// Dir holds the mirrors. It must not be inside a workflow workspace.
	Dir string
	// MaxSize caps the total mirror size in bytes, evicting the least
	// recently used idle mirrors when exceeded. 0 means unlimited.
	MaxSize int64
}

// Result describes a completed checkout.
type Result struct {
	// Commit is the checked out commit.
	Commit string
	// Cold is true when the mirror was created by this checkout.
	Cold bool
	// Fetched is true when the upstream repository was contacted.
	Fetched bool
}

// Manager owns the mirrors in one directory. A directory must be used by a
// single agent process: locking is in-process.
type Manager struct {
	root    string
	maxSize int64
	git     string

	mu      sync.Mutex
	mirrors map[string]*mirrorEntry
}

type mirrorEntry struct {
	// lock serializes all work on one mirror.
	lock sync.Mutex
	// active, size and lastUsed are guarded by Manager.mu.
	active   int
	size     int64
	lastUsed time.Time
}

type metadata struct {
	Forge  string `json:"forge"`
	RepoID string `json:"repo_id"`
	Remote string `json:"remote"`
}

// New prepares the mirror directory, removes leftovers of interrupted
// operations and enforces the size cap.
func New(cfg Config) (*Manager, error) {
	if cfg.Dir == "" {
		return nil, errors.New("git mirror directory is not set")
	}
	if cfg.MaxSize < 0 {
		return nil, errors.New("git mirror max size must not be negative")
	}
	gitBinary, err := exec.LookPath("git")
	if err != nil {
		return nil, fmt.Errorf("git mirror needs git: %w", err)
	}
	root, err := filepath.Abs(cfg.Dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("create git mirror directory: %w", err)
	}

	m := &Manager{
		root:    root,
		maxSize: cfg.MaxSize,
		git:     gitBinary,
		mirrors: make(map[string]*mirrorEntry),
	}
	if err := m.scan(); err != nil {
		return nil, err
	}
	m.evict("")
	return m, nil
}

// Dir returns the absolute mirror directory.
func (m *Manager) Dir() string {
	return m.root
}

// Key returns the mirror directory name of a repository.
func Key(forge, repoID, remote string) string {
	h := sha256.New()
	for _, part := range []string{forge, repoID, remote} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// scan registers the mirrors already on disk and removes temporary and
// trashed directories left behind by a crash.
func (m *Manager) scan() error {
	entries, err := os.ReadDir(m.root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(m.root, name)
		if strings.HasPrefix(name, tmpPrefix) || strings.HasPrefix(name, trashPrefix) {
			_ = os.RemoveAll(path)
			continue
		}
		if !entry.IsDir() || !isMirrorKey(name) {
			continue
		}
		lastUsed := time.Time{}
		if info, err := os.Stat(filepath.Join(path, metadataFile)); err == nil {
			lastUsed = info.ModTime()
		}
		m.mirrors[name] = &mirrorEntry{size: dirSize(path), lastUsed: lastUsed}
	}
	return nil
}

func isMirrorKey(name string) bool {
	if len(name) != sha256HexLen {
		return false
	}
	_, err := hex.DecodeString(name)
	return err == nil
}

// Checkout populates req.Workspace, which must be empty, with the requested
// commit, updating the repository's mirror first. On error the workspace is
// emptied again so the caller can fall back to a normal clone. A mirror that
// turns out to be corrupt is removed and recreated by the next checkout.
func (m *Manager) Checkout(ctx context.Context, req Request, out io.Writer) (Result, error) {
	if out == nil {
		out = io.Discard
	}
	up, err := newUpstream(req)
	if err != nil {
		return Result{}, err
	}
	if err := m.validate(ctx, req); err != nil {
		return Result{}, err
	}

	key := Key(req.Forge, req.RepoID, up.url)
	entry := m.acquire(key)
	res, err := m.checkout(ctx, key, entry, req, up, out)
	m.release(entry)
	if err != nil {
		cleanDir(req.Workspace)
		return res, redactError(err, up.username, up.password)
	}
	m.evict(key)
	return res, nil
}

func (m *Manager) validate(ctx context.Context, req Request) error {
	if req.Ref == "" && len(req.Commit) != sha1HexLen && len(req.Commit) != sha256HexLen {
		return unsupported("checkout needs a full commit SHA or a ref, got %q", req.Commit)
	}
	if req.Commit != "" && !isHex(req.Commit) {
		return unsupported("invalid commit %q", req.Commit)
	}
	if req.Ref != "" && !m.validRef(ctx, req.Ref) {
		return unsupported("ref %q", req.Ref)
	}
	if req.Depth < 0 {
		return unsupported("depth %d", req.Depth)
	}
	if req.ObjectFormat != "" && req.ObjectFormat != "sha1" && req.ObjectFormat != "sha256" {
		return unsupported("object format %q", req.ObjectFormat)
	}
	if !filepath.IsAbs(req.Workspace) {
		return unsupported("workspace %q is not an absolute path", req.Workspace)
	}
	entries, err := os.ReadDir(req.Workspace)
	if err != nil {
		return fmt.Errorf("read workspace: %w", err)
	}
	if len(entries) != 0 {
		return unsupported("workspace is not empty")
	}
	return nil
}

func (m *Manager) validRef(ctx context.Context, ref string) bool {
	if !strings.HasPrefix(ref, "refs/") {
		return false
	}
	_, err := m.run(ctx, "", nil, "check-ref-format", ref)
	return err == nil
}

func (m *Manager) acquire(key string) *mirrorEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.mirrors[key]
	if !ok {
		entry = &mirrorEntry{}
		m.mirrors[key] = entry
	}
	entry.active++
	return entry
}

func (m *Manager) release(entry *mirrorEntry) {
	m.mu.Lock()
	entry.active--
	m.mu.Unlock()
}

func (m *Manager) checkout(ctx context.Context, key string, entry *mirrorEntry, req Request, up *upstream, out io.Writer) (Result, error) {
	entry.lock.Lock()
	defer entry.lock.Unlock()

	dir := filepath.Join(m.root, key)
	var res Result
	var err error

	if res.Cold, err = m.open(ctx, dir, req, up, out); err != nil {
		return res, err
	}

	var target string
	target, res.Fetched, err = m.update(ctx, dir, req, up, out)
	if err == nil {
		err = m.checkFeatures(ctx, dir, req, target)
	}
	if err == nil {
		err = m.populate(ctx, dir, req, up, target)
	}
	if err != nil {
		if !errors.Is(err, ErrUnsupported) {
			m.checkHealth(ctx, dir, entry, out)
		}
		return res, err
	}
	res.Commit = target

	now := time.Now()
	_ = os.Chtimes(filepath.Join(dir, metadataFile), now, now)
	size := dirSize(dir)
	m.mu.Lock()
	entry.size = size
	entry.lastUsed = now
	m.mu.Unlock()

	state := "warm"
	if res.Cold {
		state = "cold"
	}
	fmt.Fprintf(out, "git mirror: checked out %s from %s mirror\n", target, state)
	return res, nil
}

// open makes sure dir holds a valid mirror for req, creating it (or
// recreating an invalid one) as needed. It reports whether it created it.
func (m *Manager) open(ctx context.Context, dir string, req Request, up *upstream, out io.Writer) (bool, error) {
	want := metadata{Forge: req.Forge, RepoID: req.RepoID, Remote: up.url}

	info, err := os.Stat(dir)
	switch {
	case err == nil:
		if info.IsDir() && m.valid(ctx, dir, want) {
			return false, nil
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		fmt.Fprintln(out, "git mirror: cached mirror is invalid, recreating it")
		log.Warn().Str("mirror", dir).Msg("git mirror invalid, recreating it")
		if err := m.discard(dir); err != nil {
			return false, err
		}
	case !errors.Is(err, fs.ErrNotExist):
		return false, err
	}

	fmt.Fprintf(out, "git mirror: creating mirror of %s\n", up.url)
	tmp, err := os.MkdirTemp(m.root, tmpPrefix)
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)

	initArgs := []string{"init", "--bare", "--quiet", "--template="}
	if req.ObjectFormat == "sha256" {
		initArgs = append(initArgs, "--object-format=sha256")
	}
	if _, err := m.run(ctx, "", nil, append(initArgs, tmp)...); err != nil {
		return false, err
	}
	for _, kv := range [][2]string{
		{"remote.origin.url", up.url},
		// workspaces fetch exact commits from the mirror
		{"uploadpack.allowAnySHA1InWant", "true"},
		{"core.logAllRefUpdates", "false"},
		// keep maintenance inside the mirror lock instead of a background process
		{"gc.autoDetach", "false"},
		{"maintenance.autoDetach", "false"},
	} {
		if _, err := m.run(ctx, "", nil, "--git-dir="+tmp, "config", kv[0], kv[1]); err != nil {
			return false, err
		}
	}
	raw, err := json.Marshal(want)
	if err != nil {
		return false, err
	}
	if err := os.WriteFile(filepath.Join(tmp, metadataFile), raw, 0o600); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, dir); err != nil {
		return false, err
	}
	return true, nil
}

func (m *Manager) valid(ctx context.Context, dir string, want metadata) bool {
	raw, err := os.ReadFile(filepath.Join(dir, metadataFile))
	if err != nil {
		return false
	}
	var got metadata
	if json.Unmarshal(raw, &got) != nil || got != want {
		return false
	}
	isBare, err := m.run(ctx, "", nil, "--git-dir="+dir, "rev-parse", "--is-bare-repository")
	return err == nil && isBare == "true"
}

// update fetches from upstream when needed and returns the commit to check
// out and whether upstream was contacted. A commit already in the mirror is
// served without contacting upstream: commits are immutable.
func (m *Manager) update(ctx context.Context, dir string, req Request, up *upstream, out io.Writer) (string, bool, error) {
	if req.Ref == "" && !req.Tags && m.hasCommit(ctx, dir, req.Commit) {
		return req.Commit, false, nil
	}

	refspecs := []string{"+refs/heads/*:refs/heads/*", "+refs/tags/*:refs/tags/*"}
	refDst := ""
	if req.Ref != "" {
		refDst = mirrorRef(req.Ref)
		if refDst != req.Ref {
			refspecs = append(refspecs, "+"+req.Ref+":"+refDst)
		}
	}

	fmt.Fprintf(out, "git mirror: fetching %s\n", up.url)
	// --prune drops deleted branches and tags; together with the forced
	// refspecs this follows force-pushes.
	if err := m.fetchUpstream(ctx, dir, up, req.Env, append([]string{"--prune"}, refspecs...)...); err != nil {
		return "", true, err
	}

	if req.Ref != "" {
		commit, err := m.run(ctx, "", nil, "--git-dir="+dir, "rev-parse", "--verify", "--quiet", refDst+"^{commit}")
		if err != nil {
			return "", true, fmt.Errorf("ref %s not found upstream", req.Ref)
		}
		return commit, true, nil
	}
	if m.hasCommit(ctx, dir, req.Commit) {
		return req.Commit, true, nil
	}

	// The commit is not on a branch or tag, e.g. a pull request head. Keep it
	// under refs/cheetah/ so later fetches do not lose it.
	var lastErr error
	if ref := req.CommitRef; ref != "" && mirrorRef(ref) != ref && m.validRef(ctx, ref) {
		lastErr = m.fetchUpstream(ctx, dir, up, req.Env, "+"+ref+":"+mirrorRef(ref))
	}
	if !m.hasCommit(ctx, dir, req.Commit) {
		lastErr = m.fetchUpstream(ctx, dir, up, req.Env, "+"+req.Commit+":"+extraRefPrefix+"commits/"+req.Commit)
	}
	if !m.hasCommit(ctx, dir, req.Commit) {
		if lastErr != nil {
			return "", true, fmt.Errorf("commit %s not found upstream: %w", req.Commit, lastErr)
		}
		return "", true, fmt.Errorf("commit %s not found upstream", req.Commit)
	}
	return req.Commit, true, nil
}

// mirrorRef maps an upstream ref to its name in the mirror: branches and
// tags keep their names, everything else lives below refs/cheetah/.
func mirrorRef(ref string) string {
	if strings.HasPrefix(ref, "refs/heads/") || strings.HasPrefix(ref, "refs/tags/") {
		return ref
	}
	return extraRefPrefix + strings.TrimPrefix(ref, "refs/")
}

func (m *Manager) fetchUpstream(ctx context.Context, dir string, up *upstream, env []string, refspecs ...string) error {
	args := append(up.configArgs(), "--git-dir="+dir, "fetch", "--quiet", "--no-tags", "origin")
	args = append(args, refspecs...)
	_, err := m.run(ctx, "", append(up.env(), env...), args...)
	return err
}

func (m *Manager) hasCommit(ctx context.Context, dir, commit string) bool {
	if commit == "" {
		return false
	}
	_, err := m.run(ctx, "", nil, "--git-dir="+dir, "cat-file", "-e", commit+"^{commit}")
	return err == nil
}

// checkFeatures rejects checkouts that need submodules or LFS objects, which
// the mirror does not serve; the clone plugin handles them.
func (m *Manager) checkFeatures(ctx context.Context, dir string, req Request, target string) error {
	if req.Submodules {
		out, err := m.run(ctx, "", nil, "--git-dir="+dir, "ls-tree", "--name-only", target, "--", ".gitmodules")
		if err != nil {
			return err
		}
		if out != "" {
			return unsupported("repository uses submodules")
		}
	}
	if req.LFS {
		_, err := m.run(ctx, "", nil, "--git-dir="+dir, "grep", "--quiet", "--fixed-strings", "-e", "filter=lfs", target, "--", ":(glob)**/.gitattributes")
		var exitErr *exec.ExitError
		switch {
		case err == nil:
			return unsupported("repository uses Git LFS")
		case errors.As(err, &exitErr) && exitErr.ExitCode() == 1:
			// no match
		default:
			return err
		}
	}
	return nil
}

// populate fills the empty workspace from the mirror the way plugin-git
// would: origin points to the upstream URL, HEAD is the branch at target.
func (m *Manager) populate(ctx context.Context, dir string, req Request, up *upstream, target string) error {
	ws := req.Workspace

	initArgs := []string{"init", "--quiet"}
	if req.ObjectFormat == "sha256" {
		initArgs = append(initArgs, "--object-format=sha256")
	}
	if req.Branch != "" {
		if _, err := m.run(ctx, "", nil, "check-ref-format", "--branch", req.Branch); err == nil {
			initArgs = append(initArgs, "--initial-branch="+req.Branch)
		}
	}
	if _, err := m.run(ctx, "", nil, append(initArgs, ws)...); err != nil {
		return err
	}
	if _, err := m.run(ctx, ws, nil, "remote", "add", "origin", up.url); err != nil {
		return err
	}

	fetchArgs := []string{"fetch", "--quiet", "--no-tags"}
	if req.Tags {
		fetchArgs[2] = "--tags"
	}
	if req.Depth > 0 {
		fetchArgs = append(fetchArgs, "--depth="+strconv.Itoa(req.Depth))
	}
	fetchArgs = append(fetchArgs, fileURL(dir), "+"+target+":")
	if _, err := m.run(ctx, ws, nil, fetchArgs...); err != nil {
		return err
	}
	if _, err := m.run(ctx, ws, nil, "reset", "--hard", "--quiet", target); err != nil {
		return err
	}
	head, err := m.run(ctx, ws, nil, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if head != target {
		return fmt.Errorf("workspace HEAD is %s, expected %s", head, target)
	}
	return nil
}

// checkHealth removes the mirror when it is corrupt; the next checkout
// recreates it. Failures caused by cancellation or the network keep it.
func (m *Manager) checkHealth(ctx context.Context, dir string, entry *mirrorEntry, out io.Writer) {
	if ctx.Err() != nil {
		return
	}
	if _, err := os.Stat(dir); err != nil {
		return
	}
	if _, err := m.run(ctx, "", nil, "--git-dir="+dir, "fsck", "--connectivity-only", "--no-dangling", "--no-progress"); err == nil {
		return
	}
	fmt.Fprintln(out, "git mirror: cached mirror is corrupt, removing it")
	log.Warn().Str("mirror", dir).Msg("git mirror corrupt, removing it")
	if err := m.discard(dir); err != nil {
		log.Error().Err(err).Str("mirror", dir).Msg("could not remove corrupt git mirror")
		return
	}
	m.mu.Lock()
	entry.size = 0
	m.mu.Unlock()
}

// discard moves dir out of the way atomically, then deletes it.
func (m *Manager) discard(dir string) error {
	trash, err := m.trash(dir)
	if err != nil {
		return err
	}
	if trash != "" {
		_ = os.RemoveAll(trash)
	}
	return nil
}

func (m *Manager) trash(dir string) (string, error) {
	trash := filepath.Join(m.root, trashPrefix+filepath.Base(dir)+"-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	if err := os.Rename(dir, trash); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	return trash, nil
}

// evict removes least recently used idle mirrors until the total size fits
// MaxSize. The mirror named keep, just used, is never evicted.
func (m *Manager) evict(keep string) {
	if m.maxSize <= 0 {
		return
	}

	m.mu.Lock()
	var total int64
	var candidates []string
	for key, entry := range m.mirrors {
		total += entry.size
		if key != keep && entry.active == 0 {
			candidates = append(candidates, key)
		}
	}
	slices.SortFunc(candidates, func(a, b string) int {
		return m.mirrors[a].lastUsed.Compare(m.mirrors[b].lastUsed)
	})

	var trashed []string
	for _, key := range candidates {
		if total <= m.maxSize {
			break
		}
		entry := m.mirrors[key]
		if !entry.lock.TryLock() {
			continue
		}
		trash, err := m.trash(filepath.Join(m.root, key))
		entry.lock.Unlock()
		if err != nil {
			log.Error().Err(err).Str("mirror", key).Msg("could not evict git mirror")
			continue
		}
		total -= entry.size
		delete(m.mirrors, key)
		if trash != "" {
			trashed = append(trashed, trash)
		}
		log.Debug().Str("mirror", key).Int64("size", entry.size).Msg("evicted git mirror")
	}
	m.mu.Unlock()

	for _, trash := range trashed {
		_ = os.RemoveAll(trash)
	}
}

// run executes git and returns its trimmed stdout. Errors include stderr.
func (m *Manager) run(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, m.git, args...)
	cmd.Dir = dir
	cmd.Env = append(gitEnv(), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		return "", &gitError{args: commandName(args), stderr: strings.TrimSpace(stderr.String()), err: err}
	}
	return strings.TrimSpace(stdout.String()), nil
}

// gitEnv is the agent environment without git variables that could redirect
// git (GIT_DIR, GIT_CONFIG_*, ...), with prompts and user config disabled.
func gitEnv() []string {
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GIT_") || strings.HasPrefix(kv, envUsername+"=") || strings.HasPrefix(kv, envPassword+"=")
	})
	return append(env,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=",
		"SSH_ASKPASS=",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_LFS_SKIP_SMUDGE=1",
	)
}

// commandName returns the git subcommand for error messages, skipping
// global options so no configuration values end up in errors.
func commandName(args []string) string {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-c":
			i++
		case strings.HasPrefix(args[i], "-"):
		default:
			return args[i]
		}
	}
	return ""
}

type gitError struct {
	args   string
	stderr string
	err    error
}

func (e *gitError) Error() string {
	if e.stderr == "" {
		return fmt.Sprintf("git %s: %v", e.args, e.err)
	}
	return fmt.Sprintf("git %s: %v: %s", e.args, e.err, e.stderr)
}

func (e *gitError) Unwrap() error {
	return e.err
}

// redactedError carries a message with secrets removed, keeping only
// sentinel causes for errors.Is.
type redactedError struct {
	msg   string
	cause error
}

func (e *redactedError) Error() string { return e.msg }

func (e *redactedError) Unwrap() error { return e.cause }

func redactError(err error, secrets ...string) error {
	msg := err.Error()
	for _, secret := range secrets {
		if len(secret) > 0 {
			msg = strings.ReplaceAll(msg, secret, "********")
		}
	}
	var cause error
	for _, sentinel := range []error{ErrUnsupported, context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, sentinel) {
			cause = sentinel
			break
		}
	}
	return &redactedError{msg: "git mirror: " + msg, cause: cause}
}

// upstream is the credential-free remote plus transient credentials.
type upstream struct {
	url string
	// scope is the credential URL (scheme://host[:port]) the credentials are
	// limited to, empty when there are none.
	scope    string
	username string
	password string
}

func newUpstream(req Request) (*upstream, error) {
	raw := strings.TrimSpace(req.Remote)
	if raw == "" {
		return nil, unsupported("no remote URL")
	}
	if filepath.IsAbs(raw) {
		return &upstream{url: raw}, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" && u.Scheme != "file" {
		return nil, unsupported("remote URL")
	}

	up := &upstream{}
	switch u.Scheme {
	case "http", "https":
		if req.Machine != "" && strings.EqualFold(req.Machine, u.Hostname()) && (req.Username != "" || req.Password != "") {
			up.username, up.password = req.Username, req.Password
		} else if u.User != nil {
			up.username = u.User.Username()
			up.password, _ = u.User.Password()
		}
		if up.username != "" || up.password != "" {
			up.scope = u.Scheme + "://" + u.Host
		}
	case "file":
	default:
		return nil, unsupported("remote URL scheme %q", u.Scheme)
	}
	u.User = nil
	up.url = u.String()
	return up, nil
}

// configArgs returns the transient git options installing the credential
// helper; any helper from the system configuration is reset first.
func (u *upstream) configArgs() []string {
	if u.scope == "" {
		return nil
	}
	return []string{"-c", "credential.helper=", "-c", "credential." + u.scope + ".helper=" + credentialHelper}
}

func (u *upstream) env() []string {
	if u.scope == "" {
		return nil
	}
	return []string{envUsername + "=" + u.username, envPassword + "=" + u.password}
}

func fileURL(path string) string {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path // Windows drive letter
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func isHex(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil
}

func dirSize(dir string) int64 {
	var size int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // best effort, files may vanish
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				size += info.Size()
			}
		}
		return nil
	})
	return size
}

// cleanDir removes everything inside dir, keeping dir itself.
func cleanDir(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		_ = os.RemoveAll(filepath.Join(dir, entry.Name()))
	}
}
