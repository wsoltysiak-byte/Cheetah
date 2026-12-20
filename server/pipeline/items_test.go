// Copyright 2023 Woodpecker Authors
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
	"errors"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	backend_types "github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types" //nolint:depguard // needed to construct builder.Item.Config in tests; will be resolved when backend-specific fields move to BackendOptions (see enrichPipelineItemSteps TODO)
	pipeline_errors "github.com/wsoltysiak-byte/cheetah/v3/pipeline/errors"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/frontend/builder"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/frontend/metadata"
	"github.com/wsoltysiak-byte/cheetah/v3/server"
	forge_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/forge/mocks"
	forge_types "github.com/wsoltysiak-byte/cheetah/v3/server/forge/types"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	manager_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/services/mocks"
	registry_service_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/services/registry/mocks"
	secret_service_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/services/secret/mocks"
	store_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/store/mocks"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/constant"
)

func TestEnrichPipelineItemStepsCacheContext(t *testing.T) {
	t.Parallel()

	fullyTrusted := model.TrustedConfiguration{Security: true, Volumes: true, Network: true}
	tests := []struct {
		name        string
		event       model.WebhookEvent
		trust       model.TrustedConfiguration
		fromFork    bool
		wantTrusted bool
	}{
		{name: "trusted push", event: model.EventPush, trust: fullyTrusted, wantTrusted: true},
		{name: "same repository pull request", event: model.EventPull, trust: fullyTrusted, wantTrusted: true},
		{name: "fork pull request", event: model.EventPull, trust: fullyTrusted, fromFork: true},
		{name: "fork pull request close", event: model.EventPullClosed, trust: fullyTrusted, fromFork: true},
		{name: "fork pull request metadata", event: model.EventPullMetadata, trust: fullyTrusted, fromFork: true},
		{name: "untrusted repository", event: model.EventPush},
		{name: "security not trusted", event: model.EventPush, trust: model.TrustedConfiguration{Volumes: true, Network: true}},
		{name: "volumes not trusted", event: model.EventPush, trust: model.TrustedConfiguration{Security: true, Network: true}},
		{name: "network not trusted", event: model.EventPush, trust: model.TrustedConfiguration{Security: true, Volumes: true}},
		{name: "unknown event", event: "future_event", trust: fullyTrusted},
		{name: "missing event", trust: fullyTrusted},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			spoofedTrust := strconv.FormatBool(!tt.wantTrusted)
			step := &backend_types.Step{Environment: map[string]string{
				"CI_REPO_ID":               "999",
				"CI_REPO_TRUSTED":          spoofedTrust,
				"CI_REPO_TRUSTED_SECURITY": spoofedTrust,
				"CI_REPO_TRUSTED_VOLUMES":  spoofedTrust,
				"CI_REPO_TRUSTED_NETWORK":  spoofedTrust,
			}}
			items := []*builder.Item{{
				Config: &backend_types.Config{Stages: []*backend_types.Stage{{Steps: []*backend_types.Step{step}}}},
			}}
			repo := &model.Repo{ID: 42, Trusted: tt.trust}
			pipeline := &model.Pipeline{Event: tt.event, FromFork: tt.fromFork}

			enrichPipelineItemSteps(items, repo, pipeline)

			assert.Equal(t, &backend_types.CacheContext{RepoID: 42, Trusted: tt.wantTrusted}, step.Cache)
			assert.Equal(t, "999", step.Environment["CI_REPO_ID"])
			assert.Equal(t, spoofedTrust, step.Environment["CI_REPO_TRUSTED"])
		})
	}
}

