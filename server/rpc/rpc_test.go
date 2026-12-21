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

package rpc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/wsoltysiak-byte/cheetah/v3/rpc"
	"github.com/wsoltysiak-byte/cheetah/v3/server"
	"github.com/wsoltysiak-byte/cheetah/v3/server/forge"
	forge_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/forge/mocks"
	"github.com/wsoltysiak-byte/cheetah/v3/server/logging"
	"github.com/wsoltysiak-byte/cheetah/v3/server/metric"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/pipeline"
	"github.com/wsoltysiak-byte/cheetah/v3/server/pubsub/memory"
	"github.com/wsoltysiak-byte/cheetah/v3/server/queue"
	queue_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/queue/mocks"
	"github.com/wsoltysiak-byte/cheetah/v3/server/scheduler"
	scheduler_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/scheduler/mocks"
	log_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/services/log/mocks"
	manager_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/services/mocks"
	store_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/store/mocks"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store/types"
	"google.golang.org/grpc/metadata"
)

func TestRegisterAgent(t *testing.T) {
	t.Run("When existing agent Name is empty it should update Name with hostname from metadata", func(t *testing.T) {
		store := store_mocks.NewMockStore(t)
		storeAgent := new(model.Agent)
		storeAgent.ID = 1337
		updatedAgent := model.Agent{
			ID:          1337,
			Created:     0,
			Updated:     0,
			Name:        "hostname",
			OwnerID:     0,
			Token:       "",
			LastContact: 0,
			Platform:    "platform",
			Backend:     "backend",
			Capacity:    2,
			Version:     "version",
			NoSchedule:  false,
		}

		store.On("AgentFind", int64(1337)).Once().Return(storeAgent, nil)
		store.On("AgentUpdate", &updatedAgent).Once().Return(nil)
		grpc := RPC{
			store: store,
		}
		ctx := metadata.NewIncomingContext(
			t.Context(),
			metadata.Pairs("hostname", "hostname"),
		)
		ctx = context.WithValue(ctx, agentIDKey, int64(1337))
		agentID, err := grpc.RegisterAgent(ctx, rpc.AgentInfo{
			Version:  "version",
			Platform: "platform",
			Backend:  "backend",
			Capacity: 2,
		})
		require.NoError(t, err)

		assert.EqualValues(t, 1337, agentID)
	})

	t.Run("When existing agent hostname is present it should not update the hostname", func(t *testing.T) {
		store := store_mocks.NewMockStore(t)
		storeAgent := new(model.Agent)
		storeAgent.ID = 1337
		storeAgent.Name = "originalHostname"
		updatedAgent := model.Agent{
			ID:          1337,
			Created:     0,
			Updated:     0,
			Name:        "originalHostname",
			OwnerID:     0,
			Token:       "",
			LastContact: 0,
			Platform:    "platform",
			Backend:     "backend",
			Capacity:    2,
			Version:     "version",
			NoSchedule:  false,
		}

		store.On("AgentFind", int64(1337)).Once().Return(storeAgent, nil)
		store.On("AgentUpdate", &updatedAgent).Once().Return(nil)
		grpc := RPC{
			store: store,
		}
		ctx := metadata.NewIncomingContext(
			t.Context(),
			metadata.Pairs("hostname", "newHostname"),
		)
		ctx = context.WithValue(ctx, agentIDKey, int64(1337))
		agentID, err := grpc.RegisterAgent(ctx, rpc.AgentInfo{
			Version:  "version",
			Platform: "platform",
			Backend:  "backend",
			Capacity: 2,
		})
		require.NoError(t, err)

		assert.EqualValues(t, 1337, agentID)
	})
}

func TestRPCNext(t *testing.T) {
	t.Run("When the agent sends no labels it should poll with the server labels", func(t *testing.T) {
		agent := defaultAgent()
		serverLabels, err := agent.GetServerLabels()
		require.NoError(t, err)

		store := store_mocks.NewMockStore(t)
		store.On("AgentFind", agent.ID).Once().Return(agent, nil)
		sched := scheduler_mocks.NewMockScheduler(t)
		sched.On("Poll", mock.Anything, agent.ID, rpc.Filter{Labels: serverLabels}, mock.Anything).Once().Return(nil, nil)
		grpc := RPC{
			store:     store,
			scheduler: sched,
		}

		ctx := context.WithValue(t.Context(), agentIDKey, agent.ID)
		workflow, err := grpc.Next(ctx, rpc.Filter{})
		require.NoError(t, err)
		assert.Nil(t, workflow)
	})
}

func TestCompleteChildrenIfParentCompleted(t *testing.T) {
	t.Run("When a service step is still running it should update state so workflow finishes as success", func(t *testing.T) {
		successStep := &model.Step{
			ID:      1,
			State:   model.StatusSuccess,
			Started: 1234567800,
		}
		runningService := &model.Step{
			ID:      2,
			State:   model.StatusRunning,
			Started: 1234567800,
		}
		workflow := model.Workflow{
			ID:       7,
			State:    model.StatusRunning,
			Children: []*model.Step{successStep, runningService},
		}

		mockStore := store_mocks.NewMockStore(t)
		mockStore.On("StepUpdate", mock.Anything).Return(nil)
		mockStore.On("WorkflowUpdate", mock.Anything).Return(nil)

		s := RPC{store: mockStore}
		s.completeChildrenIfParentCompleted(&workflow, 1234567900)

		assert.Equal(t, model.StatusSuccess, runningService.State)
		assert.Equal(t, int64(1234567900), runningService.Finished)

		result, err := pipeline.UpdateWorkflowStatusToDone(mockStore, workflow, rpc.WorkflowState{
			Started:  1234567800,
			Finished: 1234567900,
		})
		require.NoError(t, err)
		assert.Equal(t, model.StatusSuccess, result.State)
	})
}

func TestUpdateAgentLastWork(t *testing.T) {
	t.Run("When last work was never updated it should update last work timestamp", func(t *testing.T) {
		agent := model.Agent{
			LastWork: 0,
		}
		store := store_mocks.NewMockStore(t)
		rpc := RPC{
			store: store,
		}
		store.On("AgentUpdate", mock.Anything).Once().Return(nil)

		err := rpc.updateAgentLastWork(&agent)
		assert.NoError(t, err)

		assert.NotZero(t, agent.LastWork)
	})

	t.Run("When last work was updated over a minute ago it should update last work timestamp", func(t *testing.T) {
		lastWork := time.Now().Add(-time.Hour).Unix()
		agent := model.Agent{
			LastWork: lastWork,
		}
		store := store_mocks.NewMockStore(t)
		rpc := RPC{
			store: store,
		}
		store.On("AgentUpdate", mock.Anything).Once().Return(nil)

		err := rpc.updateAgentLastWork(&agent)
		assert.NoError(t, err)

		assert.NotEqual(t, lastWork, agent.LastWork)
	})

	t.Run("When last work was updated in the last minute it should not update last work timestamp again", func(t *testing.T) {
		lastWork := time.Now().Add(-time.Second * 30).Unix()
		agent := model.Agent{
			LastWork: lastWork,
		}
		rpc := RPC{}

		err := rpc.updateAgentLastWork(&agent)
		assert.NoError(t, err)

		assert.Equal(t, lastWork, agent.LastWork)
	})
}

func storeCalls(m *store_mocks.MockStore, method string) int {
	n := 0
	for _, c := range m.Calls {
		if c.Method == method {
			n++
		}
	}
	return n
}

