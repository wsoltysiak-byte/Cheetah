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
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/rs/zerolog/log"

	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/docker/pool"
	backend_types "github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
)

type warmWorkflow struct {
	network, networkID, volume string
	mu                         sync.RWMutex // waits for in-flight starts before workflow teardown
	closing                    bool
	steps                      sync.Map // step UUID -> *warmStep; retained until workflow teardown
}

type warmStep struct {
	lease *pool.Lease
	exec  *warmExec
	ctx   context.Context // workflow cancellation must taint the lease even during cleanup

	clean       atomic.Bool
	tainted     atomic.Bool
	destroyOnce sync.Once
	destroyErr  error
}

func (s *warmStep) wait(ctx context.Context) (*backend_types.State, error) {
	code, err := s.exec.wait(ctx)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		s.tainted.Store(true)
		return nil, err
	}
	if code == 0 {
		s.clean.Store(true)
	} else {
		s.tainted.Store(true)
	}
	return &backend_types.State{Exited: true, ExitCode: code}, nil
}

func (s *warmStep) destroy() error {
	s.destroyOnce.Do(func() {
		s.exec.close()
		s.destroyErr = s.lease.Release(s.ctx, s.clean.Load() && !s.tainted.Load())
	})
	return s.destroyErr
}

func (e *docker) warmWorkflow(taskUUID string) *warmWorkflow {
	if e.warmPool != nil {
		if workflow, ok := e.warmWorkflows.Load(taskUUID); ok {
			return workflow.(*warmWorkflow)
		}
	}
	return nil
}

func (e *docker) warmStep(taskUUID, stepUUID string) *warmStep {
	if workflow := e.warmWorkflow(taskUUID); workflow != nil {
		if step, ok := workflow.steps.Load(stepUUID); ok {
			return step.(*warmStep)
		}
	}
	return nil
}

func (e *docker) eligibleForWarmPool(step *backend_types.Step, conf *container.Config) bool {
	// CI_REPO and CI_REPO_ID can be overridden by the step. Only trust the
	// server-stamped repository identity, and never pool untrusted workflows.
	return step.Cache != nil && step.Cache.Trusted && step.Cache.RepoID > 0 &&
		step.Type == backend_types.StepTypeCommands && len(step.Commands) != 0 &&
		!step.Privileged && !step.Detached && !step.Pull && len(step.Entrypoint) == 0 &&
		step.NetworkMode == "" && len(step.Networks) <= 1 && len(step.ExtraHosts) == 0 &&
		len(step.Devices) == 0 && len(step.Tmpfs) == 0 && len(step.DNS) == 0 &&
		len(step.DNSSearch) == 0 && len(step.Ports) == 0 && len(step.BackendOptions) == 0 &&
		e.config.network == "" && len(e.config.volumes) == 0 && e.config.cache == nil &&
		e.warmPool.Allows(conf.Image)
}

func workspaceMountSafe(dir string) bool {
	if !path.IsAbs(dir) || path.Clean(dir) != dir || dir == "/" {
		return false
	}
	// The workspace must not replace the image's shell/tools, the resettable
	// home/temp mounts, or Docker/kernel-managed paths.
	root, _, _ := strings.Cut(dir[1:], "/")
	switch root {
	case "bin", "sbin", "usr", "lib", "lib32", "lib64", "libx32", "etc", "dev", "proc", "sys", "tmp", "var", "run", "root", "home":
		return false
	}
	return true
}

func (w *warmWorkflow) workspace(step *backend_types.Step, taskUUID string, spec *pool.Spec) bool {
	if step.WorkspaceBase != "" && !workspaceMountSafe(step.WorkspaceBase) {
		return false
	}
	spec.Key.WorkspaceDir = step.WorkspaceBase
	if len(step.Volumes) == 0 {
		return true
	}
	if w.volume == "" || step.WorkspaceBase == "" || len(step.Volumes) != 1 ||
		step.Volumes[0] != w.volume+":"+step.WorkspaceBase {
		return false
	}
	// Docker cannot change a container's volume mounts. Only reuse this
	// container within its owning workflow, preserving the normal external
	// workspace volume without making it part of the pool's scratch state.
	spec.Key.WorkspaceScope = taskUUID
	spec.WorkspaceVolume = w.volume
	return true
}

func (e *docker) startWarmStep(ctx context.Context, step *backend_types.Step, taskUUID string, conf *container.Config) (bool, error) {
	if !e.eligibleForWarmPool(step, conf) {
		return false, nil
	}
	workflow := e.warmWorkflow(taskUUID)
	if workflow == nil {
		return false, nil
	}
	workflow.mu.RLock()
	defer workflow.mu.RUnlock()
	if workflow.closing {
		return false, errors.New("Docker workflow is being destroyed")
	}

	spec := pool.Spec{Key: pool.Key{RepoID: step.Cache.RepoID, Image: conf.Image}}
	if !workflow.workspace(step, taskUUID, &spec) {
		return false, nil
	}
	net := backend_types.Conn{Name: workflow.networkID}
	if len(step.Networks) != 0 {
		if step.Networks[0].Name != workflow.network {
			return false, nil
		}
		net.Aliases = step.Networks[0].Aliases
	}

	image, err := e.client.ImageInspect(ctx, conf.Image)
	if err != nil {
		// The cold path retains the usual pull/auth behavior for missing images.
		return false, ctx.Err()
	}
	if image.ID == "" || image.Os != "linux" || image.Config == nil || len(image.Config.Volumes) != 0 {
		return false, nil
	}
	switch image.Config.User {
	case "", "root", "0", "0:0":
	default:
		return false, nil
	}
	for _, env := range image.Config.Env {
		if home, ok := strings.CutPrefix(env, "HOME="); ok && home != "/root" {
			return false, nil
		}
	}
	spec.Key.ImageID = image.ID

	lease, err := e.warmPool.Acquire(ctx, spec, []backend_types.Conn{net})
	if err != nil {
		log.Warn().Err(err).Str("taskUUID", taskUUID).Msg("could not prepare a warm Docker container; falling back to cold start")
		return false, ctx.Err()
	}
	if lease == nil {
		return false, nil
	}
	exec, mayHaveRun, err := startWarmExec(ctx, e.client, lease.ID(), conf)
	if err != nil {
		releaseErr := lease.Release(ctx, false)
		if mayHaveRun || releaseErr != nil {
			// An attach failure can be reported after Docker has started the
			// command. Do not execute the command a second time via cold start.
			return false, errors.Join(err, releaseErr)
		}
		return false, ctx.Err()
	}
	workflow.steps.Store(step.UUID, &warmStep{lease: lease, exec: exec, ctx: ctx})
	return true, nil
}

// Close is called after the agent's workflow runners have shut down.
func (e *docker) Close(ctx context.Context) error {
	if e.warmPool == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err := e.warmPool.Close(ctx)
	e.warmWorkflows.Range(func(_, workflow any) bool {
		workflow.(*warmWorkflow).steps.Range(func(_, run any) bool {
			run.(*warmStep).exec.close()
			return true
		})
		return true
	})
	return err
}
