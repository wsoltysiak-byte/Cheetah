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
	"encoding/json"
	"errors"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	pipeline_errors "github.com/wsoltysiak-byte/cheetah/v3/pipeline/errors"
	"github.com/wsoltysiak-byte/cheetah/v3/rpc"
	forge_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/forge/mocks"
	forge_types "github.com/wsoltysiak-byte/cheetah/v3/server/forge/types"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store"
	store_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/store/mocks"
)

type pipelineCreationMock struct {
	*store_mocks.MockStore
	save func(*model.Pipeline, []*model.Config, []*model.Workflow) error
}

func (s *pipelineCreationMock) SavePipelineCreation(p *model.Pipeline, configs []*model.Config, workflows []*model.Workflow) error {
	return s.save(p, configs, workflows)
}

// TestConfigPersistedBeforeParsing verifies that pipeline configs are persisted
// to the store BEFORE createPipelineItems is called. This ensures that retries
// of failed pipelines can still access the config (fixes #2982).
func TestConfigPersistedBeforeParsing(t *testing.T) {
	t.Parallel()

	mockStore := store_mocks.NewMockStore(t)

	pipeline := &model.Pipeline{ID: 1, RepoID: 10}
	forgeYamls := []*forge_types.FileMeta{
		{Name: ".cheetah.yaml", Data: []byte("steps:\n  test:\n    image: alpine")},
	}

	persistedConfig := &model.Config{ID: 1, RepoID: 10, Name: "cheetah"}
	mockStore.On("ConfigPersist", &model.Config{
		RepoID: int64(10),
		Name:   "cheetah",
		Data:   forgeYamls[0].Data,
	}).Return(persistedConfig, nil)

	mockStore.On("PipelineConfigCreate", &model.PipelineConfig{
		ConfigID:   int64(1),
		PipelineID: int64(1),
	}).Return(nil)

	var configs []*model.Config
	for _, forgeYamlConfig := range forgeYamls {
		config, err := findOrPersistPipelineConfig(mockStore, pipeline, forgeYamlConfig)
		assert.NoError(t, err)
		configs = append(configs, config)
	}
	err := linkPipelineConfigs(mockStore, configs, pipeline.ID)
	assert.NoError(t, err)

	mockStore.AssertExpectations(t)
}