func TestRPCUpdateCache(t *testing.T) {
	setup := func(t *testing.T) (RPC, *store_mocks.MockStore, context.Context, *model.Workflow) {
		t.Helper()
		mockStore := store_mocks.NewMockStore(t)
		workflow := defaultWorkflow(model.StatusPending)
		step := defaultStep(model.StatusRunning)

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil).Maybe()
		mockStore.On("AgentFind", int64(1)).Return(defaultAgent(), nil).Maybe()
		mockStore.On("GetPipeline", int64(20)).Return(defaultPipeline(model.StatusRunning), nil).Maybe()
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil).Maybe()
		mockStore.On("GetUser", mock.Anything).Return(nil, errors.New("user not found")).Maybe()
		mockStore.On("WorkflowUpdate", mock.Anything).Return(nil).Maybe()
		mockStore.On("AgentUpdate", mock.Anything).Return(nil).Maybe()
		mockStore.On("StepByUUID", "step-uuid-123").Return(step, nil).Maybe()
		mockStore.On("StepByUUID", "unknown").Return(nil, errors.New("not found")).Maybe()
		mockStore.On("StepUpdate", mock.Anything).Return(nil).Maybe()

		return newTestRPC(t, mockStore, nil), mockStore, context.WithValue(t.Context(), agentIDKey, int64(1)), workflow
	}
	stepState := rpc.StepState{StepUUID: "step-uuid-123", Started: 100}

	t.Run("updates after Init read the workflow, agent, step and repo once and never the pipeline", func(t *testing.T) {
		rpcInst, mockStore, ctx, _ := setup(t)
		require.NoError(t, rpcInst.Init(ctx, "30", rpc.WorkflowState{Started: 100}))
		require.Equal(t, 1, storeCalls(mockStore, "GetPipeline"))
		before := len(mockStore.Calls)

		for range 3 {
			require.NoError(t, rpcInst.Update(ctx, "30", stepState))
		}

		reads := make(map[string]int)
		for _, c := range mockStore.Calls[before:] {
			reads[c.Method]++
		}
		assert.Equal(t, map[string]int{
			"WorkflowLoad": 3,
			"AgentFind":    3,
			"StepByUUID":   3,
			"GetRepo":      3,
			"StepUpdate":   3, // exactly one write per state change
		}, reads)
	})

	t.Run("without Init the first update fills the cache", func(t *testing.T) {
		rpcInst, mockStore, ctx, _ := setup(t)
		for range 3 {
			require.NoError(t, rpcInst.Update(ctx, "30", stepState))
		}
		assert.Equal(t, 1, storeCalls(mockStore, "GetPipeline"))
	})

	t.Run("a canceled pipeline is reloaded", func(t *testing.T) {
		rpcInst, mockStore, ctx, workflow := setup(t)
		require.NoError(t, rpcInst.Init(ctx, "30", rpc.WorkflowState{Started: 100}))
		require.NoError(t, rpcInst.Update(ctx, "30", stepState))
		require.Equal(t, 1, storeCalls(mockStore, "GetPipeline"))

		mockStore.On("UpdatePipeline", mock.Anything).Return(nil)
		sched := scheduler_mocks.NewMockScheduler(t)
		sched.On("CancelWorkflows", mock.Anything, mock.Anything).Return(nil).Maybe()
		sched.On("PublishPipelineEvent", mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		origSched := server.Config.Services.Scheduler
		server.Config.Services.Scheduler = sched
		t.Cleanup(func() { server.Config.Services.Scheduler = origSched })
		running := defaultPipeline(model.StatusRunning)
		mockStore.On("WorkflowGetTree", mock.MatchedBy(func(p *model.Pipeline) bool {
			return p.ID == running.ID
		})).Return([]*model.Workflow{workflow}, nil).Twice()
		mockForge := forge_mocks.NewMockForge(t)
		mockForge.EXPECT().Status(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		require.NoError(t, pipeline.Cancel(ctx, mockForge, mockStore, defaultRepo(), &model.User{}, running, &model.CancelInfo{}))

		require.NoError(t, rpcInst.Update(ctx, "30", stepState))
		assert.Equal(t, 2, storeCalls(mockStore, "GetPipeline"))
		// the new snapshot is cached again
		require.NoError(t, rpcInst.Update(ctx, "30", stepState))
		assert.Equal(t, 2, storeCalls(mockStore, "GetPipeline"))
	})

	t.Run("an error drops the cache entry", func(t *testing.T) {
		rpcInst, mockStore, ctx, _ := setup(t)
		require.NoError(t, rpcInst.Init(ctx, "30", rpc.WorkflowState{Started: 100}))
		require.Error(t, rpcInst.Update(ctx, "30", rpc.StepState{StepUUID: "unknown"}))
		require.NoError(t, rpcInst.Update(ctx, "30", stepState))
		assert.Equal(t, 2, storeCalls(mockStore, "GetPipeline"))
	})

	t.Run("cached pipeline does not bypass the workflow state check", func(t *testing.T) {
		rpcInst, mockStore, ctx, workflow := setup(t)
		require.NoError(t, rpcInst.Init(ctx, "30", rpc.WorkflowState{Started: 100}))
		workflow.State = model.StatusSuccess
		err := rpcInst.Update(ctx, "30", stepState)
		assert.ErrorIs(t, err, ErrAgentIllegalWorkflowReRunStateChange)
		assert.Zero(t, storeCalls(mockStore, "StepUpdate"))
	})

	t.Run("cached pipeline does not bypass the agent permission check", func(t *testing.T) {
		rpcInst, mockStore, ctx, workflow := setup(t)
		require.NoError(t, rpcInst.Init(ctx, "30", rpc.WorkflowState{Started: 100}))
		workflow.AgentID = 99
		err := rpcInst.Update(ctx, "30", stepState)
		assert.ErrorIs(t, err, ErrAgentIllegalWorkflowAgentID)
		assert.Zero(t, storeCalls(mockStore, "StepUpdate"))
	})
}

// newTestRPC creates an RPC instance with common test infrastructure.
func newTestRPC(t *testing.T, mockStore *store_mocks.MockStore, q queue.Queue) RPC {
	t.Helper()

	pipelineTime := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: "cheetah_test",
		Name:      "pipeline_time_" + t.Name(),
	}, []string{"repo", "branch", "status", "pipeline"})
	pipelineCount := prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "cheetah_test",
		Name:      "pipeline_count_" + t.Name(),
	}, []string{"repo", "branch", "status", "pipeline"})

	return RPC{
		store:         mockStore,
		scheduler:     scheduler.NewScheduler(t.Context(), mockStore, q, memory.New()),
		logger:        logging.New(),
		pipelineTime:  pipelineTime,
		pipelineCount: pipelineCount,
		updates:       newUpdateCache(),
	}
}

// defaultAgent returns a system agent (OrgID=-1) that can access any repo.
func defaultAgent() *model.Agent {
	return &model.Agent{
		ID:    1,
		Name:  "test-agent",
		OrgID: model.IDNotSet,
	}
}

// orgAgent999 returns an agent scoped to a specific org.
func orgAgent999() *model.Agent {
	return &model.Agent{
		ID:    2,
		Name:  "org-agent",
		OrgID: 999,
	}
}

func defaultRepo() *model.Repo {
	return &model.Repo{
		ID:       10,
		OrgID:    100,
		FullName: "test-org/test-repo",
	}
}

func defaultPipeline(status model.StatusValue) *model.Pipeline {
	return &model.Pipeline{
		ID:     20,
		RepoID: 10,
		Status: status,
		Branch: "main",
	}
}

func defaultWorkflow(state model.StatusValue) *model.Workflow {
	return &model.Workflow{
		ID:         30,
		PipelineID: 20,
		AgentID:    1,
		State:      state,
		Name:       "test-workflow",
	}
}

func defaultStep(state model.StatusValue) *model.Step {
	return &model.Step{
		ID:         40,
		UUID:       "step-uuid-123",
		PipelineID: 20,
		State:      state,
	}
}

