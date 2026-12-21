// Copyright 2026 Woodpecker Authors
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

package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/image"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/docker/pool"
	backend_types "github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
)

const warmTestImage = "alpine:3.22"

func TestDockerWarmPoolConfiguration(t *testing.T) {
	for _, prefix := range []string{"CHEETAH_", "WOODPECKER_"} {
		t.Run(prefix, func(t *testing.T) {
			for _, name := range []string{"WARM_POOL", "WARM_POOL_MAX_SIZE", "WARM_POOL_PER_IMAGE", "WARM_POOL_IDLE_TTL", "WARM_POOL_IMAGES"} {
				for _, alias := range []string{"CHEETAH_", "WOODPECKER_"} {
					key := alias + "BACKEND_DOCKER_" + name
					t.Setenv(key, "")
					require.NoError(t, os.Unsetenv(key))
				}
			}
			t.Setenv(prefix+"BACKEND_DOCKER_WARM_POOL", "true")
			t.Setenv(prefix+"BACKEND_DOCKER_WARM_POOL_MAX_SIZE", "6")
			t.Setenv(prefix+"BACKEND_DOCKER_WARM_POOL_PER_IMAGE", "3")
			t.Setenv(prefix+"BACKEND_DOCKER_WARM_POOL_IDLE_TTL", "1m")
			t.Setenv(prefix+"BACKEND_DOCKER_WARM_POOL_IMAGES", warmTestImage+",busybox:stable")
			cmd := &cli.Command{Flags: freshFlags(t, Flags), Action: func(_ context.Context, cmd *cli.Command) error {
				conf, err := configFromCli(cmd)
				require.NoError(t, err)
				assert.Equal(t, &pool.Config{MaxSize: 6, PerImage: 3, IdleTTL: time.Minute, Images: []string{warmTestImage, "busybox:stable"}}, conf.warmPool)
				return nil
			}}
			require.NoError(t, cmd.Run(t.Context(), []string{"agent"}))
		})
	}
}

func TestDockerWarmPoolLoad(t *testing.T) {
	for _, tc := range []struct {
		name        string
		daemonOS    string
		args        []string
		wantPool    bool
		allowsImage bool
	}{
		{name: "disabled by default", daemonOS: "linux"},
		{name: "enabled with no allowed images", daemonOS: "linux", args: []string{"--" + warmPoolFlag}, wantPool: true},
		{name: "Linux daemon accepts allowlisted image", daemonOS: "linux", args: []string{"--" + warmPoolFlag, "--" + warmPoolImagesFlag + "=" + warmTestImage}, wantPool: true, allowsImage: true},
		{name: "non-Linux daemon stays cold", daemonOS: "windows", args: []string{"--" + warmPoolFlag, "--" + warmPoolImagesFlag + "=" + warmTestImage}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, prefix := range []string{"CHEETAH_", "WOODPECKER_"} {
				for _, name := range []string{"BACKEND_DOCKER_WARM_POOL", "BACKEND_DOCKER_WARM_POOL_IMAGES"} {
					env := prefix + name
					t.Setenv(env, "")
					require.NoError(t, os.Unsetenv(env))
				}
			}
			srv := httptest.NewServer(&fakeDaemon{osType: tc.daemonOS})
			t.Cleanup(srv.Close)
			e := &docker{}
			cmd := &cli.Command{Flags: freshFlags(t, Flags), Action: func(ctx context.Context, cmd *cli.Command) error {
				_, err := e.Load(context.WithValue(ctx, backend_types.CliCommand, cmd))
				return err
			}}
			host := "tcp://" + srv.Listener.Addr().String()
			require.NoError(t, cmd.Run(t.Context(), append([]string{"agent", "--backend-docker-host", host}, tc.args...)))
			t.Cleanup(func() { require.NoError(t, e.Close(context.WithoutCancel(t.Context()))) })
			if tc.wantPool {
				require.NotNil(t, e.warmPool)
				assert.Equal(t, tc.allowsImage, e.warmPool.Allows(warmTestImage))
			} else {
				assert.Nil(t, e.warmPool)
			}
		})
	}
}

type warmFakeContainer struct {
	created client.ContainerCreateOptions
	files   string
}

