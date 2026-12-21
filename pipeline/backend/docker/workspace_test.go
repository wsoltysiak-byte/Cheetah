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
	"context"
	"errors"
	"io"
	"iter"
	"os"
	"reflect"
	"sync"
	"testing"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/jsonstream"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/system"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
	backend_types "github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
)

// fakeWorkflowAPI records the Docker calls made over a workflow's lifetime.
type fakeWorkflowAPI struct {
	client.APIClient // unused methods panic on purpose

	removeMu         sync.Mutex
	calls            []string
	volumeCreate     client.VolumeCreateOptions
	volumeCreateErr  error
	containerCreates []client.ContainerCreateOptions
	missingImage     bool
	pulledImage      string
	started          []string
	startErr         error
	removedHolder    string
	removeHolderErr  error
	removeStepErr    error
	removedVolume    string
	removedNetwork   string
}

func (f *fakeWorkflowAPI) VolumeCreate(_ context.Context, opts client.VolumeCreateOptions) (client.VolumeCreateResult, error) {
	f.calls = append(f.calls, "volume-create")
	f.volumeCreate = opts
	return client.VolumeCreateResult{}, f.volumeCreateErr
}

func (f *fakeWorkflowAPI) ContainerCreate(_ context.Context, opts client.ContainerCreateOptions) (client.ContainerCreateResult, error) {
	f.calls = append(f.calls, "container-create")
	f.containerCreates = append(f.containerCreates, opts)
	if f.missingImage {
		f.missingImage = false
		return client.ContainerCreateResult{}, errdefs.ErrNotFound.WithMessage("No such image: " + opts.Config.Image)
	}
	return client.ContainerCreateResult{}, nil
}

func (f *fakeWorkflowAPI) ImagePull(_ context.Context, image string, _ client.ImagePullOptions) (client.ImagePullResponse, error) {
	f.calls = append(f.calls, "image-pull")
	f.pulledImage = image
	return fakePull{}, nil
}

func (f *fakeWorkflowAPI) ContainerStart(_ context.Context, name string, _ client.ContainerStartOptions) (client.ContainerStartResult, error) {
	f.calls = append(f.calls, "container-start")
	f.started = append(f.started, name)
	return client.ContainerStartResult{}, f.startErr
}

func (f *fakeWorkflowAPI) NetworkCreate(context.Context, string, client.NetworkCreateOptions) (client.NetworkCreateResult, error) {
	f.calls = append(f.calls, "network-create")
	return client.NetworkCreateResult{}, nil
}

func (f *fakeWorkflowAPI) ContainerStop(context.Context, string, client.ContainerStopOptions) (client.ContainerStopResult, error) {
	return client.ContainerStopResult{}, nil
}

func (f *fakeWorkflowAPI) ContainerKill(context.Context, string, client.ContainerKillOptions) (client.ContainerKillResult, error) {
	return client.ContainerKillResult{}, nil
}

func (f *fakeWorkflowAPI) ContainerInspect(context.Context, string, client.ContainerInspectOptions) (client.ContainerInspectResult, error) {
	return client.ContainerInspectResult{Container: container.InspectResponse{State: &container.State{}}}, nil
}

func (f *fakeWorkflowAPI) ContainerRemove(_ context.Context, name string, opts client.ContainerRemoveOptions) (client.ContainerRemoveResult, error) {
	f.removeMu.Lock()
	defer f.removeMu.Unlock()

	f.calls = append(f.calls, "container-remove")
	if name != workspaceHolderName(testWorkspaceVolume) {
		return client.ContainerRemoveResult{}, f.removeStepErr
	}
	if !opts.Force {
		return client.ContainerRemoveResult{}, errors.New("workspace holder must be removed with force")
	}
	f.removedHolder = name
	return client.ContainerRemoveResult{}, f.removeHolderErr
}

