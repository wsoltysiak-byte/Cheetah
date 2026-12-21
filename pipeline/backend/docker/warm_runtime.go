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
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/docker/pool"
	backend_types "github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
)

const (
	execInspectTimeout      = 30 * time.Second
	execInspectInitialDelay = 10 * time.Millisecond
	execInspectMaxDelay     = 250 * time.Millisecond
	execInspectRetryFactor  = 2
)

var errWarmExecClosed = errors.New("warm exec closed before completion")

// dockerWarmRuntime implements pool.Runtime on top of the Docker Engine API.
//
// A warm entry is a stopped container whose PID 1 sleeps during the lease.
// Steps run as execs. A stop (SIGKILL, no grace) kills every process in the
// container's PID namespace and tears down the container mount namespace, so
// all tmpfs mounts are discarded. The root filesystem is read-only, and Docker
// injects /etc/{resolv.conf,hosts,hostname} as read-only bind mounts when
// ReadonlyRootfs is set (daemon/container NetworkMounts), so nothing outside
// tmpfs and the optional workflow volume can carry state between steps.
type dockerWarmRuntime struct {
	client client.APIClient
	host   container.HostConfig
}

var _ pool.Runtime = dockerWarmRuntime{}

func (r dockerWarmRuntime) Create(ctx context.Context, spec pool.Spec) (string, error) {
	tmpfs := map[string]string{
		"/tmp":     "rw,nosuid,nodev,mode=1777",
		"/var/tmp": "rw,nosuid,nodev,mode=1777",
		"/root":    "rw,nosuid,nodev,mode=0700",
		"/run":     "rw,nosuid,nodev,mode=0755",
	}
	host := r.host
	host.Privileged = false
	host.AutoRemove = false
	host.RestartPolicy = container.RestartPolicy{}
	host.NetworkMode = ""
	host.PidMode = ""
	host.IpcMode = container.IPCModePrivate
	host.ReadonlyRootfs = true
	host.Binds = nil
	host.Mounts = nil
	host.VolumesFrom = nil
	host.Links = nil
	host.LogConfig = container.LogConfig{Type: "none"}
	if spec.WorkspaceVolume != "" {
		host.Binds = []string{spec.WorkspaceVolume + ":" + spec.Key.WorkspaceDir}
	} else if spec.Key.WorkspaceDir != "" {
		tmpfs[spec.Key.WorkspaceDir] = "rw,nosuid,nodev,mode=0755"
	}
	host.Tmpfs = tmpfs

	cfg := &container.Config{
		Image:      spec.Key.ImageID,
		WorkingDir: "/",
		Entrypoint: []string{"/bin/sh", "-c", "exec sleep 2147483647"},
		Healthcheck: &container.HealthConfig{
			Test: []string{"NONE"},
		},
	}
	// Keep a cleanup handle if Docker creates the container but the client
	// loses the response. A name conflict never gives us ownership.
	name := "cheetah-warm-" + rand.Text()
	res, err := r.client.ContainerCreate(ctx, client.ContainerCreateOptions{Name: name, Config: cfg, HostConfig: &host})
	if errdefs.IsConflict(err) {
		return "", err
	}
	if res.ID == "" {
		return name, err
	}
	return res.ID, err
}

func (r dockerWarmRuntime) Start(ctx context.Context, id string) error {
	_, err := r.client.ContainerStart(ctx, id, client.ContainerStartOptions{})
	return err
}

func (r dockerWarmRuntime) Connect(ctx context.Context, id string, conn backend_types.Conn) error {
	_, err := r.client.NetworkConnect(ctx, conn.Name, client.NetworkConnectOptions{
		Container:      id,
		EndpointConfig: &network.EndpointSettings{Aliases: conn.Aliases},
	})
	return err
}

func (r dockerWarmRuntime) Disconnect(ctx context.Context, id, networkID string) error {
	_, err := r.client.NetworkDisconnect(ctx, networkID, client.NetworkDisconnectOptions{Container: id, Force: true})
	// A missing network is not equivalent to a successful disconnect: the
	// stopped container can still have that endpoint in its saved settings.
	if err == nil || strings.Contains(err.Error(), "is not connected to") {
		return nil
	}
	return err
}