type warmFakeAPI struct {
	fakeWorkflowAPI
	t                                                    *testing.T
	state                                                map[string]warmFakeContainer
	byExec                                               map[string]string
	execFor                                              []string
	execOpts                                             []client.ExecCreateOptions
	inspectImage                                         int
	exit                                                 int
	execErr, attachErr, waitErr, resetErr, disconnectErr error
	imageVolumes                                         map[string]struct{}
	onExec                                               func(warmFakeContainer, client.ExecCreateOptions)
}

func (f *warmFakeAPI) ImageInspect(context.Context, string, ...client.ImageInspectOption) (client.ImageInspectResult, error) {
	f.inspectImage++
	var result image.InspectResponse
	if err := json.Unmarshal([]byte(`{"Id":"sha256:image-id","Os":"linux","Config":{}}`), &result); err != nil {
		return client.ImageInspectResult{}, err
	}
	result.Config.Volumes = f.imageVolumes
	return client.ImageInspectResult{InspectResponse: result}, nil
}

func (f *warmFakeAPI) NetworkCreate(_ context.Context, name string, _ client.NetworkCreateOptions) (client.NetworkCreateResult, error) {
	return client.NetworkCreateResult{ID: "id-" + name}, nil
}

func (f *warmFakeAPI) NetworkConnect(_ context.Context, network string, opts client.NetworkConnectOptions) (client.NetworkConnectResult, error) {
	var alias string
	if opts.EndpointConfig != nil {
		alias = strings.Join(opts.EndpointConfig.Aliases, ",")
	}
	f.calls = append(f.calls, fmt.Sprintf("connect %s %s %s", opts.Container, network, alias))
	return client.NetworkConnectResult{}, nil
}

func (f *warmFakeAPI) NetworkDisconnect(_ context.Context, network string, opts client.NetworkDisconnectOptions) (client.NetworkDisconnectResult, error) {
	f.calls = append(f.calls, fmt.Sprintf("disconnect %s %s", opts.Container, network))
	return client.NetworkDisconnectResult{}, f.disconnectErr
}

func (f *warmFakeAPI) ContainerCreate(_ context.Context, opts client.ContainerCreateOptions) (client.ContainerCreateResult, error) {
	f.containerCreates = append(f.containerCreates, opts)
	id := fmt.Sprintf("container-%d", len(f.containerCreates))
	f.state[id] = warmFakeContainer{created: opts, files: f.t.TempDir()}
	return client.ContainerCreateResult{ID: id}, nil
}

func (f *warmFakeAPI) ContainerStop(_ context.Context, id string, _ client.ContainerStopOptions) (client.ContainerStopResult, error) {
	f.removeMu.Lock()
	defer f.removeMu.Unlock()
	f.calls = append(f.calls, "stop "+id)
	if f.resetErr != nil {
		return client.ContainerStopResult{}, f.resetErr
	}
	state, ok := f.state[id]
	if !ok {
		return client.ContainerStopResult{}, nil
	}
	// Model the Docker reset boundary: only tmpfs configured at create time
	// loses its files when the container stops.
	for target := range state.created.HostConfig.Tmpfs {
		require.NoError(f.t, os.RemoveAll(filepath.Join(state.files, target)))
	}
	return client.ContainerStopResult{}, nil
}

func (f *warmFakeAPI) ContainerInspect(context.Context, string, client.ContainerInspectOptions) (client.ContainerInspectResult, error) {
	return client.ContainerInspectResult{Container: container.InspectResponse{
		State: &container.State{Status: container.StateExited},
	}}, nil
}

func (f *warmFakeAPI) ContainerRemove(_ context.Context, id string, opts client.ContainerRemoveOptions) (client.ContainerRemoveResult, error) {
	f.removeMu.Lock()
	defer f.removeMu.Unlock()
	if _, warm := f.state[id]; warm {
		assert.True(f.t, opts.Force)
		delete(f.state, id)
	}
	f.calls = append(f.calls, "remove "+id)
	return client.ContainerRemoveResult{}, nil
}

func (f *warmFakeAPI) ExecCreate(_ context.Context, id string, opts client.ExecCreateOptions) (client.ExecCreateResult, error) {
	f.execFor = append(f.execFor, id)
	f.execOpts = append(f.execOpts, opts)
	exec := fmt.Sprintf("exec-%d", len(f.execFor))
	f.byExec[exec] = id
	return client.ExecCreateResult{ID: exec}, f.execErr
}

