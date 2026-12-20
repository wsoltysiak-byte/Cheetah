// Copyright 2022 Woodpecker Authors
// Copyright 2018 Drone.IO Inc.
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

package datastore

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
)

func TestWorkflowLoad(t *testing.T) {
	store, closer := newTestStore(t, new(model.Step), new(model.Pipeline), new(model.Workflow))
	defer closer()

	wf := &model.Workflow{
		PipelineID: 1,
		PID:        1,
		Name:       "cheetah",
		Children: []*model.Step{
			{
				UUID:       "ea6d4008-8ace-4f8a-ad03-53f1756465d9",
				PipelineID: 1,
				PID:        2,
				PPID:       1,
				State:      "success",
			},
			{
				UUID:       "2bf387f7-2913-4907-814c-c9ada88707c0",
				PipelineID: 1,
				PID:        3,
				PPID:       1,
				Name:       "build",
				State:      "success",
			},
		},
	}
	assert.NoError(t, store.WorkflowsCreate([]*model.Workflow{wf}))
	workflowGet, err := store.WorkflowLoad(1)
	assert.NoError(t, err)
	assert.EqualValues(t, 1, workflowGet.PipelineID)
	assert.Equal(t, 1, workflowGet.PID)
	assert.Len(t, workflowGet.Children, 0)
}

func TestWorkflowGetTree(t *testing.T) {
	store, closer := newTestStore(t, new(model.Step), new(model.Pipeline), new(model.Workflow))
	defer closer()

	wf := &model.Workflow{
		PipelineID: 1,
		PID:        1,
		Name:       "cheetah",
		DependsOn:  []string{"lint"},
		Children: []*model.Step{
			{
				UUID:       "ea6d4008-8ace-4f8a-ad03-53f1756465d9",
				PipelineID: 1,
				PID:        2,
				PPID:       1,
				Name:       "test",
				State:      "success",
			},
			{
				UUID:       "2bf387f7-2913-4907-814c-c9ada88707c0",
				PipelineID: 1,
				PID:        3,
				PPID:       1,
				Name:       "build",
				DependsOn:  []string{"test"},
				State:      "success",
			},
		},
	}
	assert.NoError(t, store.WorkflowsCreate([]*model.Workflow{wf}))

	workflowsGet, err := store.WorkflowGetTree(&model.Pipeline{ID: 1})
	assert.NoError(t, err)
	assert.Len(t, workflowsGet, 1)
	workflowGet := workflowsGet[0]
	assert.Equal(t, "cheetah", workflowGet.Name)
	assert.Equal(t, []string{"lint"}, workflowGet.DependsOn)
	assert.Len(t, workflowGet.Children, 2)
	assert.Equal(t, 2, workflowGet.Children[0].PID)
	assert.Equal(t, 3, workflowGet.Children[1].PID)
	assert.Equal(t, []string{"test"}, workflowGet.Children[1].DependsOn)
}

func TestWorkflowGetTreeMultipleWorkflows(t *testing.T) {
	store, closer := newTestStore(t, new(model.Step), new(model.Workflow))
	defer closer()

	const pipelineID = 10
	pipeline := &model.Pipeline{ID: pipelineID}
	require.NoError(t, store.WorkflowsCreate([]*model.Workflow{
		{PipelineID: pipelineID, PID: 4, Name: "empty"},
		{PipelineID: pipelineID, PID: 2, Name: "build", DependsOn: []string{"lint"}, Children: []*model.Step{
			{PipelineID: pipelineID, PID: 8, PPID: 2, Name: "package", DependsOn: []string{"compile"}},
			{PipelineID: pipelineID, PID: 5, PPID: 2, Name: "compile"},
		}},
		{PipelineID: pipelineID, PID: 1, Name: "lint", Children: []*model.Step{
			{PipelineID: pipelineID, PID: 6, PPID: 1, Name: "check"},
		}},
		{PipelineID: 11, PID: 1, Name: "other pipeline", Children: []*model.Step{
			{PipelineID: 11, PID: 6, PPID: 1, Name: "unrelated"},
		}},
	}))

	want, err := store.WorkflowList(pipeline)
	require.NoError(t, err)
	for _, wf := range want {
		wf.Children, err = store.StepListFromWorkflowFind(wf)
		require.NoError(t, err)
	}

	tree, err := store.WorkflowGetTree(pipeline)
	require.NoError(t, err)
	require.Equal(t, want, tree)
	require.Len(t, tree, 3)
	assert.NotEqual(t, tree[0].ID, int64(tree[0].PID))
	assert.Equal(t, "check", tree[0].Children[0].Name)
	assert.Equal(t, "compile", tree[1].Children[0].Name)
	assert.Equal(t, "package", tree[1].Children[1].Name)
	assert.Empty(t, tree[2].Children)

	tree, err = store.WorkflowGetTree(&model.Pipeline{ID: 12})
	require.NoError(t, err)
	assert.Empty(t, tree)
}

func TestWorkflowUpdate(t *testing.T) {
	store, closer := newTestStore(t, new(model.Step), new(model.Pipeline), new(model.Workflow))
	defer closer()

	wf := &model.Workflow{
		PipelineID: 1,
		PID:        1,
		Name:       "cheetah",
		State:      "pending",
	}
	assert.NoError(t, store.WorkflowsCreate([]*model.Workflow{wf}))
	workflowGet, err := store.WorkflowLoad(1)
	assert.NoError(t, err)

	assert.Equal(t, model.StatusValue("pending"), workflowGet.State)

	wf.State = "success"

	assert.NoError(t, store.WorkflowUpdate(wf))
	workflowGet, err = store.WorkflowLoad(1)
	assert.NoError(t, err)
	assert.Equal(t, model.StatusValue("success"), workflowGet.State)
}
