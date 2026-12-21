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

// Package microsandbox executes each workflow in its own local microVM.
// Steps share a guest and workspace; the VM, not the individual step, is the
// trust boundary. Operators must provision the base image with all step tools.
package microsandbox

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/distribution/reference"
	"github.com/rs/zerolog/log"
	"github.com/urfave/cli/v3"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/common"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
)

const (
	defaultGuestWorkspace = "/cheetah"
	cleanupTimeout        = 20 * time.Second
)

type sandboxBackend struct {
	cfg Config
	rt  Runtime // nil uses the configured local CLI

	workflowsMu sync.RWMutex
	workflows   map[string]*workflowState
}

type workflowState struct {
	mu          sync.Mutex
	name        string
	host        string
	guest       string
	volume      string
	provisioned bool // creation was attempted; removal is required even if it failed
	ready       bool
	steps       map[string]ExecHandle
}

func New() types.Backend {
	return NewWithRuntime(defaultConfig(), nil)
}

func NewWithRuntime(cfg Config, rt Runtime) types.Backend {
	return &sandboxBackend{cfg: cfg, rt: rt, workflows: make(map[string]*workflowState)}
}

func (*sandboxBackend) Name() string      { return "microsandbox" }
func (*sandboxBackend) Flags() []cli.Flag { return Flags }

func (b *sandboxBackend) runtime(binary string) Runtime {
	if b.rt != nil {
		return b.rt
	}
	return CLIRuntime{Binary: binary}
}

func (b *sandboxBackend) IsAvailable(ctx context.Context) bool {
	binary := b.cfg.Binary
	if c, ok := ctx.Value(types.CliCommand).(*cli.Command); ok {
		// This backend is opt-in even on an agent with no other usable backend.
		if c.String("backend-engine") == "auto-detect" {
			return false
		}
		binary = c.String(flagBinary)
	}
	return b.runtime(binary).IsAvailable(ctx)
}

func (b *sandboxBackend) Load(ctx context.Context) (*types.BackendInfo, error) {
	cfg := b.cfg
	if c, ok := ctx.Value(types.CliCommand).(*cli.Command); ok {
		cfg = configFromCLI(c)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if b.rt == nil && cfg.ServerURL != "" {
		return nil, errors.New("microsandbox server URL is not supported by the local CLI runtime")
	}
	b.cfg = cfg
	return &types.BackendInfo{Platform: "linux/" + runtime.GOARCH}, nil
}

func sandboxName(taskUUID string) string {
	const maxIDLen = 80
	id := strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return '-'
	}, taskUUID)
	id = strings.Trim(id, "-")
	if id == taskUUID && len(id) <= maxIDLen && id != "" {
		return "cheetah-" + id
	}
	// Preserve a readable prefix without conflating IDs that sanitize alike.
	sum := sha256.Sum256([]byte(taskUUID))
	return fmt.Sprintf("cheetah--%s-%x", id[:min(len(id), maxIDLen)], sum[:16])
}

func (b *sandboxBackend) SetupWorkflow(ctx context.Context, conf *types.Config, taskUUID string) error {
	log.Trace().Str("taskUUID", taskUUID).Msg("create microsandbox workflow environment")
	if err := b.cfg.vetImage(b.cfg.Image); err != nil {
		return err
	}
	guest, err := b.checkWorkflow(conf)
	if err != nil {
		return err
	}
	parent := b.cfg.WorkspaceDir
	if parent == "" {
		parent = os.TempDir()
	}
	parent, err = filepath.Abs(parent)
	if err != nil {
		return err
	}
	if strings.ContainsAny(parent, ":,\x00") {
		return errors.New("invalid microsandbox workspace parent for a volume mount")
	}

	state := &workflowState{name: sandboxName(taskUUID), guest: guest, volume: conf.Volume, steps: make(map[string]ExecHandle)}
	state.mu.Lock()
	defer state.mu.Unlock()
	b.workflowsMu.Lock()
	if _, exists := b.workflows[taskUUID]; exists {
		b.workflowsMu.Unlock()
		return fmt.Errorf("microsandbox workflow %q already exists", taskUUID)
	}
	b.workflows[taskUUID] = state
	b.workflowsMu.Unlock()
	state.host, err = os.MkdirTemp(parent, "cheetah-microsandbox-*")
	if err != nil {
		b.removeWorkflow(taskUUID, state)
		return fmt.Errorf("create microsandbox workspace: %w", err)
	}

	state.provisioned = true
	rt := b.runtime(b.cfg.Binary)
	err = rt.CreateSandbox(ctx, SandboxSpec{
		Name:           state.name,
		Image:          b.cfg.Image,
		CPUs:           b.cfg.CPUs,
		MemoryMB:       b.cfg.MemoryMB,
		PullPolicy:     b.cfg.PullPolicy,
		EgressPolicy:   b.cfg.EgressPolicy,
		EgressAllow:    b.cfg.EgressAllow,
		HostWorkspace:  state.host,
		GuestWorkspace: guest,
		Snapshot:       b.cfg.Snapshot,
	})
	if err != nil {
		return errors.Join(fmt.Errorf("create microsandbox %s: %w", state.name, err), b.destroyWorkflow(ctx, taskUUID, state))
	}
	state.ready = true
	return nil
}