func (f *warmFakeAPI) ExecAttach(_ context.Context, id string, _ client.ExecAttachOptions) (client.ExecAttachResult, error) {
	if f.attachErr != nil {
		return client.ExecAttachResult{}, f.attachErr
	}
	if f.onExec != nil {
		f.onExec(f.state[f.byExec[id]], f.execOpts[len(f.execOpts)-1])
	}
	conn, peer := net.Pipe()
	require.NoError(f.t, peer.Close())
	var logs []byte
	logs = appendWarmFrame(logs, stdcopy.Stdout, "stdout\n")
	logs = appendWarmFrame(logs, stdcopy.Stderr, "stderr\n")
	return client.ExecAttachResult{Conn: conn, Reader: bufio.NewReader(bytes.NewReader(logs))}, nil
}

func appendWarmFrame(dst []byte, stream stdcopy.StdType, data string) []byte {
	dst = append(dst, byte(stream), 0, 0, 0)
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(data)))
	return append(dst, data...)
}

func (f *warmFakeAPI) ExecInspect(_ context.Context, id string, _ client.ExecInspectOptions) (client.ExecInspectResult, error) {
	return client.ExecInspectResult{ID: id, ContainerID: f.byExec[id], ExitCode: f.exit}, f.waitErr
}

func fakeWarmBackend(t *testing.T, enabled bool) (*docker, *warmFakeAPI) {
	t.Helper()
	f := &warmFakeAPI{t: t, state: make(map[string]warmFakeContainer), byExec: make(map[string]string)}
	e := &docker{client: f}
	e.info.OSType = "linux"
	if enabled {
		e.warmPool = pool.New(context.WithoutCancel(t.Context()), dockerWarmRuntime{client: f}, pool.Config{
			MaxSize: 8, PerImage: 8, IdleTTL: time.Minute, Images: []string{warmTestImage},
		})
	}
	t.Cleanup(func() { require.NoError(t, e.Close(context.WithoutCancel(t.Context()))) })
	return e, f
}

func newWarmStep(task, id string, repo int64) *backend_types.Step {
	return &backend_types.Step{
		UUID: id, Name: id, Image: warmTestImage, Type: backend_types.StepTypeCommands,
		Commands: []string{"echo build"}, Cache: &backend_types.CacheContext{RepoID: repo, Trusted: true},
		Networks: []backend_types.Conn{{Name: task + "-net", Aliases: []string{id}}},
	}
}

func setupWarmTestWorkflow(t *testing.T, e *docker, task string, steps ...*backend_types.Step) *backend_types.Config {
	t.Helper()
	conf := &backend_types.Config{Volume: task + "-volume", Network: task + "-net", Stages: []*backend_types.Stage{{Steps: steps}}}
	require.NoError(t, e.SetupWorkflow(t.Context(), conf, task))
	return conf
}