func TestRPCUpdate(t *testing.T) {
	t.Run("happy path", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		mockLogStore := log_mocks.NewMockService(t)
		origLogStore := server.Config.Services.LogStore
		server.Config.Services.LogStore = mockLogStore
		t.Cleanup(func() { server.Config.Services.LogStore = origLogStore })

		agent := defaultAgent()
		repo := defaultRepo()
		pipeline := defaultPipeline(model.StatusRunning)
		workflow := defaultWorkflow(model.StatusRunning)
		step := defaultStep(model.StatusRunning)

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("StepByUUID", "step-uuid-123").Return(step, nil)
		mockStore.On("GetRepo", int64(10)).Return(repo, nil)
		// pipeline.UpdateStepStatus calls StepUpdate
		mockStore.On("StepUpdate", mock.Anything).Return(nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Update(ctx, "30", rpc.StepState{
			StepUUID: "step-uuid-123",
			Started:  100,
			Exited:   false,
		})
		assert.NoError(t, err)
	})

	t.Run("allow terminal step update when workflow already finished", func(t *testing.T) {
		// When the workflow is already finished, a step update that moves the
		// step to a terminal state (e.g. reporting exit code) should be allowed.
		mockStore := store_mocks.NewMockStore(t)
		mockLogStore := log_mocks.NewMockService(t)
		origLogStore := server.Config.Services.LogStore
		server.Config.Services.LogStore = mockLogStore
		t.Cleanup(func() { server.Config.Services.LogStore = origLogStore })

		agent := defaultAgent()
		pipeline := defaultPipeline(model.StatusRunning)
		workflow := defaultWorkflow(model.StatusSuccess) // finished
		step := defaultStep(model.StatusRunning)

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("StepByUUID", "step-uuid-123").Return(step, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)
		mockStore.On("StepUpdate", mock.Anything).Return(nil)
		mockLogStore.On("StepFinished", mock.Anything, mock.Anything).Return(nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		// Step reports exit → it will transition to success/failure (terminal)
		err := rpcInst.Update(ctx, "30", rpc.StepState{
			StepUUID: "step-uuid-123",
			Exited:   true,
			ExitCode: 0,
		})
		assert.NoError(t, err)
	})

	t.Run("reject non-terminal step update when workflow already finished", func(t *testing.T) {
		// When the workflow is already finished, a step update that would keep
		// the step in a non-terminal state (e.g. just started, no exit) is rejected.
		mockStore := store_mocks.NewMockStore(t)
		agent := defaultAgent()
		pipeline := defaultPipeline(model.StatusRunning)
		workflow := defaultWorkflow(model.StatusSuccess) // finished
		step := defaultStep(model.StatusRunning)

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("StepByUUID", "step-uuid-123").Return(step, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		// Step reports started but not exited → still running (non-terminal)
		err := rpcInst.Update(ctx, "30", rpc.StepState{StepUUID: "step-uuid-123"})
		assert.ErrorIs(t, err, ErrAgentIllegalWorkflowReRunStateChange)
	})

	t.Run("reject step update when workflow blocked", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := defaultAgent()
		pipeline := defaultPipeline(model.StatusBlocked)
		workflow := defaultWorkflow(model.StatusBlocked)
		step := defaultStep(model.StatusRunning)

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("StepByUUID", "step-uuid-123").Return(step, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Update(ctx, "30", rpc.StepState{StepUUID: "step-uuid-123"})
		assert.ErrorIs(t, err, ErrAgentIllegalWorkflowReRunStateChange)
	})

	t.Run("reject step belongs to different pipeline", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := defaultAgent()
		pipeline := defaultPipeline(model.StatusRunning)
		workflow := defaultWorkflow(model.StatusRunning)
		step := &model.Step{
			ID:         40,
			UUID:       "step-uuid-123",
			PipelineID: 999, // different pipeline!
			State:      model.StatusRunning,
		}

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("StepByUUID", "step-uuid-123").Return(step, nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Update(ctx, "30", rpc.StepState{StepUUID: "step-uuid-123"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "does not belong to current workflow")
	})

	t.Run("reject step of another workflow in the same pipeline", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := defaultAgent()
		pipeline := defaultPipeline(model.StatusRunning)
		workflow := defaultWorkflow(model.StatusRunning)
		step := defaultStep(model.StatusRunning)
		step.PPID = workflow.PID + 1 // step of a sibling workflow

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("StepByUUID", "step-uuid-123").Return(step, nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Update(ctx, "30", rpc.StepState{StepUUID: "step-uuid-123", Exited: true})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "does not belong to current workflow")
	})

	t.Run("reject agent from wrong org", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := orgAgent999()
		repo := defaultRepo() // org 100
		pipeline := defaultPipeline(model.StatusRunning)
		workflow := defaultWorkflow(model.StatusRunning)
		step := defaultStep(model.StatusRunning)

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("AgentFind", int64(2)).Return(agent, nil)
		mockStore.On("StepByUUID", "step-uuid-123").Return(step, nil)
		mockStore.On("GetRepo", int64(10)).Return(repo, nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(2))

		err := rpcInst.Update(ctx, "30", rpc.StepState{StepUUID: "step-uuid-123"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not allowed to interact")
	})

	t.Run("reject invalid workflow ID", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Update(ctx, "not-a-number", rpc.StepState{StepUUID: "step-uuid-123"})
		assert.Error(t, err)
	})

	t.Run("reject nonexistent workflow", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		mockStore.On("WorkflowLoad", int64(999)).Return(nil, errors.New("not found"))

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Update(ctx, "999", rpc.StepState{StepUUID: "step-uuid-123"})
		assert.Error(t, err)
	})

	t.Run("reject nonexistent step UUID", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := defaultAgent()
		pipeline := defaultPipeline(model.StatusRunning)
		workflow := defaultWorkflow(model.StatusRunning)

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("StepByUUID", "nonexistent").Return(nil, errors.New("not found"))

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Update(ctx, "30", rpc.StepState{StepUUID: "nonexistent"})
		assert.Error(t, err)
	})

	t.Run("reject missing agent metadata", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		pipeline := defaultPipeline(model.StatusRunning)
		workflow := defaultWorkflow(model.StatusRunning)

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		// no agent_id in metadata
		ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs())

		err := rpcInst.Update(ctx, "30", rpc.StepState{StepUUID: "step-uuid-123"})
		assert.Error(t, err)
	})
}

type workflowInitBatchStore struct {
	*store_mocks.MockStore
}

func (s workflowInitBatchStore) UpdatePipelineAndWorkflow(p *model.Pipeline, w *model.Workflow) error {
	return s.Called(p, w).Error(0)
}

func pipelineQueueWaitSample(t *testing.T) (uint64, float64) {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() == "cheetah_pipeline_queue_wait_seconds" {
			histogram := family.Metric[0].GetHistogram()
			return histogram.GetSampleCount(), histogram.GetSampleSum()
		}
	}
	t.Fatal("pipeline queue wait histogram not exported")
	return 0, 0
}

