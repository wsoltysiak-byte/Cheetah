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

//go:build test && cgo && sqlite

package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/frontend/metadata"
	"github.com/wsoltysiak-byte/cheetah/v3/server"
	forge_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/forge/mocks"
	forge_types "github.com/wsoltysiak-byte/cheetah/v3/server/forge/types"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/pubsub/memory"
	queue_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/queue/mocks"
	"github.com/wsoltysiak-byte/cheetah/v3/server/scheduler"
	config_service_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/services/config/mocks"
	manager_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/services/mocks"
	registry_service_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/services/registry/mocks"
	secret_service_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/services/secret/mocks"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store/datastore"
)

func TestPipelineTriggerIdempotency(t *testing.T) {
	for _, action := range []string{"create", "restart"} {
		t.Run(action, func(t *testing.T) {
			fixture := newPipelineIdempotencyFixture(t)
			const key, otherKey = "first-trigger", "other-trigger"

			var parentNumber int64
			if action == "restart" {
				// Reuse the create key to check that a restart has its own scope.
				parent, _ := fixture.trigger(t, key, 0)
				parentNumber = parent.Number
			}

			assertTriggerCalls := func(newTriggers int) {
				t.Helper()
				branchHeadCalls, totalPipelines := newTriggers, newTriggers
				if parentNumber != 0 {
					branchHeadCalls = 1
					totalPipelines++
				}
				fixture.forge.AssertNumberOfCalls(t, "BranchHead", branchHeadCalls)
				fixture.config.AssertNumberOfCalls(t, "Fetch", totalPipelines)
				fixture.queue.AssertNumberOfCalls(t, "PushAtOnce", totalPipelines)
				count, err := fixture.store.GetPipelineCount()
				require.NoError(t, err)
				require.EqualValues(t, totalPipelines, count)
			}

			original, originalJSON := fixture.trigger(t, key, parentNumber)
			require.Equal(t, parentNumber, original.Parent)
			assertTriggerCalls(1)

			_, duplicateJSON := fixture.trigger(t, key, parentNumber)
			assertSamePipeline(t, originalJSON, duplicateJSON)
			assertTriggerCalls(1)

			other, otherJSON := fixture.trigger(t, otherKey, parentNumber)
			require.Greater(t, other.Number, original.Number)
			assertTriggerCalls(2)

			fixture.ageKey(t, original.ID, 24*time.Hour-time.Minute)
			_, stillValidJSON := fixture.trigger(t, key, parentNumber)
			assertSamePipeline(t, originalJSON, stillValidJSON)
			assertTriggerCalls(2)

			fixture.ageKey(t, original.ID, 24*time.Hour+time.Minute)
			replacement, replacementJSON := fixture.trigger(t, key, parentNumber)
			require.Greater(t, replacement.Number, other.Number)
			assertTriggerCalls(3)

			_, replacementReplayJSON := fixture.trigger(t, key, parentNumber)
			assertSamePipeline(t, replacementJSON, replacementReplayJSON)
			_, otherReplayJSON := fixture.trigger(t, otherKey, parentNumber)
			assertSamePipeline(t, otherJSON, otherReplayJSON)
			assertTriggerCalls(3)
		})
	}
}

type pipelineIdempotencyFixture struct {
	store  store.Store
	db     *sql.DB
	repo   *model.Repo
	user   *model.User
	forge  *forge_mocks.MockForge
	config *config_service_mocks.MockService
	queue  *queue_mocks.MockQueue
}