func readWarmLogs(t *testing.T, ctx context.Context, e *docker, task string, step *backend_types.Step) {
	t.Helper()
	r, err := e.TailStep(ctx, step, task)
	require.NoError(t, err)
	out, err := io.ReadAll(r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	assert.Equal(t, "stdout\nstderr\n", string(out))
}

func finishWarmStep(t *testing.T, e *docker, task string, step *backend_types.Step) {
	t.Helper()
	readWarmLogs(t, t.Context(), e, task, step)
	state, err := e.WaitStep(t.Context(), step, task)
	require.NoError(t, err)
	assert.Equal(t, &backend_types.State{Exited: true}, state)
	require.NoError(t, e.DestroyStep(t.Context(), step, task))
}

func TestDockerWarmStepReuseScrubsSecrets(t *testing.T) {
	e, f := fakeWarmBackend(t, true)
	first := newWarmStep("a", "first", 42)
	first.WorkspaceBase = "/workspace"
	first.Environment = map[string]string{"API_TOKEN": "super-secret-123"}
	setupWarmTestWorkflow(t, e, "a", first)
	credentials := []string{"tmp/.netrc", "var/tmp/token", "root/.git-credentials", "root/.docker/config.json", "workspace/token"}
	f.onExec = func(c warmFakeContainer, opts client.ExecCreateOptions) {
		require.True(t, c.created.HostConfig.ReadonlyRootfs)
		require.NotContains(t, c.created.Config.Env, "API_TOKEN=super-secret-123")
		require.Contains(t, opts.Env, "API_TOKEN=super-secret-123")
		for _, credential := range credentials {
			name := filepath.Join(c.files, credential)
			require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o700))
			require.NoError(t, os.WriteFile(name, []byte("super-secret-123"), 0o600))
		}
	}
	require.NoError(t, e.StartStep(t.Context(), first, "a"))
	finishWarmStep(t, e, "a", first)
	require.NoError(t, e.DestroyStep(t.Context(), first, "a"))
	assert.Equal(t, []string{"volume-create", "container-start", "connect container-1 id-a-net first", "stop container-1", "disconnect container-1 id-a-net"}, f.calls)

	second := newWarmStep("b", "second", 42)
	second.WorkspaceBase = first.WorkspaceBase
	setupWarmTestWorkflow(t, e, "b", second)
	f.onExec = func(c warmFakeContainer, opts client.ExecCreateOptions) {
		for _, env := range append(append([]string(nil), c.created.Config.Env...), opts.Env...) {
			assert.False(t, strings.HasPrefix(env, "API_TOKEN="))
			assert.NotContains(t, env, "super-secret-123")
		}
		for _, credential := range credentials {
			_, err := os.Stat(filepath.Join(c.files, credential))
			require.ErrorIs(t, err, os.ErrNotExist, credential)
		}
	}
	require.NoError(t, e.StartStep(t.Context(), second, "b"))
	finishWarmStep(t, e, "b", second)
	assert.Equal(t, []string{"container-1", "container-1"}, f.execFor)
	assert.Contains(t, f.calls, "connect container-1 id-b-net second")
	assert.Contains(t, f.calls, "disconnect container-1 id-b-net")

	third := newWarmStep("c", "third", 77)
	third.WorkspaceBase = first.WorkspaceBase
	third.Environment = map[string]string{"CI_REPO_ID": "42"}
	setupWarmTestWorkflow(t, e, "c", third)
	require.NoError(t, e.StartStep(t.Context(), third, "c"))
	finishWarmStep(t, e, "c", third)
	assert.Equal(t, []string{"container-1", "container-1", "container-2"}, f.execFor)
	require.NoError(t, e.Close(t.Context()))
	require.NoError(t, e.Close(t.Context()))
	assert.Empty(t, f.state)
}

func TestDockerWarmStepWorkspaceScope(t *testing.T) {
	e, f := fakeWarmBackend(t, true)
	first, second, other := newWarmStep("a", "first", 42), newWarmStep("a", "second", 42), newWarmStep("b", "other", 42)
	for _, step := range []*backend_types.Step{first, second, other} {
		step.WorkspaceBase = "/cheetah"
		step.Volumes = []string{strings.TrimSuffix(step.Networks[0].Name, "-net") + "-volume:/cheetah"}
	}
	a := setupWarmTestWorkflow(t, e, "a", first, second)
	b := setupWarmTestWorkflow(t, e, "b", other)
	for _, step := range []*backend_types.Step{first, second, other} {
		task := strings.TrimSuffix(step.Networks[0].Name, "-net")
		require.NoError(t, e.StartStep(t.Context(), step, task))
		finishWarmStep(t, e, task, step)
	}
	assert.Equal(t, []string{"container-1", "container-1", "container-2"}, f.execFor)
	require.NoError(t, e.DestroyWorkflow(t.Context(), a, "a"))
	remove := slices.Index(f.calls, "remove container-1")
	volume := slices.Index(f.calls, "volume-remove")
	require.GreaterOrEqual(t, remove, 0)
	assert.Greater(t, volume, remove, "remove the idle container before its named workspace")
	require.NoError(t, e.DestroyWorkflow(t.Context(), a, "a"))
	assert.NotContains(t, f.state, "container-1")
	assert.Contains(t, f.state, "container-2")
	require.NoError(t, e.DestroyWorkflow(t.Context(), b, "b"))
	assert.Empty(t, f.state)
}

