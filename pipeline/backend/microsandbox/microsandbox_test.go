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

package microsandbox

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
)

type recordedExec struct {
	spec   ExecSpec
	handle *fakeExec
}

type fakeRuntime struct {
	mu            sync.Mutex
	creates       []SandboxSpec
	execs         []recordedExec
	stops         []string
	removes       []string
	cleanupErrors []error
	createErr     error
	removeErr     error
}

func (*fakeRuntime) IsAvailable(context.Context) bool { return true }

func (r *fakeRuntime) CreateSandbox(_ context.Context, spec SandboxSpec) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.creates = append(r.creates, spec)
	return r.createErr
}

func (r *fakeRuntime) ExecStep(_ context.Context, spec ExecSpec) (ExecHandle, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	spec.Env = slices.Clone(spec.Env)
	spec.SecretEnv = slices.Clone(spec.SecretEnv)
	reader, writer := io.Pipe()
	h := &fakeExec{reader: reader, writer: writer, done: make(chan struct{})}
	r.execs = append(r.execs, recordedExec{spec: spec, handle: h})
	return h, nil
}

func (r *fakeRuntime) StopSandbox(ctx context.Context, name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stops = append(r.stops, name)
	r.recordCleanup(ctx)
	return nil
}

func (r *fakeRuntime) RemoveSandbox(ctx context.Context, name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.removes = append(r.removes, name)
	r.recordCleanup(ctx)
	return r.removeErr
}

func (r *fakeRuntime) recordCleanup(ctx context.Context) {
	if err := ctx.Err(); err != nil {
		r.cleanupErrors = append(r.cleanupErrors, err)
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		r.cleanupErrors = append(r.cleanupErrors, errors.New("cleanup context has no deadline"))
	}
}

func (r *fakeRuntime) findExec(command string) recordedExec {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, call := range r.execs {
		if strings.Contains(strings.Join(call.spec.Command, " "), command) {
			return call
		}
	}
	return recordedExec{}
}

type fakeExec struct {
	reader *io.PipeReader
	writer *io.PipeWriter
	done   chan struct{}
	once   sync.Once
	code   int
	killed bool
}

func (h *fakeExec) Output() io.ReadCloser { return h.reader }