func TestRPCInit(t *testing.T) {
	const started int64 = 100
	for _, tc := range []struct {
		name        string
		pipelineErr error
		workflowErr error
	}{
		{name: "legacy starts a pending pipeline and workflow"},
		{name: "legacy logs a pipeline write error but starts the workflow", pipelineErr: errors.New("pipeline write failed")},
		{name: "legacy returns a workflow write error", workflowErr: errors.New("workflow write failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			if tc.pipelineErr != nil {
				original := log.Logger
				log.Logger = zerolog.New(&logs)
				t.Cleanup(func() { log.Logger = original })
			}

			mockStore := store_mocks.NewMockStore(t)
			agent := defaultAgent()
			repo := defaultRepo()
			p := defaultPipeline(model.StatusPending)
			w := defaultWorkflow(model.StatusPending)
			wantPipeline, wantWorkflow := *p, *w
			wantPipeline.Status, wantPipeline.Started = model.StatusRunning, started
			wantWorkflow.State, wantWorkflow.Started = model.StatusRunning, started

			mockStore.On("WorkflowLoad", w.ID).Return(w, nil).Once()
			mockStore.On("AgentFind", agent.ID).Return(agent, nil).Once()
			mockStore.On("GetPipeline", p.ID).Return(p, nil).Once()
			mockStore.On("GetRepo", repo.ID).Return(repo, nil).Once()
			pipelineWrite := mockStore.On("UpdatePipeline", &wantPipeline).Return(tc.pipelineErr).Once()
			workflowWrite := mockStore.On("WorkflowUpdate", &wantWorkflow).Return(tc.workflowErr).Once()
			mock.InOrder(pipelineWrite, workflowWrite)
			if tc.workflowErr == nil {
				mockStore.On("GetUser", repo.UserID).Return(nil, errors.New("user not found")).Once()
				mockStore.On("AgentUpdate", agent).Return(nil).Once()
			}

			rpcInst := newTestRPC(t, mockStore, nil)
			ctx := context.WithValue(t.Context(), agentIDKey, agent.ID)

			err := rpcInst.Init(ctx, "30", rpc.WorkflowState{Started: started})
			if tc.workflowErr != nil {
				require.ErrorIs(t, err, tc.workflowErr)
				_, cached := rpcInst.updates.get(w.ID, p.ID)
				assert.False(t, cached)
			} else {
				require.NoError(t, err)
			}
			if tc.pipelineErr != nil {
				assert.Contains(t, logs.String(), tc.pipelineErr.Error())
			}
		})
	}

	t.Run("capable store does not batch an already running pipeline", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := defaultAgent()
		repo := defaultRepo()
		p := defaultPipeline(model.StatusRunning)
		p.Created = 25
		p.Started = 50
		w := defaultWorkflow(model.StatusPending)
		wantWorkflow := *w
		wantWorkflow.State, wantWorkflow.Started = model.StatusRunning, started

		mockStore.On("WorkflowLoad", w.ID).Return(w, nil).Once()
		mockStore.On("AgentFind", agent.ID).Return(agent, nil).Once()
		mockStore.On("GetPipeline", p.ID).Return(p, nil).Once()
		mockStore.On("GetRepo", repo.ID).Return(repo, nil).Once()
		mockStore.On("GetUser", repo.UserID).Return(nil, errors.New("user not found")).Once()
		mockStore.On("WorkflowUpdate", &wantWorkflow).Return(nil).Once()
		mockStore.On("AgentUpdate", agent).Return(nil).Once()

		rpcInst := newTestRPC(t, mockStore, nil)
		rpcInst.store = workflowInitBatchStore{mockStore}
		ctx := context.WithValue(t.Context(), agentIDKey, agent.ID)

		beforeCount, beforeSum := pipelineQueueWaitSample(t)
		require.NoError(t, rpcInst.Init(ctx, "30", rpc.WorkflowState{Started: started}))
		count, sum := pipelineQueueWaitSample(t)
		assert.Equal(t, beforeCount, count)
		assert.Equal(t, beforeSum, sum)
		cached, ok := rpcInst.updates.get(w.ID, p.ID)
		require.True(t, ok)
		assert.Equal(t, int64(50), cached.Started)
	})

	for _, tc := range []struct {
		name       string
		invalidate bool
	}{
		{name: "batch starts pending pipeline and workflow and reports running status"},
		{name: "batch does not cache a snapshot invalidated during the load", invalidate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CHEETAH_ASYNC_FORGE_STATUS", "false")
			mockStore := store_mocks.NewMockStore(t)
			agent := defaultAgent()
			repo := defaultRepo()
			repo.UserID = 40
			p := defaultPipeline(model.StatusPending)
			p.Created = started - 25
			w := defaultWorkflow(model.StatusPending)
			user := &model.User{ID: repo.UserID, Expiry: time.Now().Add(time.Hour).Unix()}
			wantPipeline, wantWorkflow := *p, *w
			wantPipeline.Status, wantPipeline.Started = model.StatusRunning, started
			wantWorkflow.State, wantWorkflow.Started = model.StatusRunning, started
			ctx := context.WithValue(t.Context(), agentIDKey, agent.ID)

			mockStore.On("WorkflowLoad", w.ID).Return(w, nil).Once()
			mockStore.On("AgentFind", agent.ID).Return(agent, nil).Once()
			load := mockStore.On("GetPipeline", p.ID).Return(p, nil).Once()
			mockStore.On("GetRepo", repo.ID).Return(repo, nil).Once()
			mockStore.On("UpdatePipelineAndWorkflow", &wantPipeline, &wantWorkflow).Return(nil).Once().Run(func(args mock.Arguments) {
				assert.NotSame(t, p, args.Get(0))
				assert.NotSame(t, w, args.Get(1))
			})
			mockStore.On("GetUser", repo.UserID).Return(user, nil).Once()
			mockStore.On("AgentUpdate", agent).Return(nil).Once()
			if tc.invalidate {
				cancelStore := store_mocks.NewMockStore(t)
				cancelStore.On("WorkflowGetTree", mock.Anything).Return(nil, errors.New("cannot load workflow tree")).Once()
				load.Run(func(mock.Arguments) {
					// Cancel invalidates snapshots even if its subsequent store work fails.
					require.Error(t, pipeline.Cancel(ctx, nil, cancelStore, repo, user, p, &model.CancelInfo{}))
				})
			}

			mockForge := forge_mocks.NewMockForge(t)
			mockForge.EXPECT().Status(mock.Anything, user, repo, &wantPipeline, &wantWorkflow).Return(nil).Once()
			manager := manager_mocks.NewMockManager(t)
			manager.EXPECT().ForgeFromRepo(repo).Return(mockForge, nil).Once()
			origManager := server.Config.Services.Manager
			server.Config.Services.Manager = manager
			t.Cleanup(func() { server.Config.Services.Manager = origManager })

			rpcInst := newTestRPC(t, mockStore, nil)
			rpcInst.store = workflowInitBatchStore{mockStore}
			beforeCount, beforeSum := pipelineQueueWaitSample(t)
			require.NoError(t, rpcInst.Init(ctx, "30", rpc.WorkflowState{Started: started}))
			count, sum := pipelineQueueWaitSample(t)
			assert.Equal(t, beforeCount+1, count)
			assert.Equal(t, beforeSum+25, sum)
			cached, ok := rpcInst.updates.get(w.ID, p.ID)
			if tc.invalidate {
				assert.False(t, ok)
			} else {
				require.True(t, ok)
				assert.Equal(t, &wantPipeline, cached)
			}
		})
	}

	t.Run("batch failure publishes pending state without other updates", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := defaultAgent()
		repo := defaultRepo()
		p := defaultPipeline(model.StatusPending)
		p.Created = started - 25
		w := defaultWorkflow(model.StatusPending)
		wantPipeline, wantWorkflow := *p, *w
		wantPipeline.Status, wantPipeline.Started = model.StatusRunning, started
		wantWorkflow.State, wantWorkflow.Started = model.StatusRunning, started
		batchErr := errors.New("batch write failed")

		mockStore.On("WorkflowLoad", w.ID).Return(w, nil).Once()
		mockStore.On("AgentFind", agent.ID).Return(agent, nil).Once()
		mockStore.On("GetPipeline", p.ID).Return(p, nil).Once()
		mockStore.On("GetRepo", repo.ID).Return(repo, nil).Once()
		mockStore.On("UpdatePipelineAndWorkflow", &wantPipeline, &wantWorkflow).Return(batchErr).Once()
		mockStore.On("WorkflowGetTree", p).Return([]*model.Workflow{w}, nil).Once()

		mockScheduler := scheduler_mocks.NewMockScheduler(t)
		mockScheduler.EXPECT().PublishPipelineEvent(mock.Anything, repo, mock.MatchedBy(func(published *model.Pipeline) bool {
			return published.ID == p.ID && published.Status == model.StatusPending && published.Started == 0 &&
				len(published.Workflows) == 1 && published.Workflows[0].ID == w.ID &&
				published.Workflows[0].State == model.StatusPending && published.Workflows[0].Started == 0
		})).Return(nil).Once()

		rpcInst := newTestRPC(t, mockStore, nil)
		rpcInst.store = workflowInitBatchStore{mockStore}
		rpcInst.scheduler = mockScheduler
		ctx := context.WithValue(t.Context(), agentIDKey, agent.ID)

		beforeCount, beforeSum := pipelineQueueWaitSample(t)
		require.ErrorIs(t, rpcInst.Init(ctx, "30", rpc.WorkflowState{Started: started}), batchErr)
		count, sum := pipelineQueueWaitSample(t)
		assert.Equal(t, beforeCount, count)
		assert.Equal(t, beforeSum, sum)
		_, cached := rpcInst.updates.get(w.ID, p.ID)
		assert.False(t, cached)
	})

	t.Run("reject workflow already finished", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := defaultAgent()
		pipeline := defaultPipeline(model.StatusRunning)
		workflow := defaultWorkflow(model.StatusSuccess)

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Init(ctx, "30", rpc.WorkflowState{Started: 100})
		assert.ErrorIs(t, err, ErrAgentIllegalWorkflowReRunStateChange)
	})

	t.Run("reject workflow blocked", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := defaultAgent()
		pipeline := defaultPipeline(model.StatusRunning)
		workflow := defaultWorkflow(model.StatusBlocked)

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Init(ctx, "30", rpc.WorkflowState{Started: 100})
		assert.ErrorIs(t, err, ErrAgentIllegalWorkflowRun)
	})

	t.Run("reject agent wrong org", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := orgAgent999()
		pipeline := defaultPipeline(model.StatusRunning)
		workflow := defaultWorkflow(model.StatusPending)

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("AgentFind", int64(2)).Return(agent, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(2))

		err := rpcInst.Init(ctx, "30", rpc.WorkflowState{Started: 100})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not allowed to interact")
	})

	t.Run("reject invalid workflow ID", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Init(ctx, "not-a-number", rpc.WorkflowState{})
		assert.Error(t, err)
	})
}