func TestSetPipelineStepsOnPipeline(t *testing.T) {
	t.Parallel()

	pipeline := &model.Pipeline{
		ID:    1,
		Event: model.EventPush,
	}

	pipelineItems := []*builder.Item{{
		Workflow: &builder.Workflow{
			ID:  1,
			PID: 1,
		},
		Config: &backend_types.Config{
			Stages: []*backend_types.Stage{
				{
					Steps: []*backend_types.Step{
						{
							Name: "clone",
						},
					},
				},
				{
					Steps: []*backend_types.Step{
						{
							Name: "step",
						},
					},
				},
			},
		},
	}}

	s := store_mocks.NewMockStore(t)
	s.On("WorkflowsCreate", mock.Anything).Return(nil)

	err := saveWorkflows(s, pipeline, workflowsFromPipelineBuilder(pipeline, pipelineItems), false)
	require.NoError(t, err)
	if len(pipeline.Workflows) != 1 {
		t.Fatal("Should generate three in total")
	}
	if pipeline.Workflows[0].PipelineID != 1 {
		t.Fatal("Should set workflow's pipeline ID")
	}
	if pipeline.Workflows[0].Children[0].PPID != 1 {
		t.Fatal("Should set step PPID")
	}
}

func TestSaveWorkflowsReplaceExisting(t *testing.T) {
	t.Parallel()

	pipeline := &model.Pipeline{
		ID:    1,
		Event: model.EventPush,
		// a gated pipeline already carries persisted workflows on approval
		Workflows: []*model.Workflow{{ID: 99, PID: 1}},
	}

	pipelineItems := []*builder.Item{{
		Workflow: &builder.Workflow{ID: 1, PID: 1},
		Config: &backend_types.Config{
			Stages: []*backend_types.Stage{
				{Steps: []*backend_types.Step{{Name: "clone"}}},
			},
		},
	}}

	s := store_mocks.NewMockStore(t)
	s.On("WorkflowsReplace", mock.Anything, mock.Anything).Return(nil)

	err := saveWorkflows(s, pipeline, workflowsFromPipelineBuilder(pipeline, pipelineItems), true)
	require.NoError(t, err)
	assert.Len(t, pipeline.Workflows, 1)
	assert.Equal(t, int64(1), pipeline.Workflows[0].PipelineID)
}

func TestSaveWorkflowsRejectsExistingWithoutReplace(t *testing.T) {
	t.Parallel()

	pipeline := &model.Pipeline{
		ID:        1,
		Event:     model.EventPush,
		Workflows: []*model.Workflow{{ID: 99, PID: 1}},
	}

	s := store_mocks.NewMockStore(t)

	err := saveWorkflows(s, pipeline, nil, false)
	require.Error(t, err)
}

// Create, Approve and Restart all use the returned pipeline before they check
// err, so a failure to persist the workflows must not return a nil pipeline.
func TestCreatePipelineItemsKeepsPipelineOnSaveError(t *testing.T) {
	pipeline := &model.Pipeline{ID: 1, Event: model.EventPush}
	repo := &model.Repo{ID: 1}
	yamls := []*forge_types.FileMeta{{
		Name: "cheetah.yml",
		Data: []byte("steps:\n  - name: test\n    image: alpine\n"),
	}}

	forge := forge_mocks.NewMockForge(t)
	forge.On("Netrc", mock.Anything, mock.Anything).Return(&model.Netrc{}, nil)
	forge.On("Config").Return(metadata.Forge{Type: "github", URL: "https://github.com", Host: "github.com"})

	store := store_mocks.NewMockStore(t)
	store.On("GetPipelineLastBefore", mock.Anything, mock.Anything, mock.Anything).Return(&model.Pipeline{}, nil)
	store.On("WorkflowsCreate", mock.Anything).Return(errors.New("database is locked"))

	mockManager := manager_mocks.NewMockManager(t)
	server.Config.Services.Manager = mockManager
	secretService := secret_service_mocks.NewMockService(t)
	secretService.On("SecretListPipeline", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil, nil)
	mockManager.On("SecretServiceFromRepo", mock.Anything).Return(secretService, nil)
	registryService := registry_service_mocks.NewMockService(t)
	registryService.On("RegistryListPipeline", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil, nil)
	mockManager.On("RegistryServiceFromRepo", mock.Anything).Return(registryService, nil)
	mockManager.On("EnvironmentService").Return(nil, nil)

	got, items, parseErr, err := createPipelineItems(t.Context(), forge, store, pipeline, &model.User{ID: 1}, repo, yamls, false)
	assert.ErrorContains(t, err, "database is locked")
	assert.False(t, pipeline_errors.HasBlockingErrors(parseErr))
	assert.Nil(t, items)
	assert.Same(t, pipeline, got)
}