func (h *fakeExec) Wait(ctx context.Context) (int, error) {
	select {
	case <-h.done:
		return h.code, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (h *fakeExec) finish(code int, killed bool) {
	h.once.Do(func() {
		h.code, h.killed = code, killed
		_ = h.writer.Close()
		close(h.done)
	})
}

func (h *fakeExec) Kill() error {
	h.finish(-1, true)
	return nil
}

func TestWorkflows(t *testing.T) {
	ctx := t.Context()
	rt := &fakeRuntime{}
	cfg := defaultConfig()
	cfg.WorkspaceDir = t.TempDir()
	b := NewWithRuntime(cfg, rt)
	_, err := b.Load(ctx)
	require.NoError(t, err)

	clone := &types.Step{
		UUID: "clone", Type: types.StepTypeClone, Image: "docker.io/woodpeckerci/plugin-git:2.12.1",
		WorkspaceBase: "/ci", WorkingDir: "/ci/source", Volumes: []string{"work:/ci"},
	}
	build := &types.Step{UUID: "build", Commands: []string{"make build"}, WorkspaceBase: "/ci", WorkingDir: "/ci/source", Volumes: []string{"work:/ci"}}
	lint := &types.Step{UUID: "lint", Entrypoint: []string{"lint", "--strict"}, WorkspaceBase: "/ci", WorkingDir: "/ci/source", Volumes: []string{"work:/ci"}}
	conf := &types.Config{Volume: "work", Stages: []*types.Stage{{Steps: []*types.Step{clone}}, {Steps: []*types.Step{build, lint}}}}
	require.NoError(t, b.SetupWorkflow(ctx, conf, "task-a"))
	require.NoError(t, b.SetupWorkflow(ctx, &types.Config{}, "task-b"))
	first, second := rt.creates[0], rt.creates[1]
	require.Equal(t, "cheetah-task-a", first.Name)
	require.Equal(t, "/ci", first.GuestWorkspace)
	require.NotEqual(t, first.HostWorkspace, second.HostWorkspace)
	require.FileExists(t, writeTestFile(t, first.HostWorkspace, "artifact", "workflow A only"))
	require.NoFileExists(t, filepath.Join(second.HostWorkspace, "artifact"))

	require.NoError(t, b.StartStep(ctx, clone, "task-a"))
	cloneExec := rt.findExec("plugin-git")
	require.Equal(t, "/ci/source", cloneExec.spec.WorkDir)
	assertStepResult(t, b, "task-a", clone, cloneExec.handle, "checkout\n", 0)
	require.NoError(t, b.DestroyStep(ctx, clone, "task-a"))

	started := make(chan error, 2)
	go func() { started <- b.StartStep(ctx, build, "task-a") }()
	go func() { started <- b.StartStep(ctx, lint, "task-a") }()
	require.NoError(t, <-started)
	require.NoError(t, <-started)
	buildExec := rt.findExec("make build")
	lintExec := rt.findExec("lint --strict")
	require.Equal(t, first.Name, buildExec.spec.Name)
	require.Equal(t, first.Name, lintExec.spec.Name)
	require.Equal(t, []string{"lint", "--strict"}, lintExec.spec.Command)
	require.Contains(t, buildExec.spec.Command[2], "set -e\n")
	assertStepResult(t, b, "task-a", build, buildExec.handle, "building\n", 0)
	require.NoError(t, b.DestroyStep(ctx, build, "task-a"))
	select {
	case <-lintExec.handle.done:
		t.Fatal("destroying build stopped its sibling")
	default:
	}
	assertStepResult(t, b, "task-a", lint, lintExec.handle, "lint error\n", 17)

	other := &types.Step{UUID: build.UUID, Commands: []string{"run in workflow B"}}
	require.NoError(t, b.StartStep(ctx, other, "task-b"))
	otherExec := rt.findExec("run in workflow B")
	require.Equal(t, second.Name, otherExec.spec.Name)
	require.NoError(t, b.DestroyWorkflow(ctx, conf, "task-a"))
	assertStepResult(t, b, "task-b", other, otherExec.handle, "isolated\n", 0)
	require.NoDirExists(t, first.HostWorkspace)
	require.DirExists(t, second.HostWorkspace)
	require.NoError(t, b.DestroyWorkflow(ctx, nil, "task-b"))
	require.NoDirExists(t, second.HostWorkspace)
	require.Equal(t, []string{first.Name, second.Name}, rt.stops)
	require.Equal(t, rt.stops, rt.removes)
}

func assertStepResult(t *testing.T, b types.Backend, task string, step *types.Step, h *fakeExec, text string, code int) {
	t.Helper()
	logStream, err := b.TailStep(t.Context(), step, task)
	require.NoError(t, err)
	defer logStream.Close()
	go func() {
		_, _ = io.WriteString(h.writer, text)
		h.finish(code, false)
	}()
	line, err := bufio.NewReader(logStream).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, text, line)
	state, err := b.WaitStep(t.Context(), step, task)
	require.NoError(t, err)
	require.Equal(t, &types.State{ExitCode: code, Exited: true}, state)
}

func TestCanceledStepAndWorkflowCleanup(t *testing.T) {
	for _, timedOut := range []bool{false, true} {
		name := "cancel"
		if timedOut {
			name = "timeout"
		}
		t.Run(name, func(t *testing.T) {
			rt := &fakeRuntime{}
			b := NewWithRuntime(defaultConfig(), rt)
			require.NoError(t, b.SetupWorkflow(t.Context(), &types.Config{}, "task"))
			step := &types.Step{UUID: "running", Commands: []string{"wait forever"}}
			other := &types.Step{UUID: "sibling", Commands: []string{"sibling still running"}}
			require.NoError(t, b.StartStep(t.Context(), step, "task"))
			require.NoError(t, b.StartStep(t.Context(), other, "task"))
			var ctx context.Context
			want := context.Canceled
			if timedOut {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(t.Context(), 15*time.Millisecond)
				defer cancel()
				want = context.DeadlineExceeded
			} else {
				var cancel context.CancelCauseFunc
				ctx, cancel = context.WithCancelCause(t.Context())
				cancel(nil)
			}
			state, err := b.WaitStep(ctx, step, "task")
			require.NoError(t, err)
			require.ErrorIs(t, state.Error, want)
			require.True(t, rt.execs[0].handle.killed)
			require.NoError(t, b.DestroyStep(ctx, step, "task"))
			require.NoError(t, b.DestroyStep(ctx, step, "task"))
			select {
			case <-rt.execs[1].handle.done:
				t.Fatal("destroying canceled step stopped its sibling")
			default:
			}
			require.NoError(t, b.DestroyWorkflow(ctx, nil, "task"))
			require.NoError(t, b.DestroyWorkflow(ctx, nil, "task"))
			require.True(t, rt.execs[1].handle.killed)
			require.NoError(t, b.DestroyStep(ctx, step, "task"))
			require.Empty(t, rt.cleanupErrors)
			require.Equal(t, []string{"cheetah-task"}, rt.stops)
			require.Equal(t, rt.stops, rt.removes)
			require.NoDirExists(t, rt.creates[0].HostWorkspace)
		})
	}
}

func TestPartialSetupCleanupRetriesRemoval(t *testing.T) {
	createErr, removeErr := errors.New("boot failed"), errors.New("remove failed")
	rt := &fakeRuntime{createErr: createErr, removeErr: removeErr}
	b := NewWithRuntime(defaultConfig(), rt)
	conf := &types.Config{}
	err := b.SetupWorkflow(t.Context(), conf, "partial")
	require.ErrorIs(t, err, createErr)
	require.ErrorIs(t, err, removeErr)
	workspace := rt.creates[0].HostWorkspace
	require.DirExists(t, workspace)
	rt.removeErr = nil
	require.NoError(t, b.DestroyWorkflow(t.Context(), conf, "partial"))
	require.NoDirExists(t, workspace)
	require.Equal(t, []string{"cheetah-partial", "cheetah-partial"}, rt.removes)
}

func TestStepSecretsDoNotBecomeWorkflowEnvironment(t *testing.T) {
	ctx := t.Context()
	secret := "credential for step one only"
	rt := &fakeRuntime{}
	b := NewWithRuntime(defaultConfig(), rt)
	conf := &types.Config{Secrets: []*types.Secret{{Name: "token", Value: secret}}}
	require.NoError(t, b.SetupWorkflow(ctx, conf, "task"))
	t.Cleanup(func() { require.NoError(t, b.DestroyWorkflow(context.WithoutCancel(t.Context()), conf, "task")) })
	first := &types.Step{UUID: "first", Entrypoint: []string{"first"}, Environment: map[string]string{"TOKEN": secret, "VISIBLE": "plain"}, SecretMapping: map[string]string{"TOKEN": secret}}
	second := &types.Step{UUID: "second", Entrypoint: []string{"second"}, Environment: map[string]string{"VISIBLE": "next"}}
	require.NoError(t, b.StartStep(ctx, first, "task"))
	require.NoError(t, b.StartStep(ctx, second, "task"))
	require.NotContains(t, (CLIRuntime{}).BuildCreateArgs(rt.creates[0]), "TOKEN="+secret)
	require.Equal(t, []string{"TOKEN=" + secret}, rt.execs[0].spec.SecretEnv)
	require.Equal(t, []string{"VISIBLE=plain"}, rt.execs[0].spec.Env)
	require.Empty(t, rt.execs[1].spec.SecretEnv)
	require.Equal(t, []string{"VISIBLE=next"}, rt.execs[1].spec.Env)
	entries, err := os.ReadDir(rt.creates[0].HostWorkspace)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestWorkflowPolicies(t *testing.T) {
	cfg := defaultConfig()
	cfg.AllowedImages = []string{"docker.example/team/", "alpine"}
	for _, tt := range []struct {
		name      string
		image     string
		stepImage string
		volume    string
		mount     string
		wantErr   string
	}{
		{name: "vetted names", image: "alpine:3.21", stepImage: "docker.example/team/tools:3"},
		{name: "unvetted base", image: "busybox:1", wantErr: "not allowed"},
		{name: "image prefix boundary", image: "alpine-extra:1", wantErr: "not allowed"},
		{name: "unvetted step", image: "alpine:3.21", stepImage: "docker.example/team-elsewhere/tool:3", wantErr: "not allowed"},
		{name: "declared docker socket", image: "alpine:3.21", volume: "/var/run/docker.sock", wantErr: "Docker socket"},
		{name: "docker socket bind", image: "alpine:3.21", mount: "/run/docker.sock:/socket:ro", wantErr: "Docker socket"},
		{name: "docker socket guest alias", image: "alpine:3.21", mount: "/path:/run/DOCKER.SOCK", wantErr: "Docker socket"},
		{name: "path traversal", image: "alpine:3.21", mount: "work:/cheetah/../outside", wantErr: "path traversal"},
		{name: "host path", image: "alpine:3.21", mount: "/etc:/guest", wantErr: "additional volume"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := cfg
			cfg.Image = tt.image
			rt := &fakeRuntime{}
			b := NewWithRuntime(cfg, rt)
			conf := &types.Config{Volume: tt.volume, Stages: []*types.Stage{{Steps: []*types.Step{{Image: tt.stepImage}}}}}
			if tt.mount != "" {
				conf.Stages[0].Steps[0].Volumes = []string{tt.mount}
			}
			err := b.SetupWorkflow(t.Context(), conf, "task")
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				require.Empty(t, rt.creates)
				return
			}
			require.NoError(t, err)
			require.NoError(t, b.DestroyWorkflow(t.Context(), conf, "task"))
		})
	}
}