func newPipelineIdempotencyFixture(t *testing.T) *pipelineIdempotencyFixture {
	t.Helper()
	t.Setenv("CHEETAH_ASYNC_FORGE_STATUS", "false")
	services := server.Config.Services
	t.Cleanup(func() { server.Config.Services = services })

	path := filepath.Join(t.TempDir(), "idempotency.sqlite")
	s, err := datastore.NewEngine(&store.Opts{
		Driver: datastore.DriverSqlite,
		Config: path,
		XORM:   store.XORM{MaxOpenConns: 1, MaxIdleConns: 1},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	require.NoError(t, s.Migrate(t.Context(), true))

	db, err := sql.Open(datastore.DriverSqlite, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	user := &model.User{Login: "owner", ForgeRemoteID: "u1"}
	require.NoError(t, s.CreateUser(user))
	repo := &model.Repo{
		UserID:        user.ID,
		OrgID:         user.OrgID,
		ForgeRemoteID: "r1",
		Owner:         user.Login,
		Name:          "repo",
		FullName:      "owner/repo",
		ForgeURL:      "https://example.com/owner/repo",
		Branch:        "main",
		IsActive:      true,
	}
	require.NoError(t, s.CreateRepo(repo))

	forge := forge_mocks.NewMockForge(t)
	forge.On("BranchHead", mock.Anything, user, repo, repo.Branch).Return(&model.Commit{SHA: "abc123"}, nil)
	forge.On("Config").Return(metadata.Forge{Type: "mock", URL: "https://example.com", Host: "example.com"}).Maybe()
	forge.On("Netrc", mock.Anything, repo).Return(&model.Netrc{}, nil)
	forge.On("Status", mock.Anything, mock.Anything, repo, mock.Anything, mock.Anything).Return(nil).Maybe()

	config := config_service_mocks.NewMockService(t)
	config.On("Fetch", mock.Anything, forge, mock.Anything, repo, mock.Anything, mock.Anything, mock.Anything).Return([]*forge_types.FileMeta{{
		Name: ".cheetah.yml",
		Data: []byte(`skip_clone: true
when:
  event: manual
steps:
  test:
    image: alpine:latest
    commands:
      - echo test
`),
	}}, nil)
	secrets := secret_service_mocks.NewMockService(t)
	secrets.On("SecretListPipeline", mock.Anything, repo, mock.Anything, mock.Anything).Return(nil, nil)
	registries := registry_service_mocks.NewMockService(t)
	registries.On("RegistryListPipeline", mock.Anything, repo, mock.Anything, mock.Anything).Return(nil, nil)

	manager := manager_mocks.NewMockManager(t)
	manager.On("ForgeFromRepo", repo).Return(forge, nil)
	manager.On("ForgeFromUser", mock.Anything).Return(forge, nil).Maybe()
	manager.On("ConfigServiceFromRepo", repo).Return(config)
	manager.On("SecretServiceFromRepo", repo).Return(secrets)
	manager.On("RegistryServiceFromRepo", repo).Return(registries)
	manager.On("EnvironmentService").Return(nil)
	server.Config.Services.Manager = manager

	q := queue_mocks.NewMockQueue(t)
	q.On("PushAtOnce", mock.Anything, mock.MatchedBy(func(tasks []*model.Task) bool { return len(tasks) > 0 })).Return(nil)
	server.Config.Services.Scheduler = scheduler.NewScheduler(t.Context(), s, q, memory.New())

	return &pipelineIdempotencyFixture{store: s, db: db, repo: repo, user: user, forge: forge, config: config, queue: q}
}

func (f *pipelineIdempotencyFixture) trigger(t *testing.T, key string, parentNumber int64) (model.Pipeline, string) {
	t.Helper()
	tc := newTestContext(t, f.store)
	withRepo(f.repo, nil)(tc)
	withUser(f.user)(tc)

	if parentNumber == 0 {
		withRequest(http.MethodPost, model.PipelineOptions{Branch: f.repo.Branch})(tc)
		tc.Ctx.Request.Header.Set("Idempotency-Key", key)
		CreatePipeline(tc.Ctx)
	} else {
		parent, err := f.store.GetPipelineNumber(f.repo, parentNumber)
		require.NoError(t, err)
		tc.Ctx.Set("pipeline", parent)
		withRequest(http.MethodPost, nil)(tc)
		tc.Ctx.Request.Header.Set("Idempotency-Key", key)
		PostPipeline(tc.Ctx)
	}

	body := tc.Recorder.Body.String()
	require.Equal(t, http.StatusOK, tc.Recorder.Code, "response: %s; handler errors: %v", body, tc.Ctx.Errors)
	var pipeline model.Pipeline
	tc.decodeJSON(t, &pipeline)
	require.Positive(t, pipeline.Number)
	require.Equal(t, model.StatusPending, pipeline.Status)
	require.NotEmpty(t, pipeline.Workflows)
	return pipeline, body
}

func (f *pipelineIdempotencyFixture) ageKey(t *testing.T, pipelineID int64, age time.Duration) {
	t.Helper()
	result, err := f.db.ExecContext(t.Context(), "UPDATE idempotency_keys SET created_at = ? WHERE pipeline_id = ?", time.Now().Add(-age).Unix(), pipelineID)
	require.NoError(t, err)
	updated, err := result.RowsAffected()
	require.NoError(t, err)
	require.EqualValues(t, 1, updated)
}

// assertSamePipeline compares the identity of two trigger responses. Volatile
// fields such as update timestamps are not part of what a replay guarantees.
func assertSamePipeline(t *testing.T, want, got string) {
	t.Helper()
	var w, g model.Pipeline
	require.NoError(t, json.Unmarshal([]byte(want), &w))
	require.NoError(t, json.Unmarshal([]byte(got), &g))
	require.Equal(t, w.ID, g.ID)
	require.Equal(t, w.Number, g.Number)
	require.Equal(t, w.Parent, g.Parent)
	require.Equal(t, w.Status, g.Status)
	require.Equal(t, w.Commit, g.Commit)
	require.Len(t, g.Workflows, len(w.Workflows))
	for i := range w.Workflows {
		require.Equal(t, w.Workflows[i].ID, g.Workflows[i].ID)
	}
}
