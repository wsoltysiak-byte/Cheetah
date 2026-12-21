// Copyright 2022 Woodpecker Authors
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

package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/urfave/cli/v3"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/envx"
)

type workflowState struct {
	stepState       sync.Map // map of *stepState
	baseDir         string
	homeDir         string
	workspaceDir    string
	pluginGitBinary string
}

type stepState struct {
	cmd     *exec.Cmd
	output  io.ReadCloser
	done    chan struct{}
	waitErr error // Read only after done is closed.
	cleanup sync.Once
}

func (s *stepState) destroy() {
	s.cleanup.Do(func() {
		_ = s.cmd.Cancel()
		_ = s.output.Close()
		<-s.done
	})
}

type local struct {
	tempDir                 string
	isolatedHome            bool
	preserveToolchainCaches bool
	workflows               sync.Map
	pluginGitBinary         string
	pluginGitVersion        string
	os, arch                string
}

var CLIWorkaroundExecAtDir string // To handle edge case for running local backend via cli exec

// New returns a new local Backend.
func New() types.Backend {
	return &local{
		os:   runtime.GOOS,
		arch: runtime.GOARCH,
	}
}

func (e *local) Name() string {
	return "local"
}

func (e *local) IsAvailable(ctx context.Context) bool {
	if c, ok := ctx.Value(types.CliCommand).(*cli.Command); ok {
		if c.String("backend-engine") == e.Name() {
			return true
		}
	}
	_, inContainer := envx.Lookup("CHEETAH_IN_CONTAINER")
	return !inContainer
}

func (e *local) Flags() []cli.Flag {
	return Flags
}

func (e *local) Load(ctx context.Context) (*types.BackendInfo, error) {
	c, ok := ctx.Value(types.CliCommand).(*cli.Command)
	if ok {
		e.tempDir = c.String("backend-local-temp-dir")
		e.isolatedHome = c.Bool("backend-local-isolated-home")
		e.preserveToolchainCaches = c.Bool("backend-local-preserve-toolchain-caches")
		e.pluginGitVersion = c.String("backend-local-plugin-git-version")
	}

	e.loadClone()

	return &types.BackendInfo{
		Platform: e.os + "/" + e.arch,
	}, nil
}

func (e *local) SetupWorkflow(_ context.Context, _ *types.Config, taskUUID string) error {
	log.Trace().Str("taskUUID", taskUUID).Msg("create workflow environment")

	baseDir, err := os.MkdirTemp(e.tempDir, "cheetah-local-*")
	if err != nil {
		return err
	}

	state := &workflowState{
		baseDir: baseDir,
		homeDir: filepath.Join(baseDir, "home"),
	}
	e.workflows.Store(taskUUID, state)

	if err := os.Mkdir(state.homeDir, 0o700); err != nil {
		return err
	}

	// normal workspace setup case
	if CLIWorkaroundExecAtDir == "" {
		state.workspaceDir = filepath.Join(baseDir, "workspace")
		if err := os.Mkdir(state.workspaceDir, 0o700); err != nil {
			return err
		}
	} else
	// setup workspace via internal flag signaled from cli exec to a specific dir
	{
		state.workspaceDir = CLIWorkaroundExecAtDir
		if stat, err := os.Stat(CLIWorkaroundExecAtDir); os.IsNotExist(err) {
			log.Debug().Msgf("create workspace directory '%s' set by internal flag", CLIWorkaroundExecAtDir)
			if err := os.Mkdir(state.workspaceDir, 0o700); err != nil {
				return err
			}
		} else if !stat.IsDir() {
			//nolint:forbidigo
			log.Fatal().Msg("This should never happen! internalExecDir was set to an non directory path!")
		}
	}

	e.workflows.Store(taskUUID, state)

	return nil
}

func (e *local) StartStep(ctx context.Context, step *types.Step, taskUUID string) error {
	log.Trace().Str("taskUUID", taskUUID).Msgf("start step %s", step.Name)

	state, err := e.getWorkflowState(taskUUID)
	if err != nil {
		return err
	}

	env := e.stepEnvironment(step, state)

	switch step.Type {
	case types.StepTypeClone:
		return e.execClone(ctx, step, state, env)
	case types.StepTypeCommands:
		return e.execCommands(ctx, step, state, env)
	case types.StepTypePlugin:
		return e.execPlugin(ctx, step, state, env)
	default:
		return ErrUnsupportedStepType
	}
}

func (e *local) stepEnvironment(step *types.Step, state *workflowState) []string {
	env := os.Environ()
	if e.isolatedHome && e.preserveToolchainCaches {
		env = appendToolchainCacheDefaults(env, step.Environment, e.os)
	}
	for key, value := range step.Environment {
		if !slices.Contains(notAllowedEnvVarOverwrites, key) {
			env = append(env, key+"="+value)
		}
	}

	if e.isolatedHome {
		env = append(env, "HOME="+state.homeDir, "USERPROFILE="+state.homeDir)
		if e.preserveToolchainCaches {
			env = append(env, "XDG_CONFIG_HOME="+state.homeDir)
		}
	}

	return append(env, "CI_WORKSPACE="+state.workspaceDir)
}