func TestInvalidConfigFailsLoad(t *testing.T) {
	for _, change := range []struct {
		name string
		set  func(*Config)
	}{
		{"unknown policy", func(c *Config) { c.EgressPolicy = "unrestricted" }},
		{"missing allowlist", func(c *Config) { c.EgressPolicy = EgressAllowlist }},
		{"malformed host", func(c *Config) { c.EgressPolicy, c.EgressAllow = EgressAllowlist, []string{"forge.example,allow@all"} }},
		{"zero CPU", func(c *Config) { c.CPUs = 0 }},
		{"low memory", func(c *Config) { c.MemoryMB = 127 }},
		{"unknown pull policy", func(c *Config) { c.PullPolicy = "sometimes" }},
	} {
		t.Run(change.name, func(t *testing.T) {
			cfg := defaultConfig()
			change.set(&cfg)
			_, err := NewWithRuntime(cfg, &fakeRuntime{}).Load(t.Context())
			require.Error(t, err)
		})
	}
}

func TestCLIFlagsAndOptIn(t *testing.T) {
	t.Setenv("CHEETAH_BACKEND_MICROSANDBOX_EGRESS_POLICY", "allowlist")
	t.Setenv("WOODPECKER_BACKEND_MICROSANDBOX_EGRESS_POLICY", "public")
	t.Setenv("WOODPECKER_BACKEND_MICROSANDBOX_EGRESS_ALLOW", "forge.example:443,git.example")
	rt := &fakeRuntime{}
	b := NewWithRuntime(defaultConfig(), rt)
	app := &cli.Command{
		Flags: append([]cli.Flag{&cli.StringFlag{Name: "backend-engine", Value: "auto-detect"}}, b.Flags()...),
		Action: func(ctx context.Context, c *cli.Command) error {
			ctx = context.WithValue(ctx, types.CliCommand, c)
			_, err := backend.FindBackend(ctx, []types.Backend{b}, "auto-detect")
			require.Error(t, err, "must be opt-in even if no other backends are available")
			_, err = b.Load(ctx)
			require.NoError(t, err)
			conf := &types.Config{}
			require.NoError(t, b.SetupWorkflow(ctx, conf, "task"))
			defer b.DestroyWorkflow(ctx, conf, "task") //nolint:errcheck
			spec := rt.creates[0]
			require.Equal(t, EgressAllowlist, spec.EgressPolicy)
			require.Equal(t, []string{"forge.example:443", "git.example"}, spec.EgressAllow)
			require.Equal(t, 2, spec.CPUs)
			require.Equal(t, 2048, spec.MemoryMB)
			require.Equal(t, "alpine:3.21", spec.Image)
			return nil
		},
	}
	require.NoError(t, app.Run(t.Context(), []string{"cheetah-agent"}))
}