func TestParsePipeline(t *testing.T) {
	t.Parallel()

	pipeline := &model.Pipeline{
		ID:    1,
		Event: model.EventPush,
		AdditionalVariables: map[string]string{
			"ADDITIONAL": "value",
		},
	}

	user := &model.User{
		ID: 1,
	}

	repo := &model.Repo{
		ID: 1,
	}

	yamls := []*forge_types.FileMeta{
		{
			Name: "cheetah.yml",
			Data: []byte(`
when:
  - event: push

steps:
  - name: test
    image: alpine
    environment:
      HELLO:
        from_secret: hello
    commands:
      - echo "hello world"
`),
		},
	}

	forge := forge_mocks.NewMockForge(t)
	forge.On("Netrc", mock.Anything, mock.Anything).Return(&model.Netrc{
		Login:    "user",
		Password: "password",
	}, nil)
	forge.On("Config").Return(metadata.Forge{Type: "github", URL: "https://github.com", Host: "github.com"})

	store := store_mocks.NewMockStore(t)
	store.On("GetPipelineLastBefore", mock.Anything, mock.Anything, pipeline.Number).Return(&model.Pipeline{}, nil)

	mockManager := manager_mocks.NewMockManager(t)
	server.Config.Services.Manager = mockManager

	secretService := secret_service_mocks.NewMockService(t)
	secretService.On("SecretListPipeline", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return([]*model.Secret{
		{
			Name:  "hello",
			Value: "secret world",
		},
	}, nil)
	mockManager.On("SecretServiceFromRepo", mock.Anything).Return(secretService, nil)

	registryService := registry_service_mocks.NewMockService(t)
	registryService.On("RegistryListPipeline", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return([]*model.Registry{
		{
			Address:  "docker.io",
			Username: "user",
			Password: "password",
		},
	}, nil)
	mockManager.On("RegistryServiceFromRepo", mock.Anything).Return(registryService, nil)

	mockManager.On("EnvironmentService").Return(nil, nil)

	pipelineItems, err := parsePipeline(t.Context(), forge, store, pipeline, user, repo, yamls)
	assert.NoError(t, err)

	assert.Len(t, pipelineItems, 1)
	assert.Equal(t, "test", pipelineItems[0].Config.Stages[0].Steps[0].Name)
	assert.Equal(t, "alpine", pipelineItems[0].Config.Stages[0].Steps[0].Image)
	step := pipelineItems[0].Config.Stages[0].Steps[0]
	assert.Equal(t, []string{`echo "hello world"`}, step.Commands)
	assert.Equal(t, "value", step.Environment["ADDITIONAL"])
	assert.Equal(t, "secret world", step.Environment["HELLO"])
}

// Pipeline variables are user input (manual runs, restart parameters) and must
// never reach plugin or clone steps.
func TestParsePipelineVariablesSkipPluginAndCloneSteps(t *testing.T) {
	pipeline := &model.Pipeline{
		ID:                  1,
		Event:               model.EventPush,
		AdditionalVariables: map[string]string{"PLUGIN_HOME": "/cheetah/src"},
	}
	repo := &model.Repo{ID: 1}

	yamls := []*forge_types.FileMeta{{
		Name: "cheetah.yml",
		Data: []byte(`
when:
  - event: push

steps:
  - name: build
    image: alpine
    commands:
      - echo build
  - name: publish
    image: example/plugin
    settings:
      foo: bar
`),
	}}

	forge := forge_mocks.NewMockForge(t)
	forge.On("Netrc", mock.Anything, mock.Anything).Return(&model.Netrc{}, nil)
	forge.On("Config").Return(metadata.Forge{Type: "github", URL: "https://github.com", Host: "github.com"})

	store := store_mocks.NewMockStore(t)
	store.On("GetPipelineLastBefore", mock.Anything, mock.Anything, pipeline.Number).Return(&model.Pipeline{}, nil)

	prevClonePlugin := server.Config.Pipeline.DefaultClonePlugin
	server.Config.Pipeline.DefaultClonePlugin = constant.DefaultClonePlugin
	t.Cleanup(func() { server.Config.Pipeline.DefaultClonePlugin = prevClonePlugin })

	mockManager := manager_mocks.NewMockManager(t)
	server.Config.Services.Manager = mockManager
	secretService := secret_service_mocks.NewMockService(t)
	secretService.On("SecretListPipeline", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil, nil)
	mockManager.On("SecretServiceFromRepo", mock.Anything).Return(secretService, nil)
	registryService := registry_service_mocks.NewMockService(t)
	registryService.On("RegistryListPipeline", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil, nil)
	mockManager.On("RegistryServiceFromRepo", mock.Anything).Return(registryService, nil)
	mockManager.On("EnvironmentService").Return(nil, nil)

	items, err := parsePipeline(t.Context(), forge, store, pipeline, &model.User{ID: 1}, repo, yamls)
	require.NoError(t, err)
	require.Len(t, items, 1)

	steps := make(map[string]*backend_types.Step)
	for _, stage := range items[0].Config.Stages {
		for _, step := range stage.Steps {
			steps[step.Name] = step
		}
	}
	require.Contains(t, steps, "clone")
	require.Contains(t, steps, "build")
	require.Contains(t, steps, "publish")

	assert.Equal(t, "/cheetah/src", steps["build"].Environment["PLUGIN_HOME"])
	assert.NotContains(t, steps["clone"].Environment, "PLUGIN_HOME")
	assert.NotContains(t, steps["publish"].Environment, "PLUGIN_HOME")
}

// A panic while building the pipeline must not crash the server. The panic is
// injected through the forge mock, so the test does not depend on a parser bug.
func TestParsePipelineRecoversPanic(t *testing.T) {
	pipeline := &model.Pipeline{ID: 1, Event: model.EventPush}
	repo := &model.Repo{ID: 1}

	forge := forge_mocks.NewMockForge(t)
	forge.On("Netrc", mock.Anything, mock.Anything).Return(&model.Netrc{}, nil)
	// Config is first called by GetWorkflowMetadata inside PipelineBuilder.Build.
	forge.On("Config").Panic("injected test panic")

	store := store_mocks.NewMockStore(t)
	store.On("GetPipelineLastBefore", mock.Anything, mock.Anything, mock.Anything).Return(&model.Pipeline{}, nil)

	mockManager := manager_mocks.NewMockManager(t)
	server.Config.Services.Manager = mockManager
	secretService := secret_service_mocks.NewMockService(t)
	secretService.On("SecretListPipeline", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil, nil)
	mockManager.On("SecretServiceFromRepo", mock.Anything).Return(secretService, nil)
	registryService := registry_service_mocks.NewMockService(t)
	registryService.On("RegistryListPipeline", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil, nil)
	mockManager.On("RegistryServiceFromRepo", mock.Anything).Return(registryService, nil)
	mockManager.On("EnvironmentService").Return(nil, nil)

	yamls := []*forge_types.FileMeta{{
		Name: "cheetah.yml",
		Data: []byte("steps:\n  - name: test\n    image: alpine\n"),
	}}

	var items []*builder.Item
	var err error
	require.NotPanics(t, func() {
		items, err = parsePipeline(t.Context(), forge, store, pipeline, &model.User{ID: 1}, repo, yamls)
	})
	assert.Nil(t, items)
	assert.True(t, pipeline_errors.HasBlockingErrors(err))
	assert.ErrorContains(t, err, "injected test panic")
	assert.ErrorContains(t, err, "please report it at https://github.com/wsoltysiak-byte/Cheetah/issues")
}
