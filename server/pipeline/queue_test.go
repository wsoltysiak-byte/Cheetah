// Copyright 2026 Woodpecker Authors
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
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/frontend/builder"
	"github.com/wsoltysiak-byte/cheetah/v3/rpc"
	"github.com/wsoltysiak-byte/cheetah/v3/server"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	queue_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/queue/mocks"
	"github.com/wsoltysiak-byte/cheetah/v3/server/scheduler"
)

func TestQueuePipelineTrustRouting(t *testing.T) {
	trusted := model.TrustedConfiguration{Security: true, Volumes: true, Network: true}
	defaults := server.TrustRoutingConfig{Enabled: true, LabelKey: "backend", TrustedValue: "docker", UntrustedValue: "microsandbox"}
	custom := server.TrustRoutingConfig{Enabled: true, LabelKey: "isolation", TrustedValue: "container", UntrustedValue: "microvm"}
	forced := defaults
	forced.SandboxRepos = []string{"another/repo", " OWNER/rEPO "}

	tests := []struct {
		name     string
		routing  server.TrustRoutingConfig
		trusted  model.TrustedConfiguration
		event    model.WebhookEvent
		fromFork bool
		label    string
		want     string
	}{
		{name: "trusted push", routing: defaults, trusted: trusted, event: model.EventPush, want: "docker"},
		{name: "trusted non-fork pull request", routing: defaults, trusted: trusted, event: model.EventPull, label: "microsandbox", want: "docker"},
		{name: "fork pull request cannot spoof Docker", routing: defaults, trusted: trusted, event: model.EventPull, fromFork: true, label: "docker", want: "microsandbox"},
		{name: "security not trusted", routing: defaults, trusted: model.TrustedConfiguration{Volumes: true, Network: true}, want: "microsandbox"},
		{name: "volumes not trusted", routing: defaults, trusted: model.TrustedConfiguration{Security: true, Network: true}, want: "microsandbox"},
		{name: "network not trusted", routing: defaults, trusted: model.TrustedConfiguration{Security: true, Volumes: true}, want: "microsandbox"},
		{name: "sandbox repo matches case-insensitively after trimming", routing: forced, trusted: trusted, want: "microsandbox"},
		{name: "custom trusted routing", routing: custom, trusted: trusted, want: "container"},
		{name: "custom untrusted routing overwrites YAML", routing: custom, label: "container", want: "microvm"},
		{name: "disabled leaves YAML label unchanged", fromFork: true, label: "custom-backend", want: "custom-backend"},
		{name: "disabled adds no routing label", fromFork: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &model.Repo{ID: 7, OrgID: 3, FullName: "owner/repo", Trusted: tt.trusted}
			activePipeline := &model.Pipeline{ID: 42, Event: tt.event, FromFork: tt.fromFork}
			item := &builder.Item{
				Workflow: &builder.Workflow{ID: 1, Name: "build"},
				Labels:   map[string]string{"platform": "linux"},
			}
			key := tt.routing.LabelKey
			if key == "" {
				key = "backend"
			}
			if tt.label != "" {
				item.Labels[key] = tt.label
			}

			tasks, err := pipelineTasks(repo, nil, activePipeline, []*builder.Item{item}, tt.routing)
			require.NoError(t, err)
			require.Len(t, tasks, 1)
			want := map[string]string{"platform": "linux", "repo": "owner/repo", "org-id": "3"}
			if tt.want != "" {
				want[key] = tt.want
			}
			assert.Equal(t, want, tasks[0].Labels)
		})
	}
}

func TestQueuePipelineTrustRoutingSchedulerMatching(t *testing.T) {
	ctx := t.Context()
	routing := server.TrustRoutingConfig{Enabled: true, LabelKey: "backend", TrustedValue: "docker", UntrustedValue: "microsandbox"}
	repo := &model.Repo{
		ID:       7,
		FullName: "owner/repo",
		Trusted:  model.TrustedConfiguration{Security: true, Volumes: true, Network: true},
	}
	makeTask := func(id int64, fromFork bool) *model.Task {
		t.Helper()
		item := &builder.Item{
			Workflow: &builder.Workflow{ID: id, Name: "build"},
			Labels:   map[string]string{"backend": "docker"},
		}
		tasks, err := pipelineTasks(repo, nil, &model.Pipeline{Event: model.EventPull, FromFork: fromFork}, []*builder.Item{item}, routing)
		require.NoError(t, err)
		require.Len(t, tasks, 1)
		return tasks[0]
	}
	trusted, untrusted := makeTask(1, false), makeTask(2, true)

	for _, tt := range []struct {
		backend        string
		accept, reject *model.Task
	}{
		{backend: "docker", accept: trusted, reject: untrusted},
		{backend: "microsandbox", accept: untrusted, reject: trusted},
	} {
		t.Run(tt.backend, func(t *testing.T) {
			const agentID = int64(1)
			q := queue_mocks.NewMockQueue(t)
			q.EXPECT().Poll(ctx, agentID, mock.Anything).RunAndReturn(
				func(_ context.Context, _ int64, filter func(*model.Task) (bool, int)) (*model.Task, error) {
					matched, _ := filter(tt.reject)
					assert.False(t, matched, "agent must reject tasks for the other backend")
					matched, _ = filter(tt.accept)
					require.True(t, matched, "agent must accept tasks for its backend")
					return tt.accept, nil
				},
			).Once()

			s := scheduler.NewScheduler(ctx, nil, q, nil)
			filter := rpc.Filter{Labels: map[string]string{"backend": tt.backend, "repo": "*", "org-id": "0"}}
			workflow, err := s.Poll(ctx, agentID, filter, nil)
			require.NoError(t, err)
			require.NotNil(t, workflow)
			assert.Equal(t, tt.accept.ID, workflow.ID)
		})
	}
}