func (f *fakeWorkflowAPI) VolumeRemove(_ context.Context, name string, _ client.VolumeRemoveOptions) (client.VolumeRemoveResult, error) {
	f.calls = append(f.calls, "volume-remove")
	f.removedVolume = name
	return client.VolumeRemoveResult{}, nil
}

func (f *fakeWorkflowAPI) NetworkRemove(_ context.Context, name string, _ client.NetworkRemoveOptions) (client.NetworkRemoveResult, error) {
	f.calls = append(f.calls, "network-remove")
	f.removedNetwork = name
	return client.NetworkRemoveResult{}, nil
}

type fakePull struct{}

func (fakePull) Read([]byte) (int, error) { return 0, io.EOF }
func (fakePull) Close() error             { return nil }
func (fakePull) Wait(context.Context) error {
	return nil
}

func (fakePull) JSONMessages(context.Context) iter.Seq2[jsonstream.Message, error] {
	return func(func(jsonstream.Message, error) bool) {}
}

const (
	testWorkspaceVolume = "wp_01test_default"
	testWorkflowNetwork = "wp_01test_default"
)

func newWorkflowEngine(api *fakeWorkflowAPI, conf config) *docker {
	return &docker{client: api, info: system.Info{OSType: "linux"}, config: conf}
}

func workflowConfig() *backend_types.Config {
	return &backend_types.Config{Volume: testWorkspaceVolume, Network: testWorkflowNetwork}
}

func TestSetupWorkflowWorkspaceVolume(t *testing.T) {
	tmpfsOpts := map[string]string{"type": "tmpfs", "device": "tmpfs"}
	tests := []struct {
		name       string
		conf       config
		driverOpts map[string]string
		holder     bool
	}{
		{name: "default disk", driverOpts: nil},
		{name: "size ignored without tmpfs", conf: config{workspaceTmpfsSize: "not-a-size"}, driverOpts: nil},
		{name: "tmpfs without size", conf: config{workspaceTmpfs: true}, driverOpts: tmpfsOpts, holder: true},
		{
			name:       "tmpfs with size",
			conf:       config{workspaceTmpfs: true, workspaceTmpfsSize: "2g"},
			driverOpts: map[string]string{"type": "tmpfs", "device": "tmpfs", "o": "size=2g"},
			holder:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := &fakeWorkflowAPI{}
			require.NoError(t, newWorkflowEngine(api, tt.conf).SetupWorkflow(t.Context(), workflowConfig(), "task"))

			assert.Equal(t, testWorkspaceVolume, api.volumeCreate.Name)
			assert.Equal(t, volumeDriver, api.volumeCreate.Driver)
			assert.Equal(t, tt.driverOpts, api.volumeCreate.DriverOpts)
			if !tt.holder {
				assert.Equal(t, []string{"volume-create", "network-create"}, api.calls)
				return
			}

			assert.Equal(t, []string{"volume-create", "container-create", "container-start", "network-create"}, api.calls)
			holder := api.containerCreates[0]
			assert.Equal(t, testWorkspaceVolume+"_tmpfs", holder.Name)
			assert.Equal(t, workspaceHolderImage, holder.Config.Image)
			assert.EqualValues(t, "none", holder.HostConfig.NetworkMode)
			assert.Equal(t, []mount.Mount{{
				Type:          mount.TypeVolume,
				Source:        testWorkspaceVolume,
				Target:        "/workspace",
				ReadOnly:      true,
				VolumeOptions: &mount.VolumeOptions{NoCopy: true},
			}}, holder.HostConfig.Mounts)
			assert.Equal(t, []string{holder.Name}, api.started)
		})
	}
}

func TestSetupWorkflowPullsMissingWorkspaceHolderImage(t *testing.T) {
	api := &fakeWorkflowAPI{missingImage: true}
	require.NoError(t, newWorkflowEngine(api, config{workspaceTmpfs: true}).SetupWorkflow(t.Context(), workflowConfig(), "task"))

	assert.Equal(t, workspaceHolderImage, api.pulledImage)
	assert.Equal(t, []string{"volume-create", "container-create", "image-pull", "container-create", "container-start", "network-create"}, api.calls)
}