func (b *sandboxBackend) checkWorkflow(conf *types.Config) (string, error) {
	if err := sanitizeVolume(conf.Volume); err != nil {
		return "", err
	}
	if strings.ContainsAny(conf.Volume, "/\\:,\x00") {
		return "", errors.New("microsandbox accepts only the workflow's logical workspace volume")
	}
	guest := ""
	for _, stage := range conf.Stages {
		for _, step := range stage.Steps {
			if step.WorkspaceBase == "" {
				continue
			}
			if guest != "" && guest != step.WorkspaceBase {
				return "", errors.New("microsandbox steps must share the same workspace base")
			}
			guest = step.WorkspaceBase
		}
	}
	if guest == "" {
		guest = defaultGuestWorkspace
	}
	if err := sanitizeVolume(guest); err != nil {
		return "", err
	}
	if !path.IsAbs(guest) || guest == "/" || guest != path.Clean(guest) || strings.ContainsAny(guest, ":,\\\x00") {
		return "", fmt.Errorf("invalid microsandbox guest workspace %q", guest)
	}
	for _, stage := range conf.Stages {
		for _, step := range stage.Steps {
			if err := b.checkStep(step, conf.Volume, guest); err != nil {
				return "", fmt.Errorf("microsandbox step %q: %w", step.Name, err)
			}
		}
	}
	return guest, nil
}

func (b *sandboxBackend) checkStep(step *types.Step, volume, guest string) error {
	for _, mount := range step.Volumes {
		if err := sanitizeVolume(mount); err != nil {
			return err
		}
		if volume == "" || mount != volume+":"+guest {
			return fmt.Errorf("microsandbox does not support additional volume %q", mount)
		}
	}
	if step.Privileged || len(step.Devices) != 0 || len(step.Ports) != 0 || step.NetworkMode != "" {
		return errors.New("microsandbox does not support privileged steps, host devices, published ports or custom network modes")
	}
	if step.Image != "" {
		return b.cfg.vetImage(step.Image)
	}
	return nil
}

func stepCommand(step *types.Step) ([]string, error) {
	if len(step.Entrypoint) != 0 {
		return step.Entrypoint, nil
	}
	if len(step.Commands) != 0 {
		var script strings.Builder
		script.WriteString("set -e\n")
		for _, command := range step.Commands {
			fmt.Fprintf(&script, "printf '%%s\\n' %s\n%s\n", shellescape.Quote(common.CommandMarker+command), command)
		}
		return []string{"/bin/sh", "-c", script.String()}, nil
	}
	if step.Type == types.StepTypeClone {
		image, err := reference.ParseNormalizedNamed(step.Image)
		if err == nil && path.Base(reference.Path(image)) == "plugin-git" {
			return []string{"plugin-git"}, nil
		}
	}
	return nil, errors.New("microsandbox step needs commands or a guest entrypoint (only plugin-git clones have a built-in entrypoint)")
}

func (b *sandboxBackend) workflow(taskUUID string) *workflowState {
	b.workflowsMu.RLock()
	defer b.workflowsMu.RUnlock()
	return b.workflows[taskUUID]
}

func (b *sandboxBackend) removeWorkflow(taskUUID string, state *workflowState) {
	b.workflowsMu.Lock()
	defer b.workflowsMu.Unlock()
	if b.workflows[taskUUID] == state {
		delete(b.workflows, taskUUID)
	}
}