func TestRPCDone(t *testing.T) {
	t.Run("happy path", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		mockQueue := queue_mocks.NewMockQueue(t)
		mockLogStore := log_mocks.NewMockService(t)
		origLogStore := server.Config.Services.LogStore
		server.Config.Services.LogStore = mockLogStore
		t.Cleanup(func() { server.Config.Services.LogStore = origLogStore })

		agent := defaultAgent()
		repo := defaultRepo()
		pipeline := defaultPipeline(model.StatusRunning)
		workflow := defaultWorkflow(model.StatusRunning)
		workflow.Children = []*model.Step{}

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil).Once()
		mockStore.On("StepListFromWorkflowFind", mock.Anything).Return([]*model.Step{}, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(repo, nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("WorkflowUpdate", mock.Anything).Return(nil)
		mockStore.On("WorkflowGetTree", mock.Anything).Return([]*model.Workflow{}, nil)
		mockStore.On("UpdatePipeline", mock.Anything).Return(nil)
		mockStore.On("GetUser", mock.Anything).Return(nil, errors.New("user not found"))
		mockStore.On("AgentUpdate", mock.Anything).Return(nil)
		mockQueue.On("Done", mock.Anything, mock.Anything, mock.Anything).Return(nil)

		rpcInst := newTestRPC(t, mockStore, mockQueue)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Done(ctx, "30", rpc.WorkflowState{Started: 100, Finished: 200})
		assert.NoError(t, err)
	})

	t.Run("skipped last workflow keeps pipeline finish time", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		mockQueue := queue_mocks.NewMockQueue(t)

		agent := defaultAgent()
		repo := defaultRepo()
		pipeline := defaultPipeline(model.StatusRunning)
		// a dependent workflow that never ran, because the workflow it depends on failed
		workflow := defaultWorkflow(model.StatusPending)
		workflow.Children = []*model.Step{}
		failedWorkflow := &model.Workflow{ID: 31, PipelineID: 20, State: model.StatusFailure, Started: 100, Finished: 200}
		// workflow tree as stored after this Done call marked the workflow skipped
		storedWorkflow := &model.Workflow{ID: 30, PipelineID: 20, State: model.StatusSkipped}

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("StepListFromWorkflowFind", mock.Anything).Return([]*model.Step{}, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(repo, nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("WorkflowUpdate", mock.Anything).Return(nil)
		mockStore.On("WorkflowGetTree", mock.Anything).Return([]*model.Workflow{failedWorkflow, storedWorkflow}, nil)
		mockStore.On("UpdatePipeline", mock.Anything).Return(nil)
		mockStore.On("GetUser", mock.Anything).Return(nil, errors.New("user not found"))
		mockQueue.On("Done", mock.Anything, mock.Anything, mock.Anything).Return(nil)

		rpcInst := newTestRPC(t, mockStore, mockQueue)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		// skipped workflows report neither a start nor a finish time
		err := rpcInst.Done(ctx, "30", rpc.WorkflowState{})
		require.NoError(t, err)

		mockStore.AssertCalled(t, "UpdatePipeline", mock.MatchedBy(func(p *model.Pipeline) bool {
			return p.Status == model.StatusFailure && p.Finished == 200
		}))
		// the agent only marked the workflow as done, it did no work
		assert.Zero(t, agent.LastWork)
	})

	t.Run("reject workflow already finished", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := defaultAgent()
		pipeline := defaultPipeline(model.StatusRunning)
		workflow := defaultWorkflow(model.StatusSuccess)

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Done(ctx, "30", rpc.WorkflowState{Finished: 200})
		assert.ErrorIs(t, err, ErrAgentIllegalWorkflowReRunStateChange)
	})

	t.Run("reject workflow blocked", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := defaultAgent()
		pipeline := defaultPipeline(model.StatusRunning)
		workflow := defaultWorkflow(model.StatusBlocked)

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Done(ctx, "30", rpc.WorkflowState{Finished: 200})
		assert.ErrorIs(t, err, ErrAgentIllegalWorkflowRun)
	})

	t.Run("reject agent wrong org", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := orgAgent999()
		pipeline := defaultPipeline(model.StatusRunning)
		workflow := defaultWorkflow(model.StatusRunning)

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)
		mockStore.On("AgentFind", int64(2)).Return(agent, nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(2))

		err := rpcInst.Done(ctx, "30", rpc.WorkflowState{Finished: 200})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not allowed to interact")
	})

	t.Run("reject invalid workflow ID", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Done(ctx, "invalid", rpc.WorkflowState{})
		assert.Error(t, err)
	})
}

type eventSubscriberScheduler struct {
	scheduler.Scheduler
	subscribed bool
}

func (s eventSubscriberScheduler) HasEventSubscribers() bool {
	return s.subscribed
}

type workflowListStore struct {
	*store_mocks.MockStore
	workflow *model.Workflow
	calls    int
}

func (s *workflowListStore) WorkflowList(*model.Pipeline) ([]*model.Workflow, error) {
	s.calls++
	snapshot := *s.workflow
	snapshot.Children = nil
	return []*model.Workflow{&snapshot}, nil
}

type workflowTreeForge struct {
	forge.Forge
}

func (workflowTreeForge) NeedsStatusWorkflowTree() bool {
	return true
}

func TestRPCLifecycleEvents(t *testing.T) {
	for _, tc := range []struct {
		name       string
		subscribed bool
		legacy     bool
		addon      bool
	}{
		{name: "no subscribers"},
		{name: "active subscribers", subscribed: true},
		{name: "scheduler without subscriber check", legacy: true},
		{name: "no subscribers with a forge addon", addon: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CHEETAH_ASYNC_FORGE_STATUS", "false")
			mockStore := store_mocks.NewMockStore(t)
			mockScheduler := scheduler_mocks.NewMockScheduler(t)
			logStore := log_mocks.NewMockService(t)
			oldLogStore := server.Config.Services.LogStore
			server.Config.Services.LogStore = logStore
			t.Cleanup(func() { server.Config.Services.LogStore = oldLogStore })

			agent := defaultAgent()
			repo := defaultRepo()
			storedPipeline := defaultPipeline(model.StatusPending)
			workflow := defaultWorkflow(model.StatusPending)
			step := defaultStep(model.StatusPending)
			mockStore.EXPECT().WorkflowLoad(workflow.ID).Return(workflow, nil)
			mockStore.EXPECT().AgentFind(agent.ID).Return(agent, nil)
			mockStore.EXPECT().GetPipeline(storedPipeline.ID).RunAndReturn(func(int64) (*model.Pipeline, error) {
				snapshot := *storedPipeline
				return &snapshot, nil
			})
			mockStore.EXPECT().GetRepo(repo.ID).Return(repo, nil)
			mockStore.EXPECT().AgentUpdate(agent).Return(nil).Once()
			mockStore.EXPECT().WorkflowUpdate(mock.Anything).Run(func(updated *model.Workflow) {
				*workflow = *updated
			}).Return(nil).Twice()
			mockStore.EXPECT().StepByUUID(step.UUID).Return(step, nil)
			mockStore.EXPECT().StepUpdate(step).Return(nil).Twice()
			logStore.EXPECT().StepFinished(mock.Anything, step).Return(nil).Once()
			mockStore.EXPECT().StepListFromWorkflowFind(workflow).Return([]*model.Step{step}, nil).Once()
			mockScheduler.EXPECT().Done(mock.Anything, "30", model.StatusSuccess).Return(nil).Once()

			mockStore.EXPECT().UpdatePipeline(mock.Anything).Run(func(updated *model.Pipeline) {
				*storedPipeline = *updated
				storedPipeline.Workflows = nil
			}).Return(nil).Twice()

			hydrate := func(*model.Pipeline) ([]*model.Workflow, error) {
				snapshot, stepSnapshot := *workflow, *step
				snapshot.Children = []*model.Step{&stepSnapshot}
				return []*model.Workflow{&snapshot}, nil
			}
			if tc.subscribed || tc.legacy {
				mockStore.EXPECT().WorkflowGetTree(mock.Anything).RunAndReturn(hydrate).Times(4)
				for _, want := range []struct {
					pipeline, step model.StatusValue
				}{
					{model.StatusRunning, model.StatusPending},
					{model.StatusRunning, model.StatusRunning},
					{model.StatusRunning, model.StatusSuccess},
					{model.StatusSuccess, model.StatusSuccess},
				} {
					mockScheduler.EXPECT().PublishPipelineEvent(mock.Anything, repo, mock.MatchedBy(func(p *model.Pipeline) bool {
						return p.Status == want.pipeline && len(p.Workflows) == 1 &&
							len(p.Workflows[0].Children) == 1 && p.Workflows[0].Children[0].State == want.step
					})).Return(nil).Once()
				}
			}

			if tc.addon {
				user := &model.User{Expiry: time.Now().Add(time.Hour).Unix()}
				mockStore.EXPECT().GetUser(repo.UserID).Return(user, nil)
				mockStore.EXPECT().WorkflowGetTree(mock.Anything).RunAndReturn(hydrate).Once()
				mockForge := forge_mocks.NewMockForge(t)
				mockForge.EXPECT().Status(mock.Anything, user, repo, mock.Anything, mock.MatchedBy(func(w *model.Workflow) bool {
					return w.State == model.StatusRunning
				})).Return(nil).Once()
				mockForge.EXPECT().Status(mock.Anything, user, repo, mock.MatchedBy(func(p *model.Pipeline) bool {
					return p.Status == model.StatusSuccess && len(p.Workflows) == 1 &&
						len(p.Workflows[0].Children) == 1 && p.Workflows[0].Children[0].State == model.StatusSuccess
				}), mock.Anything).Return(nil).Once()
				manager := manager_mocks.NewMockManager(t)
				manager.EXPECT().ForgeFromRepo(repo).Return(workflowTreeForge{mockForge}, nil)
				oldManager := server.Config.Services.Manager
				server.Config.Services.Manager = manager
				t.Cleanup(func() { server.Config.Services.Manager = oldManager })
			} else {
				mockStore.EXPECT().GetUser(repo.UserID).Return(nil, errors.New("user not found"))
			}

			rpcInst := newTestRPC(t, mockStore, nil)
			listStore := &workflowListStore{MockStore: mockStore, workflow: workflow}
			rpcInst.store = listStore
			rpcInst.scheduler = mockScheduler
			if !tc.legacy {
				rpcInst.scheduler = eventSubscriberScheduler{mockScheduler, tc.subscribed}
			}
			ctx := context.WithValue(t.Context(), agentIDKey, agent.ID)
			require.NoError(t, rpcInst.Init(ctx, "30", rpc.WorkflowState{Started: 100}))
			require.NoError(t, rpcInst.Update(ctx, "30", rpc.StepState{StepUUID: step.UUID, Started: 110}))
			require.NoError(t, rpcInst.Update(ctx, "30", rpc.StepState{StepUUID: step.UUID, Exited: true, Finished: 190}))
			require.NoError(t, rpcInst.Done(ctx, "30", rpc.WorkflowState{Started: 100, Finished: 200}))
			assert.Equal(t, model.StatusSuccess, storedPipeline.Status)
			assert.EqualValues(t, 200, storedPipeline.Finished)
			if tc.subscribed || tc.legacy {
				assert.Zero(t, listStore.calls)
			} else {
				assert.Equal(t, 1, listStore.calls)
			}
		})
	}
}

