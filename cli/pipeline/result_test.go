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

package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
	"github.com/wsoltysiak-byte/cheetah/v3/cheetah-go/cheetah"
)

type fakeResultClient struct {
	cheetah.PipelineClient
	statuses []string
	waits    []int
	err      error
}

func (f *fakeResultClient) PipelineResultContext(ctx context.Context, _, number int64, wait int) (*cheetah.PipelineResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.waits = append(f.waits, wait)
	if f.err != nil {
		return nil, f.err
	}
	status := f.statuses[min(len(f.waits)-1, len(f.statuses)-1)]
	return &cheetah.PipelineResult{RepoFullName: "o/r", PipelineNumber: number, Status: status}, nil
}

func TestWaitForPipelineFinished(t *testing.T) {
	for status, finished := range map[string]bool{
		"success": true, "failure": true, "error": true, "killed": true, "canceled": true, "declined": true, "skipped": true,
		"pending": false, "running": false, "blocked": false, "created": false,
	} {
		assert.Equal(t, finished, pipelineFinished(status), status)
	}
}

func TestWaitForPipelinePollsUntilFinished(t *testing.T) {
	client := &fakeResultClient{statuses: []string{"running", "success"}}
	result, err := waitForPipeline(t.Context(), client, 1, 7, time.Minute, time.Second)
	require.NoError(t, err)
	assert.Equal(t, "success", result.Status)
	assert.Equal(t, []int{1, 1}, client.waits, "server long-polls one interval at a time")
}

func TestWaitForPipelineBlockedDoesNotSpin(t *testing.T) {
	// The server answers a blocked pipeline at once, so the client must pause itself.
	client := &fakeResultClient{statuses: []string{"blocked"}}
	start := time.Now()
	result, err := waitForPipeline(t.Context(), client, 1, 7, 1500*time.Millisecond, time.Second)
	require.ErrorIs(t, err, errWaitTimeout)
	assert.Equal(t, "blocked", result.Status)
	assert.LessOrEqual(t, len(client.waits), 2, "polls are spaced by the interval")
	assert.GreaterOrEqual(t, time.Since(start), 1500*time.Millisecond)
}

func TestWaitForPipelineErrorAndCancel(t *testing.T) {
	boom := errors.New("boom")
	_, err := waitForPipeline(t.Context(), &fakeResultClient{err: boom}, 1, 7, time.Minute, time.Second)
	assert.ErrorIs(t, err, boom)

	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(nil)
	_, err = waitForPipeline(ctx, &fakeResultClient{statuses: []string{"running"}}, 1, 7, time.Minute, time.Second)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestWritePipelineResult(t *testing.T) {
	result := &cheetah.PipelineResult{
		RepoFullName: "o/r", PipelineNumber: 3, Status: "failure", FailureClassification: "step_failed",
		DurationMS: 2000, FailingSteps: []string{"test"},
		Workflows: []cheetah.PipelineResultFlow{{ID: 5, Name: "ci"}},
		Steps:     []cheetah.PipelineResultStep{{PID: 2, WorkflowID: 5, Name: "test", State: "failure", ExitCode: 1}},
	}

	var table bytes.Buffer
	require.NoError(t, writePipelineResult(&table, result, "table"))
	assert.Contains(t, table.String(), "Status:")
	assert.Contains(t, table.String(), "step_failed")
	assert.Contains(t, table.String(), "ci")
	assert.Contains(t, table.String(), "EXIT CODE")

	var out bytes.Buffer
	require.NoError(t, writePipelineResult(&out, result, "json"))
	var decoded cheetah.PipelineResult
	require.NoError(t, json.Unmarshal(out.Bytes(), &decoded))
	assert.Equal(t, result.Steps, decoded.Steps)

	var wait bytes.Buffer
	require.NoError(t, writePipelineWait(&wait, result, "text"))
	assert.Equal(t, "o/r#3 failure\n", wait.String())
}

func TestPipelineCommandFlagValidation(t *testing.T) {
	for name, args := range map[string][]string{
		"result bad output":   {"result", "--output", "xml", "1", "1"},
		"result negative":     {"result", "--wait", "-1", "1", "1"},
		"wait bad output":     {"wait", "--output", "table", "1", "1"},
		"wait short interval": {"wait", "--interval", "100ms", "1", "1"},
		"wait neg timeout":    {"wait", "--timeout", "-1s", "1", "1"},
	} {
		t.Run(name, func(t *testing.T) {
			root := &cli.Command{
				Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
				Commands: []*cli.Command{buildPipelineResultCmd(), buildPipelineWaitCmd()},
			}
			err := root.Run(t.Context(), append([]string{"x"}, args...))
			require.Error(t, err)
			var exit cli.ExitCoder
			assert.False(t, errors.As(err, &exit), "validation errors precede any server call")
		})
	}
}
