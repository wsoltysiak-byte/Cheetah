// Copyright 2026 Cheetah Authors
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
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/frontend/metadata"
	"github.com/wsoltysiak-byte/cheetah/v3/server"
	forge_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/forge/mocks"
	forge_types "github.com/wsoltysiak-byte/cheetah/v3/server/forge/types"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	scheduler_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/scheduler/mocks"
	config_service_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/services/config/mocks"
	manager_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/services/mocks"
	registry_service_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/services/registry/mocks"
	secret_service_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/services/secret/mocks"
	store_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/store/mocks"
)

// callLog records the order of calls made from several goroutines.
type callLog struct {
	mu    sync.Mutex
	calls []string
}

func (l *callLog) add(call string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, call)
}

func (l *callLog) get() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.calls...)
}

const (
	createTestPipelineID = 7
	createTestYAML       = "when:\n  - event: push\n\nsteps:\n  - name: test\n    image: alpine\n    commands:\n      - echo hi\n"
)

// setupCreate mocks the fallback persistence path for a one-workflow pipeline.
func setupCreate(t *testing.T, repo *model.Repo, calls *callLog, onEnqueue func(*forge_mocks.MockForge, *model.Pipeline, []*model.Task)) *store_mocks.MockStore {
	t.Helper()
	files := []*forge_types.FileMeta{{Name: ".cheetah.yaml", Data: []byte(createTestYAML)}}
	s := setupCreateMocks(t, repo, files, calls, onEnqueue)
	s.On("ConfigPersist", mock.Anything).Return(&model.Config{ID: 1, RepoID: repo.ID}, nil)
	s.On("PipelineConfigCreate", mock.Anything).Return(nil)
	s.EXPECT().WorkflowsCreate(mock.Anything).RunAndReturn(func(workflows []*model.Workflow) error {
		for i, w := range workflows {
			w.ID = int64(100 + i)
		}
		return nil
	})
	s.On("UpdatePipeline", mock.Anything).Return(nil).Maybe()
	return s
}