func TestCLIArguments(t *testing.T) {
	rt := CLIRuntime{}
	spec := SandboxSpec{Name: "test", CPUs: 2, MemoryMB: 2048, PullPolicy: "never", Image: "alpine:3.21", HostWorkspace: "/host/private", GuestWorkspace: "/work"}
	spec.EgressPolicy = EgressNone
	require.Equal(t, []string{"create", "--name", "test", "--cpus", "2", "--memory", "2048", "--no-net", "-v", "/host/private:/work", "--pull", "never", "--", "alpine:3.21"}, rt.BuildCreateArgs(spec))
	spec.EgressPolicy = EgressAllowlist
	spec.EgressAllow = []string{"forge.example:443", "git.example"}
	args := rt.BuildCreateArgs(spec)
	require.True(t, slices.ContainsFunc(args, func(arg string) bool { return arg == "allow@domain=forge.example:tcp:443" }))
	require.Contains(t, args, "allow@domain=git.example")
	require.Contains(t, args, "allow@dns")
	require.Contains(t, strings.Join(args, " "), "--net-default-egress deny")
	require.NotContains(t, args, "--no-net")
	spec.EgressPolicy, spec.Snapshot = EgressPublic, "clean"
	args = rt.BuildCreateArgs(spec)
	require.Contains(t, strings.Join(args, " "), "--net public")
	require.Equal(t, []string{"--disk-only", "--from-snapshot", "clean"}, args[len(args)-3:])
	require.NotContains(t, args, spec.Image)

	require.Equal(t, []string{"exec", "test", "-w", "/work", "--stream", "--no-stdin", "-e", "A=hello world", "--", "echo", "done"},
		rt.BuildExecArgs(ExecSpec{Name: "test", WorkDir: "/work", Env: []string{"A=hello world"}, Command: []string{"echo", "done"}}))
}