func TestRPCLifecycleRejectsAgentThatDoesNotOwnWorkflow(t *testing.T) {
	for _, method := range []string{"Init", "Done", "Log"} {
		t.Run(method, func(t *testing.T) {
			mockStore := store_mocks.NewMockStore(t)
			workflow := defaultWorkflow(model.StatusRunning)
			workflow.AgentID = 2
			mockStore.On("GetPipeline", int64(20)).Return(defaultPipeline(model.StatusRunning), nil)
			mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)
			mockStore.On("AgentFind", int64(1)).Return(defaultAgent(), nil)

			rpcInst := newTestRPC(t, mockStore, nil)
			ctx := context.WithValue(t.Context(), agentIDKey, int64(1))
			state := rpc.WorkflowState{Started: 100, Finished: 200}
			var err error
			switch method {
			case "Init":
				mockStore.On("WorkflowLoad", workflow.ID).Return(workflow, nil).Once()
				err = rpcInst.Init(ctx, "30", state)
			case "Done":
				mockStore.On("WorkflowLoad", workflow.ID).Return(workflow, nil).Once()
				err = rpcInst.Done(ctx, "30", state)
			case "Log":
				step := defaultStep(model.StatusRunning)
				mockStore.On("StepByUUID", step.UUID).Return(step, nil)
				mockStore.On("WorkflowByStep", step).Return(workflow, nil).Once()
				err = rpcInst.Log(ctx, step.UUID, []*rpc.LogEntry{{StepUUID: step.UUID, Data: []byte("not owned")}})
			}
			require.ErrorIs(t, err, ErrAgentIllegalWorkflowAgentID)
		})
	}
}