func (b *sandboxBackend) StartStep(ctx context.Context, step *types.Step, taskUUID string) error {
	log.Trace().Str("taskUUID", taskUUID).Msgf("start microsandbox step %s", step.Name)
	state := b.workflow(taskUUID)
	if state == nil {
		return fmt.Errorf("microsandbox workflow %q not found", taskUUID)
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if !state.ready {
		return fmt.Errorf("microsandbox workflow %q is not ready", taskUUID)
	}
	if _, ok := state.steps[step.UUID]; ok {
		return fmt.Errorf("microsandbox step %q already exists", step.UUID)
	}
	if err := b.checkStep(step, state.volume, state.guest); err != nil {
		return err
	}
	command, err := stepCommand(step)
	if err != nil {
		return err
	}
	workDir := step.WorkingDir
	if !path.IsAbs(workDir) {
		workDir = path.Join(state.guest, workDir)
	}
	spec := ExecSpec{Name: state.name, WorkDir: workDir, GuestWorkspace: state.guest, Command: command}
	defer func() {
		clear(spec.Env)
		clear(spec.SecretEnv)
	}()
	for name, value := range step.Environment {
		if !validEnvName(name) || strings.ContainsRune(value, 0) {
			return fmt.Errorf("invalid environment entry for microsandbox step %q", step.Name)
		}
		_, secret := step.SecretMapping[name]
		if secret || strings.HasPrefix(name, "CI_NETRC_") {
			spec.SecretEnv = append(spec.SecretEnv, name+"="+value)
		} else {
			spec.Env = append(spec.Env, name+"="+value)
		}
	}
	handle, err := b.runtime(b.cfg.Binary).ExecStep(ctx, spec)
	if err != nil {
		return err
	}
	state.steps[step.UUID] = handle
	return nil
}

func validEnvName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if r != '_' && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (i == 0 || r < '0' || r > '9') {
			return false
		}
	}
	return true
}

func (b *sandboxBackend) getStep(taskUUID, uuid string) ExecHandle {
	if state := b.workflow(taskUUID); state != nil {
		state.mu.Lock()
		defer state.mu.Unlock()
		return state.steps[uuid]
	}
	return nil
}

func (b *sandboxBackend) TailStep(_ context.Context, step *types.Step, taskUUID string) (io.ReadCloser, error) {
	h := b.getStep(taskUUID, step.UUID)
	if h == nil {
		return nil, fmt.Errorf("microsandbox step %q not found", step.UUID)
	}
	return h.Output(), nil
}

func (b *sandboxBackend) WaitStep(ctx context.Context, step *types.Step, taskUUID string) (*types.State, error) {
	h := b.getStep(taskUUID, step.UUID)
	if h == nil {
		return nil, fmt.Errorf("microsandbox step %q not found", step.UUID)
	}
	code, err := h.Wait(ctx)
	if ctx.Err() != nil {
		code = 0
		err = errors.Join(ctx.Err(), h.Kill())
	}
	return &types.State{ExitCode: code, Error: err, Exited: true}, nil
}

func destroyHandle(h ExecHandle) error {
	killErr := h.Kill()
	closeErr := h.Output().Close()
	if errors.Is(closeErr, os.ErrClosed) || errors.Is(closeErr, io.ErrClosedPipe) {
		closeErr = nil
	}
	return errors.Join(killErr, closeErr)
}

func (b *sandboxBackend) DestroyStep(_ context.Context, step *types.Step, taskUUID string) error {
	state := b.workflow(taskUUID)
	if state == nil {
		return nil
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	h := state.steps[step.UUID]
	if h == nil {
		return nil
	}
	if err := destroyHandle(h); err != nil {
		return err
	}
	delete(state.steps, step.UUID)
	return nil
}

func (b *sandboxBackend) DestroyWorkflow(ctx context.Context, _ *types.Config, taskUUID string) error {
	state := b.workflow(taskUUID)
	if state == nil {
		return nil
	}
	log.Trace().Str("taskUUID", taskUUID).Msg("delete microsandbox workflow environment")
	state.mu.Lock()
	defer state.mu.Unlock()
	return b.destroyWorkflow(ctx, taskUUID, state)
}

// The caller holds state.mu. Keep failed removals addressable for a retry, and
// release the host workspace only once the guest can no longer write to it.
func (b *sandboxBackend) destroyWorkflow(ctx context.Context, taskUUID string, state *workflowState) error {
	state.ready = false
	var result error
	for uuid, h := range state.steps {
		if err := destroyHandle(h); err != nil {
			result = errors.Join(result, fmt.Errorf("destroy microsandbox step %s: %w", uuid, err))
		} else {
			delete(state.steps, uuid)
		}
	}
	if state.provisioned {
		rt := b.runtime(b.cfg.Binary)
		cleanup := context.WithoutCancel(ctx)
		stopCtx, cancelStop := context.WithTimeout(cleanup, cleanupTimeout)
		stopErr := rt.StopSandbox(stopCtx, state.name)
		cancelStop()
		removeCtx, cancelRemove := context.WithTimeout(cleanup, cleanupTimeout)
		removeErr := rt.RemoveSandbox(removeCtx, state.name)
		cancelRemove()
		if removeErr != nil {
			return errors.Join(result, stopErr, removeErr)
		}
		state.provisioned = false
	}
	if err := os.RemoveAll(state.host); err != nil {
		return errors.Join(result, err)
	}
	state.host = ""
	b.removeWorkflow(taskUUID, state)
	return result
}