func TestQueuePipelineConcurrency(t *testing.T) {
	repo := &model.Repo{ID: 7}
	activePipeline := &model.Pipeline{ID: 42}

	tests := []struct {
		name          string
		item          *builder.Item
		expectedLimit int
		expectedGroup string
	}{
		{
			name: "no limit leaves concurrency unset",
			item: &builder.Item{
				Workflow: &builder.Workflow{ID: 1, Name: "build"},
			},
			expectedLimit: 0,
			expectedGroup: "",
		},
		{
			name: "explicit group is scoped to the repo",
			item: &builder.Item{
				Workflow:         &builder.Workflow{ID: 2, Name: "build"},
				ConcurrencyLimit: 2,
				ConcurrencyGroup: "deploy",
			},
			expectedLimit: 2,
			expectedGroup: "7//deploy",
		},
		{
			name: "empty group defaults to the workflow name",
			item: &builder.Item{
				Workflow:         &builder.Workflow{ID: 3, Name: "test"},
				ConcurrencyLimit: 1,
			},
			expectedLimit: 1,
			expectedGroup: "7/test/",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tasks, err := pipelineTasks(repo, nil, activePipeline, []*builder.Item{tt.item}, server.TrustRoutingConfig{})
			require.NoError(t, err)
			require.Len(t, tasks, 1)

			task := tasks[0]
			assert.Equal(t, tt.expectedLimit, task.ConcurrencyLimit)
			assert.Equal(t, tt.expectedGroup, task.ConcurrencyGroup)
		})
	}
}

func TestQueuePipelineCreated(t *testing.T) {
	repo := &model.Repo{ID: 7}
	item := &builder.Item{Workflow: &builder.Workflow{ID: 1, Name: "build"}}

	runOnce := func(t *testing.T, pipeline *model.Pipeline) *model.Task {
		t.Helper()
		tasks, err := pipelineTasks(repo, nil, pipeline, []*builder.Item{item}, server.TrustRoutingConfig{})
		require.NoError(t, err)
		require.Len(t, tasks, 1)
		return tasks[0]
	}

	t.Run("inherits the pipeline creation time", func(t *testing.T) {
		task := runOnce(t, &model.Pipeline{ID: 42, Created: 1700000000})
		assert.Equal(t, int64(1700000000), task.Created)
	})

	t.Run("falls back to now when the pipeline has no creation time", func(t *testing.T) {
		before := time.Now().Unix()
		task := runOnce(t, &model.Pipeline{ID: 42})
		assert.GreaterOrEqual(t, task.Created, before)
	})
}

func TestQueuePipelineOrgAgentsOnly(t *testing.T) {
	repo := &model.Repo{ID: 7, OrgID: 3}
	activePipeline := &model.Pipeline{ID: 42}

	newItem := func() *builder.Item {
		return &builder.Item{
			Workflow: &builder.Workflow{ID: 1, Name: "build"},
			Labels:   map[string]string{"platform": "linux"},
		}
	}

	tests := []struct {
		name     string
		org      *model.Org
		expected bool
	}{
		{name: "no org", org: nil, expected: false},
		{name: "org not requiring org agents", org: &model.Org{ID: 3}, expected: false},
		{name: "org requiring org agents", org: &model.Org{ID: 3, RequireOrgAgents: true}, expected: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tasks, err := pipelineTasks(repo, tt.org, activePipeline, []*builder.Item{newItem()}, server.TrustRoutingConfig{})
			require.NoError(t, err)
			require.Len(t, tasks, 1)

			value, ok := tasks[0].Labels[pipeline.LabelOrgAgentsOnly]
			assert.Equal(t, tt.expected, ok)
			if tt.expected {
				assert.Equal(t, "true", value)
			}
			assert.Equal(t, "3", tasks[0].Labels[pipeline.LabelFilterOrg])
		})
	}
}