func TestRPCLog(t *testing.T) {
	// helper: a pipeline whose Finished timestamp is far enough in the past
	// that it is outside the drain window, so log appending is rejected.
	stalePipeline := func(status model.StatusValue) *model.Pipeline {
		p := defaultPipeline(status)
		p.Finished = time.Now().Add(-(logStreamDelayAllowed + time.Minute)).Unix()
		return p
	}

	// helper: a pipeline that finished very recently (within drain window).
	recentPipeline := func(status model.StatusValue) *model.Pipeline {
		p := defaultPipeline(status)
		p.Finished = time.Now().Add(-30 * time.Second).Unix()
		return p
	}

	t.Run("happy path: step running, pipeline running", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		mockLogStore := log_mocks.NewMockService(t)
		origLogStore := server.Config.Services.LogStore
		server.Config.Services.LogStore = mockLogStore
		t.Cleanup(func() { server.Config.Services.LogStore = origLogStore })

		agent := defaultAgent()
		pipeline := defaultPipeline(model.StatusRunning)
		step := defaultStep(model.StatusRunning)

		mockStore.On("StepByUUID", "step-uuid-123").Return(step, nil)
		mockStore.On("WorkflowByStep", mock.Anything).Return(defaultWorkflow(model.StatusRunning), nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)
		mockStore.On("AgentUpdate", mock.Anything).Return(nil)
		mockLogStore.On("LogAppend", mock.Anything, mock.Anything, mock.Anything).Return(nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		entries := []*rpc.LogEntry{
			{StepUUID: "step-uuid-123", Line: 0, Data: []byte("hello")},
			{StepUUID: "step-uuid-123", Line: 1, Data: []byte("world")},
		}
		err := rpcInst.Log(ctx, "step-uuid-123", entries)
		assert.NoError(t, err)
	})

	t.Run("allow: step finished but pipeline still running (logs draining)", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		mockLogStore := log_mocks.NewMockService(t)
		origLogStore := server.Config.Services.LogStore
		server.Config.Services.LogStore = mockLogStore
		t.Cleanup(func() { server.Config.Services.LogStore = origLogStore })

		agent := defaultAgent()
		pipeline := defaultPipeline(model.StatusRunning) // pipeline still running
		step := defaultStep(model.StatusSuccess)         // but step already finished

		mockStore.On("StepByUUID", "step-uuid-123").Return(step, nil)
		mockStore.On("WorkflowByStep", mock.Anything).Return(defaultWorkflow(model.StatusRunning), nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)
		mockStore.On("AgentUpdate", mock.Anything).Return(nil)
		mockLogStore.On("LogAppend", mock.Anything, mock.Anything, mock.Anything).Return(nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Log(ctx, "step-uuid-123", []*rpc.LogEntry{
			{StepUUID: "step-uuid-123", Data: []byte("late log")},
		})
		assert.NoError(t, err)
	})

	t.Run("allow: step running even though pipeline finished stale (step takes priority)", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		mockLogStore := log_mocks.NewMockService(t)
		origLogStore := server.Config.Services.LogStore
		server.Config.Services.LogStore = mockLogStore
		t.Cleanup(func() { server.Config.Services.LogStore = origLogStore })

		agent := defaultAgent()
		pipeline := stalePipeline(model.StatusSuccess) // finished long ago
		step := defaultStep(model.StatusRunning)       // but step is still running

		mockStore.On("StepByUUID", "step-uuid-123").Return(step, nil)
		mockStore.On("WorkflowByStep", mock.Anything).Return(defaultWorkflow(model.StatusRunning), nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)
		mockStore.On("AgentUpdate", mock.Anything).Return(nil)
		mockLogStore.On("LogAppend", mock.Anything, mock.Anything, mock.Anything).Return(nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Log(ctx, "step-uuid-123", []*rpc.LogEntry{
			{StepUUID: "step-uuid-123", Data: []byte("running log")},
		})
		assert.NoError(t, err)
	})

	t.Run("allow: pipeline finished recently — within drain window", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		mockLogStore := log_mocks.NewMockService(t)
		origLogStore := server.Config.Services.LogStore
		server.Config.Services.LogStore = mockLogStore
		t.Cleanup(func() { server.Config.Services.LogStore = origLogStore })

		agent := defaultAgent()
		pipeline := recentPipeline(model.StatusSuccess) // finished 30s ago
		step := defaultStep(model.StatusSuccess)

		mockStore.On("StepByUUID", "step-uuid-123").Return(step, nil)
		mockStore.On("WorkflowByStep", mock.Anything).Return(defaultWorkflow(model.StatusRunning), nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)
		mockStore.On("AgentUpdate", mock.Anything).Return(nil)
		mockLogStore.On("LogAppend", mock.Anything, mock.Anything, mock.Anything).Return(nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Log(ctx, "step-uuid-123", []*rpc.LogEntry{
			{StepUUID: "step-uuid-123", Data: []byte("drain log")},
		})
		assert.NoError(t, err)
	})

	t.Run("reject: pipeline finished stale and step not running", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := defaultAgent()
		pipeline := stalePipeline(model.StatusSuccess)
		step := defaultStep(model.StatusSuccess)

		mockStore.On("StepByUUID", "step-uuid-123").Return(step, nil)
		mockStore.On("WorkflowByStep", mock.Anything).Return(defaultWorkflow(model.StatusRunning), nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Log(ctx, "step-uuid-123", []*rpc.LogEntry{
			{StepUUID: "step-uuid-123", Data: []byte("test")},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "can not alter logs")
		assert.ErrorIs(t, err, ErrAgentIllegalLogStreaming)
	})

	t.Run("reject: pipeline failed stale and step not running", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := defaultAgent()
		pipeline := stalePipeline(model.StatusFailure)
		step := defaultStep(model.StatusFailure)

		mockStore.On("StepByUUID", "step-uuid-123").Return(step, nil)
		mockStore.On("WorkflowByStep", mock.Anything).Return(defaultWorkflow(model.StatusRunning), nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Log(ctx, "step-uuid-123", []*rpc.LogEntry{
			{StepUUID: "step-uuid-123", Data: []byte("test")},
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrAgentIllegalLogStreaming)
	})

	t.Run("reject: step pending (not running), pipeline not running, outside drain window", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := defaultAgent()
		pipeline := stalePipeline(model.StatusKilled)
		step := defaultStep(model.StatusPending)

		mockStore.On("StepByUUID", "step-uuid-123").Return(step, nil)
		mockStore.On("WorkflowByStep", mock.Anything).Return(defaultWorkflow(model.StatusRunning), nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Log(ctx, "step-uuid-123", []*rpc.LogEntry{
			{StepUUID: "step-uuid-123", Data: []byte("test")},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "can not alter logs")
		assert.ErrorIs(t, err, ErrAgentIllegalLogStreaming)
	})

	t.Run("reject: step already succeeded, pipeline succeeded stale", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := defaultAgent()
		pipeline := stalePipeline(model.StatusSuccess)
		step := defaultStep(model.StatusSuccess)

		mockStore.On("StepByUUID", "step-uuid-123").Return(step, nil)
		mockStore.On("WorkflowByStep", mock.Anything).Return(defaultWorkflow(model.StatusRunning), nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Log(ctx, "step-uuid-123", []*rpc.LogEntry{
			{StepUUID: "step-uuid-123", Data: []byte("test")},
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrAgentIllegalLogStreaming)
	})

	t.Run("reject: step killed, pipeline killed stale", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := defaultAgent()
		pipeline := stalePipeline(model.StatusKilled)
		step := defaultStep(model.StatusKilled)

		mockStore.On("StepByUUID", "step-uuid-123").Return(step, nil)
		mockStore.On("WorkflowByStep", mock.Anything).Return(defaultWorkflow(model.StatusRunning), nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Log(ctx, "step-uuid-123", []*rpc.LogEntry{
			{StepUUID: "step-uuid-123", Data: []byte("test")},
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrAgentIllegalLogStreaming)
	})

	t.Run("reject mismatched step UUID in log entry", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		mockLogStore := log_mocks.NewMockService(t)
		origLogStore := server.Config.Services.LogStore
		server.Config.Services.LogStore = mockLogStore
		t.Cleanup(func() { server.Config.Services.LogStore = origLogStore })

		agent := defaultAgent()
		pipeline := defaultPipeline(model.StatusRunning)
		step := defaultStep(model.StatusRunning)

		mockStore.On("StepByUUID", "step-uuid-123").Return(step, nil)
		mockStore.On("WorkflowByStep", mock.Anything).Return(defaultWorkflow(model.StatusRunning), nil)
		mockStore.On("AgentFind", int64(1)).Return(agent, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)
		mockStore.On("AgentUpdate", mock.Anything).Return(nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		// Second entry has a rogue UUID — agent trying to inject into another step.
		entries := []*rpc.LogEntry{
			{StepUUID: "step-uuid-123", Line: 0, Data: []byte("ok")},
			{StepUUID: "DIFFERENT-UUID", Line: 1, Data: []byte("injected!")},
		}
		err := rpcInst.Log(ctx, "step-uuid-123", entries)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "expected step UUID")
	})

	t.Run("reject agent wrong org", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := orgAgent999()
		pipeline := defaultPipeline(model.StatusRunning)
		step := defaultStep(model.StatusRunning)

		mockStore.On("StepByUUID", "step-uuid-123").Return(step, nil)
		mockStore.On("WorkflowByStep", mock.Anything).Return(defaultWorkflow(model.StatusRunning), nil)
		mockStore.On("AgentFind", int64(2)).Return(agent, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(2))

		err := rpcInst.Log(ctx, "step-uuid-123", []*rpc.LogEntry{
			{StepUUID: "step-uuid-123", Data: []byte("test")},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not allowed to interact")
	})

	t.Run("reject nonexistent step UUID", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		mockStore.On("StepByUUID", "nonexistent").Return(nil, errors.New("not found"))

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Log(ctx, "nonexistent", []*rpc.LogEntry{
			{StepUUID: "nonexistent", Data: []byte("test")},
		})
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "could not find step")
	})
}

func TestRPCLogAppendError(t *testing.T) {
	errCantOpen := errors.New("unable to open database file")
	duplicate := fmt.Errorf("%w: %w", types.ErrInsertDuplicateDetected, errors.New("UNIQUE constraint failed"))

	tests := []struct {
		name      string
		appendErr error
		wantErr   error
	}{
		{name: "store error is returned", appendErr: errCantOpen, wantErr: errCantOpen},
		{name: "duplicate entries are ignored", appendErr: duplicate},
		{name: "joined duplicate chunks are ignored", appendErr: errors.Join(duplicate, duplicate)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockStore := store_mocks.NewMockStore(t)
			mockLogStore := log_mocks.NewMockService(t)
			origLogStore := server.Config.Services.LogStore
			server.Config.Services.LogStore = mockLogStore
			t.Cleanup(func() { server.Config.Services.LogStore = origLogStore })

			mockStore.On("StepByUUID", "step-uuid-123").Return(defaultStep(model.StatusRunning), nil)
			mockStore.On("WorkflowByStep", mock.Anything).Return(defaultWorkflow(model.StatusRunning), nil)
			mockStore.On("AgentFind", int64(1)).Return(defaultAgent(), nil)
			mockStore.On("GetPipeline", int64(20)).Return(defaultPipeline(model.StatusRunning), nil)
			mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)
			mockStore.On("AgentUpdate", mock.Anything).Return(nil)
			mockLogStore.On("LogAppend", mock.Anything, mock.Anything, mock.Anything).Return(tt.appendErr)

			rpcInst := newTestRPC(t, mockStore, nil)
			ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

			err := rpcInst.Log(ctx, "step-uuid-123", []*rpc.LogEntry{
				{StepUUID: "step-uuid-123", Line: 0, Data: []byte("hello")},
			})
			if tt.wantErr == nil {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, tt.wantErr)
			}
		})
	}
}

func TestRPCExtend(t *testing.T) {
	t.Run("reject agent wrong org via permission check", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := orgAgent999()
		workflow := defaultWorkflow(model.StatusRunning)
		pipeline := defaultPipeline(model.StatusRunning)

		mockStore.On("AgentFind", int64(2)).Return(agent, nil)
		mockStore.On("AgentUpdate", mock.Anything).Return(nil)
		// checkAgentPermissionByWorkflow with nil pipeline/repo -> loads from store
		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(2))

		err := rpcInst.Extend(ctx, "30")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not allowed to interact")
	})
}

