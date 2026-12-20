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
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/rs/zerolog/log"

	"github.com/wsoltysiak-byte/cheetah/v3/agent/gitmirror"
	backend_types "github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
)

// RunnerOption configures a Runner.
type RunnerOption func(*Runner)

// WithGitMirror serves plugin-git clone steps from the agent git mirror when
// the backend clones into a host directory (local backend). Other backends
// keep running the clone plugin.
func WithGitMirror(mirror *gitmirror.Manager) RunnerOption {
	return func(r *Runner) {
		if mirror == nil {
			return
		}
		if host, ok := r.backend.(backend_types.HostWorkspaceProvider); ok {
			r.backend = &gitMirrorBackend{Backend: r.backend, host: host, mirror: mirror}
		}
	}
}

// gitMirrorBackend runs eligible clone steps in-process from the git mirror
// and delegates everything else, including every clone the mirror cannot
// serve, to the wrapped backend.
type gitMirrorBackend struct {
	backend_types.Backend
	host   backend_types.HostWorkspaceProvider
	mirror *gitmirror.Manager
	steps  sync.Map // taskUUID/stepUUID -> *mirrorStep
}

type mirrorStep struct {
	output *io.PipeReader
	done   chan struct{}

	// set before done is closed
	err      error
	fallback bool

	// mu orders starting the fallback against DestroyStep.
	mu        sync.Mutex
	destroyed bool
}

func mirrorStepKey(taskUUID string, step *backend_types.Step) string {
	return taskUUID + "/" + step.UUID
}

func (b *gitMirrorBackend) StartStep(ctx context.Context, step *backend_types.Step, taskUUID string) error {
	if step.Type != backend_types.StepTypeClone || !gitmirror.IsGitPluginImage(step.Image) {
		return b.Backend.StartStep(ctx, step, taskUUID)
	}
	req, err := gitmirror.RequestFromEnvironment(step.Environment)
	if err != nil {
		log.Debug().Err(err).Str("step", step.Name).Msg("git mirror skipped")
		return b.Backend.StartStep(ctx, step, taskUUID)
	}
	if req.Workspace, err = b.host.HostWorkspace(taskUUID); err != nil {
		return b.Backend.StartStep(ctx, step, taskUUID)
	}

	reader, writer := io.Pipe()
	ms := &mirrorStep{output: reader, done: make(chan struct{})}
	b.steps.Store(mirrorStepKey(taskUUID, step), ms)
	go b.run(ctx, step, taskUUID, req, ms, writer)
	return nil
}

func (b *gitMirrorBackend) run(ctx context.Context, step *backend_types.Step, taskUUID string, req gitmirror.Request, ms *mirrorStep, out *io.PipeWriter) {
	defer out.Close()
	defer close(ms.done)

	_, err := b.mirror.Checkout(ctx, req, out)
	if err == nil {
		return
	}
	if ctx.Err() != nil {
		ms.err = context.Cause(ctx)
		return
	}
	if errors.Is(err, gitmirror.ErrUnsupported) {
		log.Debug().Err(err).Str("step", step.Name).Msg("git mirror skipped")
	} else {
		log.Warn().Err(err).Str("step", step.Name).Msg("git mirror failed, falling back to clone plugin")
	}
	fmt.Fprintf(out, "%v\ngit mirror: falling back to the clone plugin\n", err)

	ms.mu.Lock()
	if ms.destroyed {
		ms.mu.Unlock()
		ms.err = errors.New("step destroyed")
		return
	}
	err = b.Backend.StartStep(ctx, step, taskUUID)
	ms.fallback = err == nil
	ms.mu.Unlock()
	if err != nil {
		ms.err = err
		return
	}

	logs, err := b.Backend.TailStep(ctx, step, taskUUID)
	if err != nil {
		ms.err = err
		return
	}
	_, _ = io.Copy(out, logs)
	_ = logs.Close()
}

func (b *gitMirrorBackend) TailStep(ctx context.Context, step *backend_types.Step, taskUUID string) (io.ReadCloser, error) {
	if ms, ok := b.lookup(taskUUID, step); ok {
		return ms.output, nil
	}
	return b.Backend.TailStep(ctx, step, taskUUID)
}

func (b *gitMirrorBackend) WaitStep(ctx context.Context, step *backend_types.Step, taskUUID string) (*backend_types.State, error) {
	ms, ok := b.lookup(taskUUID, step)
	if !ok {
		return b.Backend.WaitStep(ctx, step, taskUUID)
	}
	select {
	case <-ms.done:
	case <-ctx.Done():
		return &backend_types.State{Exited: true, Error: ctx.Err()}, nil
	}
	switch {
	case ms.err != nil:
		return nil, ms.err
	case ms.fallback:
		return b.Backend.WaitStep(ctx, step, taskUUID)
	default:
		return &backend_types.State{Exited: true}, nil
	}
}

func (b *gitMirrorBackend) DestroyStep(ctx context.Context, step *backend_types.Step, taskUUID string) error {
	value, ok := b.steps.LoadAndDelete(mirrorStepKey(taskUUID, step))
	if !ok {
		return b.Backend.DestroyStep(ctx, step, taskUUID)
	}
	ms, _ := value.(*mirrorStep)
	_ = ms.output.Close()

	ms.mu.Lock()
	ms.destroyed = true
	fallback := ms.fallback
	ms.mu.Unlock()
	if fallback {
		return b.Backend.DestroyStep(ctx, step, taskUUID)
	}
	return nil
}

func (b *gitMirrorBackend) lookup(taskUUID string, step *backend_types.Step) (*mirrorStep, bool) {
	value, ok := b.steps.Load(mirrorStepKey(taskUUID, step))
	if !ok {
		return nil, false
	}
	ms, ok := value.(*mirrorStep)
	return ms, ok
}