func TestCLIExecStreamsAndScrubsArguments(t *testing.T) {
	rt := shellRuntime(t)
	secret := "a'quoted\nvalue=$(exit 99)"
	spec := ExecSpec{
		Name: "test", GuestWorkspace: "/mounted", WorkDir: filepath.Join(t.TempDir(), "new"),
		Env: []string{"VISIBLE=stderr"}, SecretEnv: []string{"TOKEN=" + secret},
		Command: []string{"/bin/sh", "-c", `printf '%s\n' "$TOKEN"; printf '%s\n' "$VISIBLE" >&2; exit 7`},
	}
	h, err := rt.ExecStep(t.Context(), spec)
	require.NoError(t, err)
	t.Cleanup(func() { _ = h.Kill(); _ = h.Output().Close() })
	code, err := h.Wait(t.Context()) // output must still be available after reaping
	require.NoError(t, err)
	require.Equal(t, 7, code)
	output, err := io.ReadAll(h.Output())
	require.NoError(t, err)
	require.Equal(t, secret+"\nstderr\n", string(output))
	require.DirExists(t, spec.WorkDir)
}

func TestCLIExecStartContextCancellation(t *testing.T) {
	rt := shellRuntime(t)
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	h, err := rt.ExecStep(ctx, ExecSpec{Name: "test", WorkDir: "/work", Command: []string{"/bin/sh", "-c", `echo ready; exec sleep 30`}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = h.Kill(); _ = h.Output().Close() })
	line, err := bufio.NewReader(h.Output()).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "ready\n", line, "logs must arrive before the exec exits")
	cancel(nil)
	_, err = h.Wait(t.Context())
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, h.Kill())
}

func TestCLICleanupIgnoresOnlySandboxAbsence(t *testing.T) {
	rt := shellRuntime(t)
	require.NoError(t, rt.StopSandbox(t.Context(), "test"))
	require.NoError(t, rt.RemoveSandbox(t.Context(), "test"))
	require.ErrorContains(t, rt.RemoveSandbox(t.Context(), "broken"), "libkrunfw not found")
}

func shellRuntime(t *testing.T) CLIRuntime {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the test CLI shim uses a POSIX shell")
	}
	shim := writeTestFile(t, t.TempDir(), "msb", `#!/bin/sh
set -e
[ "$1" = --local ]
shift
case "$1" in
stop) echo "error: sandbox '$4' is already stopped" >&2; exit 1 ;;
rm) case "$3" in
  broken) echo 'error: libkrunfw not found' >&2 ;;
  *) echo "error: sandbox not found: $3" >&2 ;;
  esac; exit 1 ;;
exec) shift 2 ;;
*) exit 90 ;;
esac
while [ "$1" != -- ]; do
  case "$1" in
  -w) shift 2 ;;
  -e) case "$2" in TOKEN=*) exit 91 ;; esac; export "$2"; shift 2 ;;
  --stream|--no-stdin) shift ;;
  *) exit 92 ;;
  esac
done
shift
exec "$@"
`)
	require.NoError(t, os.Chmod(shim, 0o700))
	return CLIRuntime{Binary: shim}
}

func writeTestFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	name = filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(name, []byte(body), 0o600))
	return name
}