func TestSetupWorkflowTmpfsErrors(t *testing.T) {
	tests := []struct {
		name  string
		conf  config
		api   *fakeWorkflowAPI
		os    string
		err   string
		calls []string
	}{
		{
			name:  "invalid size",
			conf:  config{workspaceTmpfs: true, workspaceTmpfsSize: "2gb"},
			api:   &fakeWorkflowAPI{},
			err:   `invalid backend-docker-workspace-tmpfs-size "2gb": expected a positive integer in bytes or with a k, m, or g suffix (e.g. 512m)`,
			calls: nil,
		},
		{
			name:  "non-linux daemon",
			conf:  config{workspaceTmpfs: true},
			api:   &fakeWorkflowAPI{},
			os:    "windows",
			err:   `tmpfs workspaces require a Linux Docker daemon (got "windows")`,
			calls: nil,
		},
		{
			name:  "volume create",
			conf:  config{workspaceTmpfs: true, workspaceTmpfsSize: "512m"},
			api:   &fakeWorkflowAPI{volumeCreateErr: errors.New("invalid option")},
			err:   `could not create tmpfs workspace volume "wp_01test_default": invalid option`,
			calls: []string{"volume-create"},
		},
		{
			name:  "mount overflow",
			conf:  config{workspaceTmpfs: true, workspaceTmpfsSize: "512m"},
			api:   &fakeWorkflowAPI{startErr: errors.New("no space left on device")},
			err:   `could not mount tmpfs workspace volume "wp_01test_default": could not start workspace holder (check tmpfs size and available memory): no space left on device`,
			calls: []string{"volume-create", "container-create", "container-start"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newWorkflowEngine(tt.api, tt.conf)
			if tt.os != "" {
				e.info.OSType = tt.os
			}
			err := e.SetupWorkflow(t.Context(), workflowConfig(), "task")
			assert.EqualError(t, err, tt.err)
			assert.Equal(t, tt.calls, tt.api.calls)
		})
	}
}

func TestSetupWorkflowDiskVolumeErrorIsUnchanged(t *testing.T) {
	createErr := errors.New("volume create failed")
	err := newWorkflowEngine(&fakeWorkflowAPI{volumeCreateErr: createErr}, config{}).SetupWorkflow(t.Context(), workflowConfig(), "task")
	assert.Same(t, createErr, err)
}

func TestDestroyWorkflowWorkspaceVolume(t *testing.T) {
	tests := []struct {
		name      string
		conf      config
		removeErr error
		calls     []string
		holder    string
	}{
		{name: "default disk", calls: []string{"volume-remove", "network-remove"}},
		{
			name:   "tmpfs",
			conf:   config{workspaceTmpfs: true},
			calls:  []string{"container-remove", "volume-remove", "network-remove"},
			holder: testWorkspaceVolume + "_tmpfs",
		},
		{
			name:      "tmpfs holder already gone",
			conf:      config{workspaceTmpfs: true},
			removeErr: errdefs.ErrNotFound.WithMessage("No such container"),
			calls:     []string{"container-remove", "volume-remove", "network-remove"},
			holder:    testWorkspaceVolume + "_tmpfs",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := &fakeWorkflowAPI{removeHolderErr: tt.removeErr}
			require.NoError(t, newWorkflowEngine(api, tt.conf).DestroyWorkflow(t.Context(), workflowConfig(), "task"))

			assert.Equal(t, tt.calls, api.calls)
			assert.Equal(t, tt.holder, api.removedHolder)
			assert.Equal(t, testWorkspaceVolume, api.removedVolume)
			assert.Equal(t, testWorkflowNetwork, api.removedNetwork)
		})
	}
}