func TestCreatePersistencePaths(t *testing.T) {
	for _, mode := range []string{"fallback", "batch"} {
		for _, status := range []model.StatusValue{model.StatusPending, model.StatusBlocked} {
			t.Run(mode+"/"+string(status), func(t *testing.T) {
				t.Setenv(asyncForgeStatusEnv, "false")
				repo := &model.Repo{ID: 1, UserID: 1, OrgID: 1, FullName: "octocat/hello-world", Config: ".cheetah"}
				if status == model.StatusBlocked {
					repo.RequireApproval = model.RequireApprovalAllEvents
				}
				files := []*forge_types.FileMeta{
					{Name: ".cheetah/lint.yaml", Data: []byte(createTestYAML)},
					{Name: ".cheetah/test.yaml", Data: []byte(createTestYAML + "\ndepends_on:\n  - lint\n")},
				}
				workflowIDs := map[string]int64{"lint": 101, "test": 205}
				calls := &callLog{}
				s := setupCreateMocks(t, repo, files, calls, func(_ *forge_mocks.MockForge, p *model.Pipeline, tasks []*model.Task) {
					assert.Equal(t, model.StatusPending, p.Status)
					require.Len(t, tasks, len(workflowIDs))
					var names []string
					for _, task := range tasks {
						names = append(names, task.Name)
						id := strconv.FormatInt(workflowIDs[task.Name], 10)
						assert.Equal(t, id, task.ID)
						assert.EqualValues(t, createTestPipelineID, task.PipelineID)
						var payload rpc.Workflow
						require.NoError(t, json.Unmarshal(task.Data, &payload))
						assert.Equal(t, id, payload.ID)
						if task.Name == "test" {
							assert.Equal(t, []string{"101"}, task.Dependencies)
						}
					}
					assert.ElementsMatch(t, []string{"lint", "test"}, names)
				})

				var configs []*model.Config
				for i, name := range []string{"lint", "test"} {
					config := model.Config{RepoID: repo.ID, Name: name, Data: files[i].Data}
					persisted := config
					persisted.ID = int64(21 + i)
					s.On("ConfigPersist", &config).Return(&persisted, nil).Once()
					configs = append(configs, &persisted)
				}
				assignIDs := func(workflows []*model.Workflow) {
					require.Len(t, workflows, len(workflowIDs))
					for _, workflow := range workflows {
						assert.EqualValues(t, createTestPipelineID, workflow.PipelineID)
						assert.Equal(t, status, workflow.State)
						workflow.ID = workflowIDs[workflow.Name]
						require.NotZero(t, workflow.ID)
						require.NotEmpty(t, workflow.Children)
						for i, step := range workflow.Children {
							assert.Equal(t, status, step.State)
							step.ID = workflow.ID*100 + int64(i)
						}
					}
				}

				var creationStore store.Store = s
				var wantCalls []string
				if mode == "batch" {
					creationStore = &pipelineCreationMock{MockStore: s, save: func(p *model.Pipeline, savedConfigs []*model.Config, workflows []*model.Workflow) error {
						calls.add("batch")
						assert.EqualValues(t, createTestPipelineID, p.ID)
						assert.Equal(t, status, p.Status)
						assert.ElementsMatch(t, configs, savedConfigs)
						assignIDs(workflows)
						return nil
					}}
					wantCalls = []string{"batch"}
				} else {
					for _, config := range configs {
						s.On("PipelineConfigCreate", &model.PipelineConfig{ConfigID: config.ID, PipelineID: createTestPipelineID}).Return(nil).Once()
					}
					s.EXPECT().WorkflowsCreate(mock.Anything).RunAndReturn(func(workflows []*model.Workflow) error {
						calls.add("save workflows")
						assignIDs(workflows)
						return nil
					}).Once()
					wantCalls = []string{"save workflows"}
					if status == model.StatusPending {
						s.On("UpdatePipeline", mock.MatchedBy(func(p *model.Pipeline) bool {
							return p.ID == createTestPipelineID && p.Status == model.StatusPending
						})).Run(func(mock.Arguments) { calls.add("update pending") }).Return(nil).Once()
					}
				}

				created, err := Create(t.Context(), creationStore, repo, &model.Pipeline{Event: model.EventPush, Ref: "refs/heads/main"})
				require.NoError(t, err)
				require.NotNil(t, created)
				assert.Equal(t, status, created.Status)
				require.Len(t, created.Workflows, len(workflowIDs))
				var names []string
				for _, workflow := range created.Workflows {
					names = append(names, workflow.Name)
					id := workflowIDs[workflow.Name]
					assert.Equal(t, id, workflow.ID)
					require.NotEmpty(t, workflow.Children)
					for i, step := range workflow.Children {
						assert.Equal(t, id*100+int64(i), step.ID)
					}
				}
				assert.ElementsMatch(t, []string{"lint", "test"}, names)
				if status == model.StatusPending {
					wantCalls = append(wantCalls, "publish:created")
					if mode == "fallback" {
						wantCalls = append(wantCalls, "update pending")
					}
					wantCalls = append(wantCalls, "publish:pending", "enqueue", "status:pending", "status:pending")
				} else {
					wantCalls = append(wantCalls, "publish:blocked", "status:blocked", "status:blocked")
				}
				assert.Equal(t, wantCalls, calls.get())
			})
		}
	}
}

// A save failure must not report a pipeline as ready or make it available to agents.
func TestCreateWorkflowSaveErrorReturnsError(t *testing.T) {
	for _, mode := range []string{"fallback", "batch"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv(asyncForgeStatusEnv, "false")
			repo := &model.Repo{ID: 1, UserID: 1, FullName: "octocat/hello-world", Config: ".cheetah.yaml"}
			files := []*forge_types.FileMeta{{Name: repo.Config, Data: []byte(createTestYAML)}}
			calls := &callLog{}
			s := setupCreateMocks(t, repo, files, calls, nil)
			s.On("ConfigPersist", mock.Anything).Return(&model.Config{ID: 1, RepoID: repo.ID}, nil).Once()
			saveErr := errors.New("database is locked")
			var creationStore store.Store = s
			if mode == "batch" {
				creationStore = &pipelineCreationMock{MockStore: s, save: func(*model.Pipeline, []*model.Config, []*model.Workflow) error {
					return saveErr
				}}
			} else {
				s.On("PipelineConfigCreate", mock.Anything).Return(nil).Once()
				s.On("WorkflowsCreate", mock.Anything).Return(saveErr).Once()
			}

			created, err := Create(t.Context(), creationStore, repo, &model.Pipeline{Event: model.EventPush, Ref: "refs/heads/main"})
			assert.Nil(t, created)
			assert.ErrorIs(t, err, saveErr)
			assert.Empty(t, calls.get())
		})
	}
}