func TestDockerWarmStepColdFallback(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*backend_types.Step, *warmFakeAPI)
	}{
		{name: "disabled"},
		{name: "not allowlisted", change: func(s *backend_types.Step, _ *warmFakeAPI) { s.Image = "other:latest" }},
		{name: "no authoritative repo", change: func(s *backend_types.Step, _ *warmFakeAPI) {
			s.Cache = nil
			s.Environment = map[string]string{"CI_REPO_ID": "42"}
		}},
		{name: "untrusted", change: func(s *backend_types.Step, _ *warmFakeAPI) { s.Cache.Trusted = false }},
		{name: "privileged", change: func(s *backend_types.Step, _ *warmFakeAPI) { s.Privileged = true }},
		{name: "service", change: func(s *backend_types.Step, _ *warmFakeAPI) { s.Type = backend_types.StepTypeService }},
		{name: "detached", change: func(s *backend_types.Step, _ *warmFakeAPI) { s.Detached = true }},
		{name: "host mount", change: func(s *backend_types.Step, _ *warmFakeAPI) { s.Volumes = []string{"/etc:/host"} }},
		{name: "device", change: func(s *backend_types.Step, _ *warmFakeAPI) { s.Devices = []string{"/dev/null:/dev/null"} }},
		{name: "extra host", change: func(s *backend_types.Step, _ *warmFakeAPI) {
			s.ExtraHosts = []backend_types.HostAlias{{Name: "db", IP: "127.0.0.1"}}
		}},
		{name: "network mode", change: func(s *backend_types.Step, _ *warmFakeAPI) { s.NetworkMode = "host" }},
		{name: "custom network", change: func(s *backend_types.Step, _ *warmFakeAPI) {
			s.Networks = append(s.Networks, backend_types.Conn{Name: "custom"})
		}},
		{name: "image volume", change: func(_ *backend_types.Step, f *warmFakeAPI) { f.imageVolumes = map[string]struct{}{"/data": {}} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f := fakeWarmBackend(t, tc.change != nil)
			step := newWarmStep("a", "cold", 42)
			if tc.change != nil {
				tc.change(step, f)
			}
			setupWarmTestWorkflow(t, e, "a", step)
			require.NoError(t, e.StartStep(t.Context(), step, "a"))
			require.Len(t, f.containerCreates, 1)
			assert.Equal(t, toContainerName(step), f.containerCreates[0].Name)
			assert.Empty(t, f.execFor)
			if tc.name != "image volume" {
				assert.Zero(t, f.inspectImage)
			}
		})
	}
}

func TestDockerWarmStepDiscardsTaintedContainers(t *testing.T) {
	for _, reason := range []string{"exit", "wait error", "cancel", "deadline", "scrub", "disconnect", "destroy without wait", "ambiguous attach"} {
		t.Run(reason, func(t *testing.T) {
			e, f := fakeWarmBackend(t, true)
			first := newWarmStep("a", "first", 42)
			conf := setupWarmTestWorkflow(t, e, "a", first)
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			if reason == "ambiguous attach" {
				f.attachErr = errors.New(reason)
				require.Error(t, e.StartStep(ctx, first, "a"))
				require.Len(t, f.containerCreates, 1, "must not replay a command after an ambiguous attach failure")
			} else {
				require.NoError(t, e.StartStep(ctx, first, "a"))
				readWarmLogs(t, ctx, e, "a", first)
				switch reason {
				case "exit":
					f.exit = 3
				case "wait error":
					f.waitErr = errors.New(reason)
				case "cancel":
					cancel(nil)
				case "deadline":
					var stop context.CancelFunc
					ctx, stop = context.WithDeadline(ctx, time.Now().Add(-time.Second))
					defer stop()
				case "scrub":
					f.resetErr = errors.New(reason)
				case "disconnect":
					f.disconnectErr = errors.New(reason)
				}
				if reason != "destroy without wait" {
					state, err := e.WaitStep(ctx, first, "a")
					if f.waitErr != nil || ctx.Err() != nil {
						require.Error(t, err)
					} else {
						require.NoError(t, err)
						assert.Equal(t, f.exit, state.ExitCode)
					}
				}
				if reason != "destroy without wait" {
					_ = e.DestroyStep(t.Context(), first, "a")
				}
			}
			require.NoError(t, e.DestroyWorkflow(t.Context(), conf, "a"))
			assert.NotContains(t, f.state, "container-1")
			assert.Contains(t, f.calls, "disconnect container-1 id-a-net")
			f.exit, f.attachErr, f.waitErr, f.resetErr, f.disconnectErr = 0, nil, nil, nil, nil
			second := newWarmStep("b", "second", 42)
			setupWarmTestWorkflow(t, e, "b", second)
			require.NoError(t, e.StartStep(t.Context(), second, "b"))
			finishWarmStep(t, e, "b", second)
			assert.Equal(t, []string{"container-1", "container-2"}, f.execFor)
		})
	}
}