func TestRPCWait(t *testing.T) {
	t.Run("reject agent wrong org", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		agent := orgAgent999()
		workflow := defaultWorkflow(model.StatusRunning)
		pipeline := defaultPipeline(model.StatusRunning)

		mockStore.On("AgentFind", int64(2)).Return(agent, nil)
		// checkAgentPermissionByWorkflow loads from store
		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("GetPipeline", int64(20)).Return(pipeline, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(2))

		_, err := rpcInst.Wait(ctx, "30")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not allowed to interact")
	})
}

func TestRPCUpdateStepTypeMetric(t *testing.T) {
	t.Run("failure counter uses type=commands for a commands step", func(t *testing.T) {
		// Each subtest gets its own unregistered metric instances so counters
		// do not bleed between subtests.
		origFailure := metric.FailurePipelineStepInfoCount
		origDuration := metric.StepDurationRecord
		t.Cleanup(func() {
			metric.FailurePipelineStepInfoCount = origFailure
			metric.StepDurationRecord = origDuration
		})
		metric.FailurePipelineStepInfoCount = prometheus.NewCounterVec(
			prometheus.CounterOpts{Namespace: "cheetah_test", Name: "step_failures_commands", Help: "test"},
			[]string{"workflow", "repo", "step", "type"},
		)
		metric.StepDurationRecord = prometheus.NewHistogramVec(
			prometheus.HistogramOpts{Namespace: "cheetah_test", Name: "step_duration_commands", Help: "test"},
			[]string{"workflow", "repo", "step", "type"},
		)

		mockStore := store_mocks.NewMockStore(t)
		mockLogStore := log_mocks.NewMockService(t)
		origLogStore := server.Config.Services.LogStore
		server.Config.Services.LogStore = mockLogStore
		t.Cleanup(func() { server.Config.Services.LogStore = origLogStore })

		workflow := defaultWorkflow(model.StatusRunning)
		step := &model.Step{
			ID:         50,
			UUID:       "step-uuid-commands",
			PipelineID: 20,
			Name:       "build",
			State:      model.StatusRunning,
			Started:    100,
			Type:       model.StepTypeCommands,
		}

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("GetPipeline", int64(20)).Return(defaultPipeline(model.StatusRunning), nil)
		mockStore.On("AgentFind", int64(1)).Return(defaultAgent(), nil)
		mockStore.On("StepByUUID", "step-uuid-commands").Return(step, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)
		mockStore.On("StepUpdate", mock.Anything).Return(nil)
		mockLogStore.On("StepFinished", mock.Anything, mock.Anything).Return(nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Update(ctx, "30", rpc.StepState{
			StepUUID: "step-uuid-commands",
			Exited:   true,
			Finished: 200,
			ExitCode: 1,
		})
		require.NoError(t, err)

		cStep, err := metric.FailurePipelineStepInfoCount.GetMetricWithLabelValues(workflow.Name, defaultRepo().FullName, step.Name, "commands")
		require.NoError(t, err)
		assert.Equal(t, float64(1), testutil.ToFloat64(cStep))

		cSvc, err := metric.FailurePipelineStepInfoCount.GetMetricWithLabelValues(workflow.Name, defaultRepo().FullName, step.Name, "service")
		require.NoError(t, err)
		assert.Zero(t, testutil.ToFloat64(cSvc))
	})

	t.Run("failure counter uses type=service for a service step", func(t *testing.T) {
		origFailure := metric.FailurePipelineStepInfoCount
		origDuration := metric.StepDurationRecord
		t.Cleanup(func() {
			metric.FailurePipelineStepInfoCount = origFailure
			metric.StepDurationRecord = origDuration
		})
		metric.FailurePipelineStepInfoCount = prometheus.NewCounterVec(
			prometheus.CounterOpts{Namespace: "cheetah_test", Name: "step_failures_service", Help: "test"},
			[]string{"workflow", "repo", "step", "type"},
		)
		metric.StepDurationRecord = prometheus.NewHistogramVec(
			prometheus.HistogramOpts{Namespace: "cheetah_test", Name: "step_duration_service", Help: "test"},
			[]string{"workflow", "repo", "step", "type"},
		)

		mockStore := store_mocks.NewMockStore(t)
		mockLogStore := log_mocks.NewMockService(t)
		origLogStore := server.Config.Services.LogStore
		server.Config.Services.LogStore = mockLogStore
		t.Cleanup(func() { server.Config.Services.LogStore = origLogStore })

		workflow := defaultWorkflow(model.StatusRunning)
		step := &model.Step{
			ID:         51,
			UUID:       "step-uuid-service",
			PipelineID: 20,
			Name:       "redis",
			State:      model.StatusRunning,
			Started:    100,
			Type:       model.StepTypeService,
		}

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("GetPipeline", int64(20)).Return(defaultPipeline(model.StatusRunning), nil)
		mockStore.On("AgentFind", int64(1)).Return(defaultAgent(), nil)
		mockStore.On("StepByUUID", "step-uuid-service").Return(step, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)
		mockStore.On("StepUpdate", mock.Anything).Return(nil)
		mockLogStore.On("StepFinished", mock.Anything, mock.Anything).Return(nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Update(ctx, "30", rpc.StepState{
			StepUUID: "step-uuid-service",
			Exited:   true,
			Finished: 200,
			ExitCode: 1,
		})
		require.NoError(t, err)

		cSvc, err := metric.FailurePipelineStepInfoCount.GetMetricWithLabelValues(workflow.Name, defaultRepo().FullName, step.Name, "service")
		require.NoError(t, err)
		assert.Equal(t, float64(1), testutil.ToFloat64(cSvc))

		cStep, err := metric.FailurePipelineStepInfoCount.GetMetricWithLabelValues(workflow.Name, defaultRepo().FullName, step.Name, "commands")
		require.NoError(t, err)
		assert.Zero(t, testutil.ToFloat64(cStep))
	})

	t.Run("failure counter is not incremented when step exits successfully", func(t *testing.T) {
		origFailure := metric.FailurePipelineStepInfoCount
		origDuration := metric.StepDurationRecord
		t.Cleanup(func() {
			metric.FailurePipelineStepInfoCount = origFailure
			metric.StepDurationRecord = origDuration
		})
		metric.FailurePipelineStepInfoCount = prometheus.NewCounterVec(
			prometheus.CounterOpts{Namespace: "cheetah_test", Name: "step_failures_success_exit", Help: "test"},
			[]string{"workflow", "repo", "step", "type"},
		)
		metric.StepDurationRecord = prometheus.NewHistogramVec(
			prometheus.HistogramOpts{Namespace: "cheetah_test", Name: "step_duration_success_exit", Help: "test"},
			[]string{"workflow", "repo", "step", "type"},
		)

		mockStore := store_mocks.NewMockStore(t)
		mockLogStore := log_mocks.NewMockService(t)
		origLogStore := server.Config.Services.LogStore
		server.Config.Services.LogStore = mockLogStore
		t.Cleanup(func() { server.Config.Services.LogStore = origLogStore })

		workflow := defaultWorkflow(model.StatusRunning)
		step := &model.Step{
			ID:         52,
			UUID:       "step-uuid-success",
			PipelineID: 20,
			Name:       "test",
			State:      model.StatusRunning,
			Started:    100,
			Type:       model.StepTypeCommands,
		}

		mockStore.On("WorkflowLoad", int64(30)).Return(workflow, nil)
		mockStore.On("GetPipeline", int64(20)).Return(defaultPipeline(model.StatusRunning), nil)
		mockStore.On("AgentFind", int64(1)).Return(defaultAgent(), nil)
		mockStore.On("StepByUUID", "step-uuid-success").Return(step, nil)
		mockStore.On("GetRepo", int64(10)).Return(defaultRepo(), nil)
		mockStore.On("StepUpdate", mock.Anything).Return(nil)
		mockLogStore.On("StepFinished", mock.Anything, mock.Anything).Return(nil)

		rpcInst := newTestRPC(t, mockStore, nil)
		ctx := context.WithValue(t.Context(), agentIDKey, int64(1))

		err := rpcInst.Update(ctx, "30", rpc.StepState{
			StepUUID: "step-uuid-success",
			Exited:   true,
			Finished: 200,
			ExitCode: 0,
		})
		require.NoError(t, err)

		c, err := metric.FailurePipelineStepInfoCount.GetMetricWithLabelValues(workflow.Name, defaultRepo().FullName, step.Name, "step")
		require.NoError(t, err)
		assert.Zero(t, testutil.ToFloat64(c))
	})
}
