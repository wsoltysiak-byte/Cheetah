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

package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/frontend/builder"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/frontend/yaml"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/frontend/yaml/compiler"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/frontend/yaml/constraint"
	"github.com/wsoltysiak-byte/cheetah/v3/rpc"
	"github.com/wsoltysiak-byte/cheetah/v3/server"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/pipeline/split"
	"github.com/wsoltysiak-byte/cheetah/v3/server/queue"
)

const diamondWorkflow = `steps:
  setup:
    image: alpine
    commands: [mkdir -p results]
  build-a:
    image: alpine
    commands: [touch results/a]
    depends_on: [setup]
  build-b:
    image: alpine
    commands: [touch results/b]
    depends_on: [setup]
  merge:
    image: alpine
    commands: [ls results/a results/b]
    depends_on: [build-a, build-b]
`

const sequentialWorkflow = `steps:
  setup:
    image: alpine
    commands: [mkdir -p results]
  check:
    image: alpine
    commands: [ls results]
`

const chainedWorkflow = `steps:
  setup:
    image: alpine
    commands: [mkdir -p results]
  check:
    image: alpine
    commands: [ls results]
    depends_on: [setup]
`

var splitConfig = split.Config{Enabled: true, SharedWorkspace: "/mnt/ci"}

func compileSplitTestItem(t *testing.T, name string, pid int, source string) *builder.Item {
	t.Helper()
	parsed, err := yaml.ParseString(source)
	require.NoError(t, err)
	config, err := compiler.New(
		compiler.WithPrefix(fmt.Sprintf("wp_axis%d", pid)),
		compiler.WithWorkspace("/work", "repo"),
	).Compile(parsed)
	require.NoError(t, err)
	return &builder.Item{Workflow: &builder.Workflow{Name: name, PID: pid}, DependsOn: parsed.DependsOn, Config: config}
}

func TestPlanWorkflowTasksKeepsNodeLocalWorkflows(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, yaml string
		enabled    bool
		untrusted  bool
		fork       bool
		labels     map[string]string
	}{
		{name: "default off", yaml: diamondWorkflow},
		{name: "sequential", yaml: sequentialWorkflow, enabled: true},
		{name: "linear DAG", yaml: chainedWorkflow, enabled: true},
		{name: "untrusted volumes", yaml: diamondWorkflow, enabled: true, untrusted: true},
		{name: "fork", yaml: diamondWorkflow, enabled: true, fork: true},
		{name: "another backend", yaml: diamondWorkflow, enabled: true, labels: map[string]string{"backend": "local"}},
		{name: "Windows Docker", yaml: diamondWorkflow, enabled: true, labels: map[string]string{"backend": "docker", "platform": "windows/amd64"}},
		{name: "services", yaml: diamondWorkflow + "services:\n  redis:\n    image: redis\n", enabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := &model.Repo{Trusted: model.TrustedConfiguration{Volumes: !tc.untrusted}}
			pipeline := &model.Pipeline{ID: 1, FromFork: tc.fork}
			item := compileSplitTestItem(t, "ci", 1, tc.yaml)
			item.Labels = tc.labels
			originals := []*builder.Item{item}
			rows := workflowsFromPipelineBuilder(pipeline, originals)
			cfg := splitConfig
			cfg.Enabled = tc.enabled
			items, planned, err := planWorkflowTasks(repo, pipeline, originals, rows, cfg, server.TrustRoutingConfig{})
			require.NoError(t, err)
			require.Len(t, planned, 1)
			require.Len(t, items, 1)
			require.Same(t, rows[0], planned[0])
			require.Same(t, originals[0], items[0])
			assert.Empty(t, items[0].Config.SharedWorkspace)
		})
	}
}