// Reset kills every process in the container and verifies it is stopped.
func (r dockerWarmRuntime) Reset(ctx context.Context, id string) error {
	zero := 0
	_, err := r.client.ContainerStop(ctx, id, client.ContainerStopOptions{Timeout: &zero})
	if err != nil && !errdefs.IsNotModified(err) {
		return fmt.Errorf("stop warm container: %w", err)
	}
	info, err := r.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return fmt.Errorf("verify warm container stop: %w", err)
	}
	st := info.Container.State
	if st == nil || st.Running || st.Paused || st.Restarting || st.Dead || st.Status != container.StateExited {
		return errors.New("warm container did not stop")
	}
	return nil
}

func (r dockerWarmRuntime) Remove(ctx context.Context, id string) error {
	_, err := r.client.ContainerRemove(ctx, id, client.ContainerRemoveOptions{RemoveVolumes: true, Force: true})
	if err != nil && !errdefs.IsNotFound(err) {
		return err
	}
	return nil
}

// warmExec is one command executed in a warm container.
type warmExec struct {
	c      client.APIClient
	execID string
	resp   client.HijackedResponse

	ctx    context.Context
	cancel context.CancelCauseFunc

	pr *io.PipeReader
	pw *io.PipeWriter

	copyDone chan struct{} // closed when the output stream ended
	copyErr  error         // valid after copyDone

	closeOnce sync.Once
}

// startWarmExec creates an exec in the container and attaches to its output.
// If mayHaveRun is true, the command may have started and must not be replayed.
func startWarmExec(ctx context.Context, c client.APIClient, containerID string, conf *container.Config) (run *warmExec, mayHaveRun bool, err error) {
	created, err := c.ExecCreate(ctx, containerID, client.ExecCreateOptions{
		User:         conf.User,
		AttachStdout: true,
		AttachStderr: true,
		Env:          conf.Env,
		WorkingDir:   conf.WorkingDir,
		Cmd:          conf.Entrypoint,
	})
	if err != nil {
		return nil, false, fmt.Errorf("create warm exec: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	attached, err := c.ExecAttach(ctx, created.ID, client.ExecAttachOptions{})
	if err != nil {
		return nil, true, fmt.Errorf("attach warm exec: %w", err)
	}

	// The attach call is over; the log stream lives until the exec is closed.
	execCtx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	pr, pw := io.Pipe()
	w := &warmExec{
		c:        c,
		execID:   created.ID,
		resp:     attached.HijackedResponse,
		ctx:      execCtx,
		cancel:   cancel,
		pr:       pr,
		pw:       pw,
		copyDone: make(chan struct{}),
	}
	context.AfterFunc(execCtx, w.abort)
	go w.copy()
	return w, true, nil
}

func (w *warmExec) copy() {
	_, err := stdcopy.StdCopy(w.pw, w.pw, w.resp.Reader)
	if err != nil && w.ctx.Err() != nil {
		err = errWarmExecClosed
	}
	w.copyErr = err
	w.pw.CloseWithError(err) // nil closes with io.EOF
	close(w.copyDone)
	w.resp.Close()
}

// abort tears down the connection if the stream has not finished.
func (w *warmExec) abort() {
	select {
	case <-w.copyDone:
		return
	default:
	}
	w.pr.CloseWithError(errWarmExecClosed)
	w.resp.Close()
}

func (w *warmExec) tail() io.ReadCloser { return w.pr }

func (w *warmExec) close() {
	w.closeOnce.Do(func() {
		w.cancel(nil)
		w.abort()
		w.resp.Close()
	})
}

// afterClosed runs f once the exec is canceled.
func (w *warmExec) afterClosed(f func()) (stop func() bool) {
	return context.AfterFunc(w.ctx, f)
}

func (w *warmExec) wait(ctx context.Context) (int, error) {
	select {
	case <-w.copyDone:
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-w.ctx.Done():
		return 0, w.ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if w.copyErr != nil {
		return 0, fmt.Errorf("warm exec output stream: %w", w.copyErr)
	}

	ctx, cancel := context.WithTimeout(ctx, execInspectTimeout)
	defer cancel()
	stop := w.afterClosed(cancel)
	defer stop()
	delay := execInspectInitialDelay
	for {
		res, err := w.c.ExecInspect(ctx, w.execID, client.ExecInspectOptions{})
		if err != nil {
			return 0, fmt.Errorf("inspect warm exec: %w", err)
		}
		if !res.Running {
			return res.ExitCode, nil
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return 0, fmt.Errorf("warm exec still running after output ended: %w", ctx.Err())
		}
		delay = min(delay*execInspectRetryFactor, execInspectMaxDelay)
	}
}
