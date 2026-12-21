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

//go:build test

package runtime

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/dummy"
	backend_types "github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/timing"
)

func TestLifecycleTimingEvents(t *testing.T) {
	const pipelineID = 4242
	var mu sync.Mutex
	var events []timing.Event
	stop := timing.Capture(func(e timing.Event) {
		if e.PipelineID != pipelineID {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		events = append(events, e)
	})
	defer stop()

	r := New(
		&backend_types.Config{Stages: []*backend_types.Stage{
			{Steps: []*backend_types.Step{cmdStep("clone", func(s *backend_types.Step) { s.Type = backend_types.StepTypeClone })}},
			{Steps: []*backend_types.Step{cmdStep("test", withExitCode(3))}},
		}},
		dummy.New(),
		WithContext(timing.WithPipelineID(t.Context(), pipelineID)),
		WithTracer(newTestTracer(t)),
		WithLogger(newTestLogger(t)),
	)
	require.NoError(t, r.Run(t.Context()))

	var stages []string
	byStep := make(map[string]timing.Event)
	for _, e := range events {
		stages = append(stages, e.Stage)
		if e.Stage == "step_exit" {
			byStep[e.Details["step"]] = e
		}
		if i := len(stages) - 2; i >= 0 {
			assert.LessOrEqual(t, events[i].MonoNS, e.MonoNS)
		}
	}
	assert.Equal(t, []string{
		"setup_workflow_return",
		"step_start", "step_exit",
		"step_start", "step_exit",
	}, stages)
	assert.Equal(t, "clone", byStep["clone"].Details["step_type"])
	assert.Equal(t, "3", byStep["test"].Details["exit_code"])
	assert.Equal(t, "test-uuid", byStep["test"].Details["step_id"])
}

func TestLifecycleTimingIsSilentWithoutPipelineID(t *testing.T) {
	var count int
	stop := timing.Capture(func(timing.Event) { count++ })
	defer stop()

	r := New(
		&backend_types.Config{Stages: []*backend_types.Stage{{Steps: []*backend_types.Step{cmdStep("only")}}}},
		dummy.New(),
		WithTracer(newTestTracer(t)),
		WithLogger(newTestLogger(t)),
	)
	require.NoError(t, r.Run(t.Context()))
	assert.Zero(t, count)
}
