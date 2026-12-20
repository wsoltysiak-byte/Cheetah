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

package rpc

import (
	"context"
	"errors"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/wsoltysiak-byte/cheetah/v3/rpc/proto"
	"github.com/wsoltysiak-byte/cheetah/v3/server"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	log_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/services/log/mocks"
	store_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/store/mocks"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store/types"
	"github.com/wsoltysiak-byte/cheetah/v3/version"
)

// newTestServer builds a CheetahServer whose peer talks to the given mocked
// store. A fresh prometheus registry avoids duplicate-collector panics when
// several servers are constructed in one test binary.
func newTestServer(t *testing.T, store *store_mocks.MockStore) *CheetahServer {
	t.Helper()
	server, ok := NewCheetahServer(nil, nil, store, prometheus.NewRegistry()).(*CheetahServer)
	require.True(t, ok)
	return server
}

func ctxWithAgentID(id int64) context.Context {
	return context.WithValue(context.Background(), agentIDKey, id)
}

func TestNewCheetahServer(t *testing.T) {
	t.Parallel()

	srv := NewCheetahServer(nil, nil, store_mocks.NewMockStore(t), prometheus.NewRegistry())
	assert.NotNil(t, srv)
	assert.IsType(t, &CheetahServer{}, srv)
}

func TestServerVersion(t *testing.T) {
	t.Parallel()

	srv := newTestServer(t, store_mocks.NewMockStore(t))
	res, err := srv.Version(t.Context(), new(proto.Empty))

	require.NoError(t, err)
	assert.Equal(t, proto.Version, res.GetGrpcVersion())
	assert.Equal(t, version.String(), res.GetServerVersion())
}

func TestServerReportHealth(t *testing.T) {
	t.Parallel()

	t.Run("alive system agent updates last contact", func(t *testing.T) {
		t.Parallel()
		store := store_mocks.NewMockStore(t)
		agent := &model.Agent{ID: 7, OwnerID: model.IDNotSet, OrgID: model.IDNotSet}
		store.On("AgentFind", int64(7)).Return(agent, nil)
		store.On("AgentUpdate", mock.MatchedBy(func(a *model.Agent) bool {
			return a.ID == 7 && a.LastContact > 0
		})).Return(nil)

		srv := newTestServer(t, store)
		_, err := srv.ReportHealth(ctxWithAgentID(7), &proto.ReportHealthRequest{Status: "I am alive!"})
		require.NoError(t, err)
	})

	t.Run("unexpected status is rejected", func(t *testing.T) {
		t.Parallel()
		store := store_mocks.NewMockStore(t)
		agent := &model.Agent{ID: 7, OwnerID: model.IDNotSet, OrgID: model.IDNotSet}
		store.On("AgentFind", int64(7)).Return(agent, nil)

		srv := newTestServer(t, store)
		_, err := srv.ReportHealth(ctxWithAgentID(7), &proto.ReportHealthRequest{Status: "nope"})
		assert.Error(t, err)
	})

	t.Run("missing agent id in context errors", func(t *testing.T) {
		t.Parallel()
		srv := newTestServer(t, store_mocks.NewMockStore(t))
		_, err := srv.ReportHealth(t.Context(), &proto.ReportHealthRequest{Status: "I am alive!"})
		assert.Error(t, err)
	})
}