// Create must return ErrFiltered unwrapped so callers can use errors.Is.
func TestCreateSkipCommitMessageReturnsErrFiltered(t *testing.T) {
	t.Parallel()

	mockStore := store_mocks.NewMockStore(t)
	repo := &model.Repo{ID: 10, UserID: 1, FullName: "octocat/hello-world"}
	mockStore.On("GetUser", int64(1)).Return(&model.User{ID: 1, Login: "octocat"}, nil)

	// Filtered before the pipeline is persisted, so the store is untouched.
	created, err := Create(t.Context(), mockStore, repo, &model.Pipeline{
		Event:   model.EventPush,
		Message: "chore: tidy up [skip ci]",
	})

	assert.Nil(t, created)
	assert.ErrorIs(t, err, ErrFiltered)
}

func TestCreateLinksConfigsWhenNoWorkflows(t *testing.T) {
	for _, mode := range []string{"fallback", "batch"} {
		for _, result := range []string{"invalid", "filtered"} {
			t.Run(mode+"/"+result, func(t *testing.T) {
				t.Setenv(asyncForgeStatusEnv, "false")
				repo := &model.Repo{ID: 1, UserID: 1, FullName: "octocat/hello-world", Config: ".cheetah.yaml"}
				yaml := "steps:\n  - name: test\n    image: [alpine, scratch]\n"
				if result == "filtered" {
					// A push webhook against a tag-only workflow leaves nothing to run.
					yaml = "when:\n  - event: tag\n\nsteps:\n  - name: test\n    image: alpine\n"
				}
				files := []*forge_types.FileMeta{{Name: repo.Config, Data: []byte(yaml)}}
				calls := &callLog{}
				s := setupCreateMocks(t, repo, files, calls, nil)
				persist := s.On("ConfigPersist", &model.Config{RepoID: repo.ID, Name: "cheetah", Data: files[0].Data}).
					Return(&model.Config{ID: 9, RepoID: repo.ID}, nil).Once()
				link := s.On("PipelineConfigCreate", &model.PipelineConfig{ConfigID: 9, PipelineID: createTestPipelineID}).
					Run(func(mock.Arguments) { calls.add("link") }).Return(nil).Once()
				mock.InOrder(persist, link)

				var creationStore store.Store = s
				if mode == "batch" {
					creationStore = &pipelineCreationMock{MockStore: s, save: func(*model.Pipeline, []*model.Config, []*model.Workflow) error {
						t.Fatal("workflow batch called without any workflows")
						return nil
					}}
				}
				if result == "filtered" {
					// DeletePipeline needs the links to garbage-collect orphan configs.
					s.On("DeletePipeline", mock.MatchedBy(func(p *model.Pipeline) bool { return p.ID == createTestPipelineID })).
						Run(func(mock.Arguments) { calls.add("delete") }).Return(nil).Once()
				} else {
					s.On("UpdatePipeline", mock.MatchedBy(func(p *model.Pipeline) bool {
						return p.ID == createTestPipelineID && p.Status == model.StatusError
					})).Run(func(args mock.Arguments) {
						p, ok := args.Get(0).(*model.Pipeline)
						require.True(t, ok)
						require.NotEmpty(t, p.Errors)
						assert.Equal(t, pipeline_errors.PipelineErrorTypeCompiler, p.Errors[0].Type)
						calls.add("save error")
					}).Return(nil).Once()
				}

				created, err := Create(t.Context(), creationStore, repo, &model.Pipeline{Event: model.EventPush, Ref: "refs/heads/main"})
				if result == "filtered" {
					assert.Nil(t, created)
					assert.ErrorIs(t, err, ErrFiltered)
					assert.Equal(t, []string{"link", "delete"}, calls.get())
				} else {
					require.NoError(t, err)
					require.NotNil(t, created)
					assert.Equal(t, model.StatusError, created.Status)
					assert.Equal(t, []string{"link", "save error", "publish:error"}, calls.get())
				}
			})
		}
	}
}