func diamondTasks(t *testing.T) []*model.Task {
	t.Helper()
	repo := &model.Repo{ID: 9, Trusted: model.TrustedConfiguration{Volumes: true}}
	pipeline := &model.Pipeline{ID: 10, Created: 100}
	item := compileSplitTestItem(t, "ci", 1, diamondWorkflow)
	item.Workflow.ID = 101
	originals := []*builder.Item{item}
	rows := workflowsFromPipelineBuilder(pipeline, originals)
	originalPIDs, originalUUIDs := make(map[string]int), make(map[string]string)
	for _, child := range rows[0].Children {
		originalPIDs[child.Name], originalUUIDs[child.Name] = child.PID, child.UUID
	}
	items, planned, err := planWorkflowTasks(repo, pipeline, originals, rows, splitConfig, server.TrustRoutingConfig{})
	require.NoError(t, err)
	require.Len(t, items, 4)
	require.Equal(t, int64(101), planned[0].ID)
	require.Equal(t, "ci", planned[0].Name)
	require.Equal(t, item.Workflow.PID, planned[0].PID)
	for i := 1; i < len(planned); i++ {
		planned[i].ID = int64(101 + i) // IDs assigned by the store before enqueue
	}
	setPipelineItemWorkflowIDs(items, planned)

	tasks, err := pipelineTasks(repo, nil, pipeline, items, server.TrustRoutingConfig{})
	require.NoError(t, err)
	wantDeps := [][]string{nil, {"101"}, {"101"}, {"102", "103"}}
	wantSteps := [][]string{{rows[0].Children[0].Name, "setup"}, {"build-a"}, {"build-b"}, {"merge"}}
	networks := make(map[string]bool)
	for i, task := range tasks {
		assert.Equal(t, wantDeps[i], task.Dependencies)
		assert.Equal(t, "docker", task.Labels["backend"])
		assert.Equal(t, "true", task.Labels[split.AgentLabel])
		var payload rpc.Workflow
		require.NoError(t, json.Unmarshal(task.Data, &payload))
		assert.Equal(t, task.ID, payload.ID)
		assert.Equal(t, "/mnt/ci/wp_axis1_default", payload.Config.SharedWorkspace)
		assert.False(t, networks[payload.Config.Network], "each unit needs a distinct Docker network")
		networks[payload.Config.Network] = true
		var names []string
		for _, stage := range payload.Config.Stages {
			for _, step := range stage.Steps {
				names = append(names, step.Name)
				assert.Contains(t, step.Volumes, payload.Config.SharedWorkspace+":"+step.WorkspaceBase)
				assert.Equal(t, payload.Config.Network, step.Networks[0].Name)
				assert.Equal(t, originalUUIDs[step.Name], step.UUID)
			}
		}
		assert.Equal(t, wantSteps[i], names)
		for _, step := range planned[i].Children {
			assert.Equal(t, planned[i].PID, step.PPID)
			assert.Equal(t, originalUUIDs[step.Name], step.UUID)
			assert.Equal(t, originalPIDs[step.Name], step.PID)
		}
	}
	return tasks
}