func TestServerUnregisterAgent(t *testing.T) {
	t.Parallel()

	t.Run("system agent is deleted", func(t *testing.T) {
		t.Parallel()
		store := store_mocks.NewMockStore(t)
		agent := &model.Agent{ID: 9, OwnerID: model.IDNotSet, OrgID: model.IDNotSet}
		store.On("AgentFind", int64(9)).Return(agent, nil)
		store.On("AgentDelete", agent).Return(nil)

		srv := newTestServer(t, store)
		_, err := srv.UnregisterAgent(ctxWithAgentID(9), new(proto.Empty))
		require.NoError(t, err)
	})

	t.Run("non-system agent is kept", func(t *testing.T) {
		t.Parallel()
		store := store_mocks.NewMockStore(t)
		// OwnerID set -> individual agent token -> must not be deleted
		agent := &model.Agent{ID: 9, OwnerID: 42, OrgID: model.IDNotSet}
		store.On("AgentFind", int64(9)).Return(agent, nil)

		srv := newTestServer(t, store)
		_, err := srv.UnregisterAgent(ctxWithAgentID(9), new(proto.Empty))
		require.NoError(t, err)
		store.AssertNotCalled(t, "AgentDelete", mock.Anything)
	})

	t.Run("propagates delete error", func(t *testing.T) {
		t.Parallel()
		delErr := errors.New("delete failed")
		store := store_mocks.NewMockStore(t)
		agent := &model.Agent{ID: 9, OwnerID: model.IDNotSet, OrgID: model.IDNotSet}
		store.On("AgentFind", int64(9)).Return(agent, nil)
		store.On("AgentDelete", agent).Return(delErr)

		srv := newTestServer(t, store)
		_, err := srv.UnregisterAgent(ctxWithAgentID(9), new(proto.Empty))
		assert.ErrorIs(t, err, delErr)
	})

	t.Run("deleted agent returns the lookup error", func(t *testing.T) {
		t.Parallel()
		store := store_mocks.NewMockStore(t)
		store.On("AgentFind", int64(9)).Return(nil, types.ErrRecordNotExist)

		srv := newTestServer(t, store)
		_, err := srv.UnregisterAgent(ctxWithAgentID(9), new(proto.Empty))
		assert.ErrorIs(t, err, types.ErrRecordNotExist)
	})
}

func TestServerLogGroupsInterleavedSteps(t *testing.T) {
	store := store_mocks.NewMockStore(t)
	logStore := log_mocks.NewMockService(t)
	original := server.Config.Services.LogStore
	server.Config.Services.LogStore = logStore
	t.Cleanup(func() { server.Config.Services.LogStore = original })

	stepA := defaultStep(model.StatusRunning)
	stepB := defaultStep(model.StatusRunning)
	stepA.UUID = "a"
	stepB.UUID = "b"
	stepB.ID++
	store.On("StepByUUID", stepA.UUID).Return(stepA, nil).Once()
	store.On("StepByUUID", stepB.UUID).Return(stepB, nil).Once()
	store.On("AgentFind", int64(1)).Return(defaultAgent(), nil)
	store.On("AgentUpdate", mock.Anything).Return(nil)
	store.On("GetPipeline", stepA.PipelineID).Return(defaultPipeline(model.StatusRunning), nil)
	store.On("WorkflowByStep", mock.Anything).Return(defaultWorkflow(model.StatusRunning), nil)
	store.On("GetRepo", int64(10)).Return(defaultRepo(), nil)
	logStore.On("LogAppend", mock.Anything, stepA, []*model.LogEntry{
		{StepID: stepA.ID, Line: 0, Data: []byte("a first")},
		{StepID: stepA.ID, Line: 1, Data: []byte("a second")},
	}).Return(nil).Once()
	logStore.On("LogAppend", mock.Anything, stepB, []*model.LogEntry{
		{StepID: stepB.ID, Line: 0, Data: []byte("b first")},
		{StepID: stepB.ID, Line: 1, Data: []byte("b second")},
	}).Return(nil).Once()

	srv := &CheetahServer{peer: newTestRPC(t, store, nil)}
	_, err := srv.Log(ctxWithAgentID(1), &proto.LogRequest{LogEntries: []*proto.LogEntry{
		{StepUuid: stepA.UUID, Line: 0, Data: []byte("a first")},
		{StepUuid: stepB.UUID, Line: 0, Data: []byte("b first")},
		{StepUuid: stepA.UUID, Line: 1, Data: []byte("a second")},
		{StepUuid: stepB.UUID, Line: 1, Data: []byte("b second")},
	}})
	require.NoError(t, err)
}

// A request can carry log entries of several steps. An error while storing the
// entries of an earlier step must be reported, not only the last one.
func TestServerLogReportsEveryStepError(t *testing.T) {
	t.Parallel()

	errA := errors.New("step a failed")
	errB := errors.New("step b failed")
	store := store_mocks.NewMockStore(t)
	store.On("StepByUUID", "a").Return(nil, errA)
	store.On("StepByUUID", "b").Return(nil, errB)
	srv := newTestServer(t, store)

	_, err := srv.Log(ctxWithAgentID(1), &proto.LogRequest{LogEntries: []*proto.LogEntry{
		{StepUuid: "a", Line: 0},
		{StepUuid: "b", Line: 0},
	}})
	assert.ErrorIs(t, err, errA)
	assert.ErrorIs(t, err, errB)
}