func appendToolchainCacheDefaults(env []string, stepEnv map[string]string, goos string) []string {
	hostHome, err := os.UserHomeDir()
	if err != nil {
		return env
	}

	var goCache, pipCache, brewCache string
	switch goos {
	case "darwin":
		goCache, pipCache, brewCache = "Library/Caches/go-build", "Library/Caches/pip", "Library/Caches/Homebrew"
	case "linux":
		goCache, pipCache = ".cache/go-build", ".cache/pip"
	}

	// Host values (including PNPM_STORE_DIR and UV_CACHE_DIR) are already inherited.
	for _, cache := range [...]struct{ key, path string }{
		{"GOCACHE", goCache},
		{"GOMODCACHE", "go/pkg/mod"},
		{"CARGO_HOME", ".cargo"},
		{"RUSTUP_HOME", ".rustup"},
		{"NPM_CONFIG_CACHE", ".npm"},
		{"PIP_CACHE_DIR", pipCache},
		{"HOMEBREW_CACHE", brewCache},
	} {
		if cache.path == "" {
			continue
		}
		if _, overridden := stepEnv[cache.key]; overridden {
			continue
		}
		if _, inherited := os.LookupEnv(cache.key); !inherited {
			env = append(env, cache.key+"="+filepath.Join(hostHome, cache.path))
		}
	}
	return env
}

func (s *workflowState) startStep(stepUUID string, cmd *exec.Cmd, decodeOutput bool) error {
	// Own the log pipe so cmd.Wait can reap the process without closing the
	// reader before the runtime has drained its logs.
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd.Stdout, cmd.Stderr = writer, writer
	err = cmd.Start()
	_ = writer.Close()
	if err != nil {
		_ = reader.Close()
		return err
	}

	state := &stepState{cmd: cmd, output: reader, done: make(chan struct{})}
	if decodeOutput {
		state.output = windowsLogReader(reader)
	}

	s.stepState.Store(stepUUID, state)
	go func() {
		defer close(state.done)
		state.waitErr = cmd.Wait()
		if cmd.WaitDelay > 0 {
			// The runtime drains logs before calling WaitStep. Bound that read
			// too, in case a descendant still holds the write end open.
			_ = reader.SetReadDeadline(time.Now().Add(cmd.WaitDelay))
		}
	}()
	return nil
}

func (e *local) WaitStep(ctx context.Context, step *types.Step, taskUUID string) (*types.State, error) {
	log.Trace().Str("taskUUID", taskUUID).Msgf("wait for step %s", step.Name)

	result := &types.State{Exited: true}
	if err := ctx.Err(); err != nil {
		result.Error = err
		return result, nil
	}

	state, err := e.getStepState(taskUUID, step.UUID)
	if err != nil {
		return nil, err
	}

	select {
	case <-ctx.Done():
		result.Error = ctx.Err()
		return result, nil
	case <-state.done:
	}
	if err := ctx.Err(); err != nil {
		result.Error = err
		return result, nil
	}
	if state.waitErr != nil {
		if _, isExit := errors.AsType[*exec.ExitError](state.waitErr); !isExit {
			return nil, state.waitErr
		}
	}
	result.ExitCode = state.cmd.ProcessState.ExitCode()
	return result, nil
}

func (e *local) TailStep(_ context.Context, step *types.Step, taskUUID string) (io.ReadCloser, error) {
	state, err := e.getStepState(taskUUID, step.UUID)
	if err != nil {
		return nil, err
	} else if state.output == nil {
		return nil, ErrStepReaderNotFound
	}
	return state.output, nil
}

func (e *local) DestroyStep(_ context.Context, step *types.Step, taskUUID string) error {
	state, err := e.getStepState(taskUUID, step.UUID)
	if err != nil {
		if errors.Is(err, ErrStepStateNotFound) {
			return nil
		}
		return err
	}

	state.destroy()
	workflowState, err := e.getWorkflowState(taskUUID)
	if err != nil {
		return err
	}

	workflowState.stepState.Delete(step.UUID)
	return nil
}

func (e *local) DestroyWorkflow(_ context.Context, _ *types.Config, taskUUID string) error {
	log.Trace().Str("taskUUID", taskUUID).Msg("delete workflow environment")

	state, err := e.getWorkflowState(taskUUID)
	if err != nil {
		return err
	}

	// clean up steps not cleaned up because of context cancel or detached function
	state.stepState.Range(func(_, value any) bool {
		step, ok := value.(*stepState)
		if !ok || step == nil {
			err = fmt.Errorf("could not parse state: %v", value)
			return false
		}
		step.destroy()
		return true
	})
	if err != nil {
		return err
	}

	err = os.RemoveAll(state.baseDir)
	if err != nil {
		return err
	}

	// hint for the gc to clean stuff
	state.stepState.Clear()
	e.workflows.Delete(taskUUID)

	return err
}

func (e *local) getWorkflowState(taskUUID string) (*workflowState, error) {
	state, ok := e.workflows.Load(taskUUID)
	if !ok {
		return nil, ErrWorkflowStateNotFound
	}

	s, ok := state.(*workflowState)
	if !ok || s == nil {
		return nil, fmt.Errorf("could not parse state: %v", state)
	}

	return s, nil
}

func (e *local) getStepState(taskUUID, stepUUID string) (*stepState, error) {
	wState, err := e.getWorkflowState(taskUUID)
	if err != nil {
		return nil, err
	}

	state, ok := wState.stepState.Load(stepUUID)
	if !ok {
		return nil, ErrStepStateNotFound
	}

	s, ok := state.(*stepState)
	if !ok || s == nil {
		return nil, fmt.Errorf("could not parse state: %v", state)
	}

	return s, nil
}