func TestSplitWorkflowMultiWorkerDispatch(t *testing.T) {
	t.Parallel()
	tasks := diamondTasks(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	fifo := queue.NewMemoryQueue(ctx, 0)
	filter := func(task *model.Task) (bool, int) { return task.Labels[split.AgentLabel] == "true", 1 }
	require.NoError(t, fifo.PushAtOnce(ctx, tasks))
	first, err := fifo.Poll(ctx, 1, filter)
	require.NoError(t, err)
	require.Equal(t, "101", first.ID)
	require.NoError(t, fifo.Done(ctx, first.ID, model.StatusSuccess))

	type dispatch struct {
		task *model.Task
		err  error
	}
	branches := make(chan dispatch, 2)
	for _, agent := range []int64{1, 2} {
		go func() {
			task, err := fifo.Poll(ctx, agent, filter)
			branches <- dispatch{task, err}
		}()
	}
	a, b := <-branches, <-branches
	require.NoError(t, a.err)
	require.NoError(t, b.err)
	require.ElementsMatch(t, []string{"102", "103"}, []string{a.task.ID, b.task.ID})
	require.ElementsMatch(t, []int64{1, 2}, []int64{a.task.AgentID, b.task.AgentID})
	require.NoError(t, fifo.Done(ctx, a.task.ID, model.StatusSuccess))

	blocked, stop := context.WithTimeout(ctx, 250*time.Millisecond)
	defer stop()
	join, err := fifo.Poll(blocked, a.task.AgentID, filter)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Nil(t, join)
	require.NoError(t, fifo.Done(ctx, b.task.ID, model.StatusSuccess))
	join, err = fifo.Poll(ctx, a.task.AgentID, filter)
	require.NoError(t, err)
	require.Equal(t, "104", join.ID)
	require.True(t, join.ShouldRun())
}

func TestSplitWorkflowWithMultipleRootsWaitsForOneClone(t *testing.T) {
	t.Parallel()
	const workflow = `steps:
  a:
    image: alpine
    commands: [touch a]
  b:
    image: alpine
    commands: [touch b]
  join:
    image: alpine
    commands: [ls a b]
    depends_on: [a, b]
`
	repo := &model.Repo{Trusted: model.TrustedConfiguration{Volumes: true}}
	pipeline := &model.Pipeline{ID: 1}
	originals := []*builder.Item{compileSplitTestItem(t, "ci", 1, workflow)}
	items, rows, err := planWorkflowTasks(repo, pipeline, originals, workflowsFromPipelineBuilder(pipeline, originals), splitConfig, server.TrustRoutingConfig{})
	require.NoError(t, err)
	require.Len(t, rows, 4)
	for i, row := range rows {
		row.ID = int64(i + 1)
	}
	setPipelineItemWorkflowIDs(items, rows)
	tasks, err := pipelineTasks(repo, nil, pipeline, items, server.TrustRoutingConfig{})
	require.NoError(t, err)
	require.Len(t, rows[0].Children, 1)
	assert.Equal(t, model.StepTypeClone, rows[0].Children[0].Type)
	assert.Nil(t, tasks[0].Dependencies)
	assert.Equal(t, []string{"1"}, tasks[1].Dependencies)
	assert.Equal(t, []string{"1"}, tasks[2].Dependencies)
	assert.Equal(t, []string{"2", "3"}, tasks[3].Dependencies)
}

func TestFailureOnlyWorkflowKeepsPrerequisiteIntact(t *testing.T) {
	t.Parallel()
	repo := &model.Repo{Trusted: model.TrustedConfiguration{Volumes: true}}
	pipeline := &model.Pipeline{ID: 1}
	originals := []*builder.Item{
		compileSplitTestItem(t, "ci", 1, diamondWorkflow),
		compileSplitTestItem(t, "notify", 2, sequentialWorkflow),
	}
	originals[1].RunsOn = []string{string(model.StatusFailure)}
	originals[1].DependsOn = constraint.DependsOn{{Name: "ci"}}
	items, rows, err := planWorkflowTasks(repo, pipeline, originals, workflowsFromPipelineBuilder(pipeline, originals), splitConfig, server.TrustRoutingConfig{})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	ci, notify := rows[0], rows[1]
	ci.ID, notify.ID = 1, 2
	setPipelineItemWorkflowIDs(items, rows)
	tasks, err := pipelineTasks(repo, nil, pipeline, items, server.TrustRoutingConfig{})
	require.NoError(t, err)
	assert.Equal(t, []string{"1"}, tasks[1].Dependencies)
	tasks[1].DepStatus["1"] = model.StatusFailure
	assert.True(t, tasks[1].ShouldRun())
}

func TestSplitWorkflowDependenciesStayInMatrixAxis(t *testing.T) {
	t.Parallel()
	repo := &model.Repo{Trusted: model.TrustedConfiguration{Volumes: true}}
	pipeline := &model.Pipeline{ID: 1}
	originals := []*builder.Item{
		compileSplitTestItem(t, "ci", 1, diamondWorkflow),
		compileSplitTestItem(t, "ci", 2, diamondWorkflow),
		compileSplitTestItem(t, "publish", 3, sequentialWorkflow),
	}
	originals[2].DependsOn = constraint.DependsOn{{Name: "ci"}}
	items, rows, err := planWorkflowTasks(repo, pipeline, originals, workflowsFromPipelineBuilder(pipeline, originals), splitConfig, server.TrustRoutingConfig{})
	require.NoError(t, err)
	require.Len(t, rows, 9)
	for i, row := range rows {
		row.ID = int64(i + 1)
	}
	setPipelineItemWorkflowIDs(items, rows)
	tasks, err := pipelineTasks(repo, nil, pipeline, items, server.TrustRoutingConfig{})
	require.NoError(t, err)
	assert.Equal(t, []string{"1"}, tasks[1].Dependencies)
	assert.Equal(t, []string{"5"}, tasks[5].Dependencies)
	assert.NotEqual(t, items[0].Config.SharedWorkspace, items[4].Config.SharedWorkspace)
	assert.ElementsMatch(t, []string{"1", "2", "3", "4", "5", "6", "7", "8"}, tasks[8].Dependencies)
}
