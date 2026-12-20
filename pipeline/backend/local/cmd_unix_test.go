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

//go:build !windows

package local

import (
	"context"
	"io"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
)

// startCanceledStep attempts to start a step after its workflow was canceled.
func startCanceledStep(t *testing.T, backend *local, taskUUID string) *types.Step {
	t.Helper()

	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(nil) // pre-cancel

	step := &types.Step{
		UUID:     "step-canceled-before-start",
		Name:     "canceled-before-start",
		Type:     types.StepTypeCommands,
		Image:    "sh",
		Commands: []string{"echo never executed"},
	}

	require.ErrorIs(t, backend.StartStep(ctx, step, taskUUID), context.Canceled)
	_, err := backend.TailStep(ctx, step, taskUUID)
	require.ErrorIs(t, err, ErrStepStateNotFound)

	return step
}

// Canceling before startup must not leave a partially started command in the
// workflow that can cause cleanup to panic.
func TestDestroyWorkflowOfNotStartedStep(t *testing.T) {
	backend, _ := New().(*local)
	backend.tempDir = t.TempDir()

	ctx := t.Context()
	taskUUID := "test-destroy-workflow-not-started"
	require.NoError(t, backend.SetupWorkflow(ctx, &types.Config{}, taskUUID))

	startCanceledStep(t, backend, taskUUID)

	state, err := backend.getWorkflowState(taskUUID)
	require.NoError(t, err)

	assert.NoError(t, backend.DestroyWorkflow(ctx, &types.Config{}, taskUUID))
	assert.NoDirExists(t, state.baseDir, "workflow directory must be cleaned up")
}

// TestDestroyStepOfNotStartedStep ensures the step cleanup does not panic if the
// step command was created but never started.
//
// Regression test for: agent panic on canceled workflow using the local backend.
func TestDestroyStepOfNotStartedStep(t *testing.T) {
	backend, _ := New().(*local)
	backend.tempDir = t.TempDir()

	ctx := t.Context()
	taskUUID := "test-destroy-step-not-started"
	require.NoError(t, backend.SetupWorkflow(ctx, &types.Config{}, taskUUID))
	t.Cleanup(func() {
		_ = backend.DestroyWorkflow(ctx, &types.Config{}, taskUUID)
	})

	step := startCanceledStep(t, backend, taskUUID)

	assert.NoError(t, backend.DestroyStep(ctx, step, taskUUID))
}

func TestStepBoundsInheritedLogPipe(t *testing.T) {
	backend, _ := New().(*local)
	backend.tempDir = t.TempDir()
	ctx := t.Context()
	const taskUUID = "inherited-log-pipe"
	require.NoError(t, backend.SetupWorkflow(ctx, &types.Config{}, taskUUID))
	t.Cleanup(func() {
		_ = backend.DestroyWorkflow(ctx, &types.Config{}, taskUUID)
	})
	workflow, err := backend.getWorkflowState(taskUUID)
	require.NoError(t, err)

	step := &types.Step{UUID: "step"}
	cmd := newCmd(ctx, "/bin/sh", "-c", "sleep 30 & echo final-log")
	if cmd.WaitDelay > 100*time.Millisecond {
		cmd.WaitDelay = 100 * time.Millisecond
	}
	require.NoError(t, workflow.startStep(step.UUID, cmd, false))
	output, err := backend.TailStep(ctx, step, taskUUID)
	require.NoError(t, err)

	// A watchdog closes the reader on regression rather than waiting for sleep.
	waitCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	stop := context.AfterFunc(waitCtx, func() { _ = output.Close() })
	defer stop()

	logs, err := io.ReadAll(output)
	assert.ErrorIs(t, err, os.ErrDeadlineExceeded)
	assert.Equal(t, "final-log\n", string(logs))

	result, err := backend.WaitStep(waitCtx, step, taskUUID)
	require.NoError(t, err)
	require.NoError(t, result.Error)
	assert.Equal(t, 0, result.ExitCode)
	require.NoError(t, backend.DestroyStep(ctx, step, taskUUID))
	_, err = output.Read(make([]byte, 1))
	assert.ErrorIs(t, err, os.ErrClosed)
}