// setupCreateMocks supplies the shared dependencies and records notifications.
// Each test sets the persistence expectations for the path it exercises.
func setupCreateMocks(t *testing.T, repo *model.Repo, files []*forge_types.FileMeta, calls *callLog, onEnqueue func(*forge_mocks.MockForge, *model.Pipeline, []*model.Task)) *store_mocks.MockStore {
	t.Helper()
	s := store_mocks.NewMockStore(t)
	s.On("GetUser", repo.UserID).Return(&model.User{ID: repo.UserID, Login: "octocat"}, nil)
	s.EXPECT().CreatePipeline(mock.Anything).RunAndReturn(func(pipeline *model.Pipeline, _ ...*model.Step) error {
		pipeline.ID = createTestPipelineID
		return nil
	}).Once()
	s.On("GetPipelineLastBefore", mock.Anything, mock.Anything, mock.Anything).Return(&model.Pipeline{}, nil)
	s.On("OrgGet", mock.Anything).Return(&model.Org{ID: 1}, nil).Maybe()

	f := forge_mocks.NewMockForge(t)
	f.On("Config").Return(metadata.Forge{Type: "github", URL: "https://github.com", Host: "github.com"})
	f.On("Netrc", mock.Anything, mock.Anything).Return(&model.Netrc{}, nil)
	f.EXPECT().Status(mock.Anything, mock.Anything, repo, mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, _ *model.User, _ *model.Repo, _ *model.Pipeline, workflow *model.Workflow) error {
		calls.add("status:" + string(workflow.State))
		return nil
	}).Maybe()

	manager := manager_mocks.NewMockManager(t)
	manager.On("ForgeFromRepo", mock.Anything).Return(f, nil)
	configService := config_service_mocks.NewMockService(t)
	configService.On("Fetch", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Return(files, nil)
	manager.On("ConfigServiceFromRepo", mock.Anything).Return(configService)
	secretService := secret_service_mocks.NewMockService(t)
	secretService.On("SecretListPipeline", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return([]*model.Secret{}, nil)
	manager.On("SecretServiceFromRepo", mock.Anything).Return(secretService, nil)
	registryService := registry_service_mocks.NewMockService(t)
	registryService.On("RegistryListPipeline", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return([]*model.Registry{}, nil)
	manager.On("RegistryServiceFromRepo", mock.Anything).Return(registryService, nil)
	manager.On("EnvironmentService").Return(nil, nil)

	scheduler := scheduler_mocks.NewMockScheduler(t)
	scheduler.EXPECT().PublishPipelineEvent(mock.Anything, repo, mock.Anything).RunAndReturn(func(_ context.Context, _ *model.Repo, p *model.Pipeline) error {
		calls.add("publish:" + string(p.Status))
		return nil
	}).Maybe()
	scheduler.EXPECT().StartPipeline(mock.Anything, repo, mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, _ *model.Repo, p *model.Pipeline, tasks []*model.Task) error {
		calls.add("enqueue")
		if onEnqueue != nil {
			onEnqueue(f, p, tasks)
		}
		return nil
	}).Maybe()

	previousManager, previousScheduler := server.Config.Services.Manager, server.Config.Services.Scheduler
	server.Config.Services.Manager, server.Config.Services.Scheduler = manager, scheduler
	t.Cleanup(func() {
		server.Config.Services.Manager, server.Config.Services.Scheduler = previousManager, previousScheduler
	})
	t.Cleanup(asyncStatuses.Wait)
	return s
}

// On the push path the forge gets one status per workflow, and only after the
// tasks are queued; UI subscribers still hear about every state change first.
func TestCreateSendsForgeStatusOnceAfterEnqueue(t *testing.T) {
	for _, async := range []string{"true", "false"} {
		t.Run("async="+async, func(t *testing.T) {
			t.Setenv(asyncForgeStatusEnv, async)
			repo := &model.Repo{ID: 1, UserID: 1, OrgID: 1, FullName: "octocat/hello-world", Config: ".cheetah.yaml"}
			calls := &callLog{}
			s := setupCreate(t, repo, calls, nil)

			created, err := Create(t.Context(), s, repo, &model.Pipeline{Event: model.EventPush, Ref: "refs/heads/main"})
			require.NoError(t, err)
			assert.Equal(t, model.StatusPending, created.Status)

			asyncStatuses.Wait()
			assert.Equal(t, []string{"publish:created", "publish:pending", "enqueue", "status:pending"}, calls.get())
		})
	}
}

func TestCreateDoesNotReportPendingAfterAnAgentFinishesDuringEnqueue(t *testing.T) {
	t.Setenv(asyncForgeStatusEnv, "true")
	repo := &model.Repo{ID: 1, UserID: 1, OrgID: 1, FullName: "octocat/hello-world", Config: ".cheetah.yaml"}
	calls := &callLog{}
	s := setupCreate(t, repo, calls, func(f *forge_mocks.MockForge, p *model.Pipeline, _ []*model.Task) {
		finished, workflow := *p, *p.Workflows[0]
		finished.Status, workflow.State = model.StatusSuccess, model.StatusSuccess
		ReportWorkflowStatus(t.Context(), f, &finished, repo, &model.User{ID: repo.UserID}, &workflow, false)
	})

	_, err := Create(t.Context(), s, repo, &model.Pipeline{Event: model.EventPush, Ref: "refs/heads/main"})
	require.NoError(t, err)
	asyncStatuses.Wait()
	assert.Equal(t, []string{"publish:created", "publish:pending", "enqueue", "status:success"}, calls.get())
}

// A pipeline waiting for approval is never queued, but the forge must still
// show it is blocked.
func TestCreateBlockedPipelineSendsForgeStatus(t *testing.T) {
	t.Setenv(asyncForgeStatusEnv, "true")
	repo := &model.Repo{
		ID: 1, UserID: 1, OrgID: 1, FullName: "octocat/hello-world", Config: ".cheetah.yaml",
		RequireApproval: model.RequireApprovalAllEvents,
	}
	calls := &callLog{}
	s := setupCreate(t, repo, calls, nil)

	created, err := Create(t.Context(), s, repo, &model.Pipeline{Event: model.EventPush, Ref: "refs/heads/main"})
	require.NoError(t, err)
	assert.Equal(t, model.StatusBlocked, created.Status)

	asyncStatuses.Wait()
	assert.Equal(t, []string{"publish:blocked", "status:blocked"}, calls.get())
}

// gatedForge records every status it gets. The calls listed in gates block
// (by call number, from 0) until their channel is closed.
func gatedForge(t *testing.T, calls *callLog, entered chan<- struct{}, gates map[int]chan struct{}) *forge_mocks.MockForge {
	t.Helper()
	var mu sync.Mutex
	n := 0
	f := forge_mocks.NewMockForge(t)
	f.EXPECT().Status(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, _ *model.User, _ *model.Repo, _ *model.Pipeline, workflow *model.Workflow) error {
		mu.Lock()
		call := n
		n++
		mu.Unlock()
		calls.add(string(workflow.State))
		if gate, ok := gates[call]; ok {
			entered <- struct{}{}
			<-gate
		}
		return nil
	})
	return f
}