func TestSplitWorkflowPreservesSharedWorkspace(t *testing.T) {
	api := &fakeWorkflowAPI{}
	engine := newWorkflowEngine(api, config{workspaceTmpfs: true})
	conf := workflowConfig()
	conf.SharedWorkspace = "/mnt/ci/run"

	require.NoError(t, engine.SetupWorkflow(t.Context(), conf, "task"))
	require.NoError(t, engine.DestroyWorkflow(t.Context(), conf, "task"))
	assert.Equal(t, []string{"network-create", "network-remove"}, api.calls)
}

func TestValidTmpfsSize(t *testing.T) {
	for _, size := range []string{"1", "1048576", "512k", "512K", "512m", "512M", "2g", "2G", "8589934591g"} {
		assert.True(t, validTmpfsSize(size), size)
	}
	for _, size := range []string{"", "0", "0m", "-1g", "+1g", "1.5g", "2gb", "2Gi", "2t", "50%", "g", " 2g", "8589934592g", "18446744073709551616"} {
		assert.False(t, validTmpfsSize(size), size)
	}
}

// Copy only exported flag fields so parsed state cannot leak between test runs.
func freshFlags(t *testing.T, flags []cli.Flag) []cli.Flag {
	t.Helper()
	fresh := make([]cli.Flag, len(flags))
	for i, flag := range flags {
		src := reflect.ValueOf(flag).Elem()
		dst := reflect.New(src.Type())
		for j := range src.NumField() {
			if src.Type().Field(j).IsExported() {
				dst.Elem().Field(j).Set(src.Field(j))
			}
		}
		cloned, ok := reflect.TypeAssert[cli.Flag](dst)
		require.True(t, ok, "cloned flag of type %T must implement cli.Flag", flag)
		fresh[i] = cloned
	}
	return fresh
}

func TestConfigFromCliWorkspaceTmpfs(t *testing.T) {
	tests := []struct {
		name  string
		env   map[string]string
		args  []string
		tmpfs bool
		size  string
	}{
		{name: "default"},
		{
			name:  "cheetah env",
			env:   map[string]string{"CHEETAH_BACKEND_DOCKER_WORKSPACE_TMPFS": "true", "CHEETAH_BACKEND_DOCKER_WORKSPACE_TMPFS_SIZE": "2g"},
			tmpfs: true,
			size:  "2g",
		},
		{
			name:  "woodpecker env",
			env:   map[string]string{"WOODPECKER_BACKEND_DOCKER_WORKSPACE_TMPFS": "true", "WOODPECKER_BACKEND_DOCKER_WORKSPACE_TMPFS_SIZE": "512m"},
			tmpfs: true,
			size:  "512m",
		},
		{
			name:  "flags",
			args:  []string{"--backend-docker-workspace-tmpfs", "--backend-docker-workspace-tmpfs-size", "1g"},
			tmpfs: true,
			size:  "1g",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, prefix := range []string{"CHEETAH", "WOODPECKER"} {
				for _, env := range []string{prefix + "_BACKEND_DOCKER_WORKSPACE_TMPFS", prefix + "_BACKEND_DOCKER_WORKSPACE_TMPFS_SIZE"} {
					t.Setenv(env, "")
					require.NoError(t, os.Unsetenv(env))
				}
			}
			for k, v := range tt.env {
				t.Setenv(k, v)
			}

			var conf config
			cmd := &cli.Command{
				Flags: freshFlags(t, Flags),
				Action: func(_ context.Context, c *cli.Command) error {
					var err error
					conf, err = configFromCli(c)
					return err
				},
			}
			require.NoError(t, cmd.Run(t.Context(), append([]string{"agent"}, tt.args...)))
			assert.Equal(t, tt.tmpfs, conf.workspaceTmpfs)
			assert.Equal(t, tt.size, conf.workspaceTmpfsSize)
		})
	}
}