func reservedGeneration(workflowID int64) uint64 {
	statuses.mu.Lock()
	defer statuses.mu.Unlock()
	if order := statuses.workflows[workflowID]; order != nil {
		return order.latest
	}
	return 0
}

// A slow background "pending" already sent to the forge finishes before the
// final status is sent, so the final status is the one that stays.
func TestSlowPendingStatusCannotOverwriteFinalStatus(t *testing.T) {
	t.Setenv(asyncForgeStatusEnv, "true")
	const workflowID = 9001
	repo, user := &model.Repo{ID: 1}, &model.User{ID: 1}
	calls := &callLog{}
	entered, release := make(chan struct{}), make(chan struct{})
	f := gatedForge(t, calls, entered, map[int]chan struct{}{0: release})

	pending := &model.Pipeline{ID: 1, Status: model.StatusPending, Workflows: []*model.Workflow{{ID: workflowID, State: model.StatusPending}}}
	preparePipelineStatus(t.Context(), f, pending, repo, user)(true)
	<-entered

	done := make(chan struct{})
	go func() {
		defer close(done)
		ReportWorkflowStatus(t.Context(), f, &model.Pipeline{ID: 1}, repo, user, &model.Workflow{ID: workflowID, State: model.StatusSuccess}, false)
	}()
	require.Eventually(t, func() bool { return reservedGeneration(workflowID) == 2 }, time.Second, time.Millisecond)
	assert.Equal(t, []string{"pending"}, calls.get(), "final status must wait for the call in flight")

	close(release)
	<-done
	asyncStatuses.Wait()
	assert.Equal(t, []string{"pending", "success"}, calls.get())
	assert.Zero(t, reservedGeneration(workflowID), "finished workflows must not stay in the sequencer")
}

// A background "pending" that has not reached the forge when a final status is
// reported is dropped instead of being sent after it.
func TestSupersededPendingStatusIsDropped(t *testing.T) {
	t.Setenv(asyncForgeStatusEnv, "true")
	const workflowID = 9002
	repo, user := &model.Repo{ID: 1}, &model.User{ID: 1}
	calls := &callLog{}
	entered, release := make(chan struct{}), make(chan struct{})
	f := gatedForge(t, calls, entered, map[int]chan struct{}{0: release})

	// an earlier call holds the workflow's turn
	blocked := make(chan struct{})
	go func() {
		defer close(blocked)
		ReportWorkflowStatus(t.Context(), f, &model.Pipeline{ID: 1}, repo, user, &model.Workflow{ID: workflowID, State: model.StatusBlocked}, false)
	}()
	<-entered

	ReportWorkflowStatus(t.Context(), f, &model.Pipeline{ID: 1}, repo, user, &model.Workflow{ID: workflowID, State: model.StatusPending}, true)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ReportWorkflowStatus(t.Context(), f, &model.Pipeline{ID: 1}, repo, user, &model.Workflow{ID: workflowID, State: model.StatusKilled}, false)
	}()
	require.Eventually(t, func() bool { return reservedGeneration(workflowID) == 3 }, time.Second, time.Millisecond)

	close(release)
	<-blocked
	<-done
	asyncStatuses.Wait()
	assert.Equal(t, []string{"blocked", "killed"}, calls.get())
}
