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
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store/types"
	"xorm.io/xorm"
	"xorm.io/xorm/contexts"
)

func TestPipelines(t *testing.T) {
	repo := &model.Repo{
		UserID:   1,
		FullName: "bradrydzewski/test",
		Owner:    "bradrydzewski",
		Name:     "test",
	}

	store, closer := newTestStore(t, new(model.Repo), new(model.Step), new(model.Pipeline))
	defer closer()

	assert.NoError(t, store.CreateRepo(repo))

	// Fail when the repo is not existing
	pipeline := model.Pipeline{
		RepoID: 100,
		Status: model.StatusSuccess,
	}
	err := store.CreatePipeline(&pipeline)
	assert.Error(t, err)

	count, err := store.GetPipelineCount()
	assert.NoError(t, err)
	assert.Zero(t, count)

	// add pipeline
	pipeline = model.Pipeline{
		RepoID: repo.ID,
		Status: model.StatusSuccess,
		Commit: "85f8c029b902ed9400bc600bac301a0aadb144ac",
		Event:  model.EventPush,
		Branch: "some-branch",
	}
	err = store.CreatePipeline(&pipeline)
	assert.NoError(t, err)
	assert.NotZero(t, pipeline.ID)
	assert.EqualValues(t, 1, pipeline.Number)
	assert.Equal(t, "85f8c029b902ed9400bc600bac301a0aadb144ac", pipeline.Commit)

	count, err = store.GetPipelineCount()
	assert.NoError(t, err)
	assert.NotZero(t, count)

	GetPipeline, err := store.GetPipeline(pipeline.ID)
	assert.NoError(t, err)
	assert.Equal(t, pipeline.ID, GetPipeline.ID)
	assert.Equal(t, pipeline.RepoID, GetPipeline.RepoID)
	assert.Equal(t, pipeline.Status, GetPipeline.Status)

	// update pipeline
	pipeline.Status = model.StatusRunning
	require.NoError(t, store.UpdatePipeline(&pipeline))
	GetPipeline, err1 := store.GetPipeline(pipeline.ID)
	require.NoError(t, err1)
	assert.Equal(t, pipeline.ID, GetPipeline.ID)
	assert.Equal(t, pipeline.RepoID, GetPipeline.RepoID)
	assert.Equal(t, pipeline.Status, GetPipeline.Status)
	assert.Equal(t, pipeline.Number, GetPipeline.Number)

	pipeline2 := &model.Pipeline{
		RepoID: repo.ID,
		Status: model.StatusPending,
		Event:  model.EventPush,
		Branch: "main",
	}
	require.NoError(t, store.CreatePipeline(pipeline2, []*model.Step{}...))
	GetPipeline, err3 := store.GetPipelineNumber(&model.Repo{ID: 1}, pipeline2.Number)
	require.NoError(t, err3)
	assert.Equal(t, pipeline2.ID, GetPipeline.ID)
	assert.Equal(t, pipeline2.RepoID, GetPipeline.RepoID)
	assert.Equal(t, pipeline2.Number, GetPipeline.Number)

	GetPipeline, err4 := store.GetPipelineLastByBranch(&model.Repo{ID: repo.ID}, pipeline2.Branch)
	require.NoError(t, err4)
	assert.Equal(t, pipeline2.ID, GetPipeline.ID)
	assert.Equal(t, pipeline2.RepoID, GetPipeline.RepoID)
	assert.Equal(t, pipeline2.Number, GetPipeline.Number)
	assert.Equal(t, pipeline2.Status, GetPipeline.Status)

	pipeline3 := &model.Pipeline{
		RepoID:   repo.ID,
		Status:   model.StatusRunning,
		Branch:   "main",
		Event:    model.EventPull,
		Commit:   "85f8c029b902ed9400bc600bac301a0aadb144aa",
		ForgeURL: "example.com/id3",
	}
	require.NoError(t, store.CreatePipeline(pipeline3))

	GetPipeline, err5 := store.GetPipelineLastBefore(&model.Repo{ID: 1}, pipeline3.Branch, pipeline3.Number)
	require.NoError(t, err5)
	assert.EqualValues(t, pipeline2, GetPipeline)
}

func TestPipelineListFilter(t *testing.T) {
	repo := &model.Repo{
		UserID:   1,
		FullName: "bradrydzewski/test",
		Owner:    "bradrydzewski",
		Name:     "test",
	}

	store, closer := newTestStore(t, new(model.Repo), new(model.Step), new(model.Pipeline))
	defer closer()

	assert.NoError(t, store.CreateRepo(repo))

	pipeline1 := &model.Pipeline{
		RepoID: repo.ID,
		Status: model.StatusFailure,
		Event:  model.EventCron,
		Ref:    "refs/heads/some-branch",
		Branch: "some-branch",
	}
	pipeline2 := &model.Pipeline{
		RepoID: repo.ID,
		Status: model.StatusSuccess,
		Event:  model.EventPull,
		Ref:    "refs/pull/32",
		Branch: "main",
	}
	err := store.CreatePipeline(pipeline1, []*model.Step{}...)
	assert.NoError(t, err)
	time.Sleep(1 * time.Second)
	before := time.Now().Unix()
	err = store.CreatePipeline(pipeline2, []*model.Step{}...)
	assert.NoError(t, err)

	pipelines, err := store.GetPipelineList(&model.Repo{ID: 1}, &model.ListOptionsWithAll{ListOptions: &model.ListOptions{Page: 1, PerPage: 50}}, nil)
	assert.NoError(t, err)
	assert.Len(t, pipelines, 2)
	assert.Equal(t, pipeline2.ID, pipelines[0].ID)
	assert.Equal(t, pipeline2.RepoID, pipelines[0].RepoID)
	assert.Equal(t, pipeline2.Status, pipelines[0].Status)

	pipelines, err = store.GetPipelineList(&model.Repo{ID: 1}, nil, &model.PipelineFilter{
		Branch: "main",
	})
	assert.NoError(t, err)
	assert.Len(t, pipelines, 1)
	assert.Equal(t, pipeline2.ID, pipelines[0].ID)

	pipelines, err = store.GetPipelineList(&model.Repo{ID: 1}, nil, &model.PipelineFilter{
		Events: []model.WebhookEvent{model.EventCron},
	})
	assert.NoError(t, err)
	assert.Len(t, pipelines, 1)
	assert.Equal(t, pipeline1.ID, pipelines[0].ID)

	pipelines, err = store.GetPipelineList(&model.Repo{ID: 1}, nil, &model.PipelineFilter{
		Events:      []model.WebhookEvent{model.EventCron, model.EventPull},
		RefContains: "32",
	})
	assert.NoError(t, err)
	assert.Len(t, pipelines, 1)
	assert.Equal(t, pipeline2.ID, pipelines[0].ID)

	pipelines, err3 := store.GetPipelineList(&model.Repo{ID: 1}, &model.ListOptionsWithAll{ListOptions: &model.ListOptions{Page: 1, PerPage: 50}}, &model.PipelineFilter{Before: before})
	assert.NoError(t, err3)
	assert.Len(t, pipelines, 1)
	assert.Equal(t, pipeline1.ID, pipelines[0].ID)
	assert.Equal(t, pipeline1.RepoID, pipelines[0].RepoID)

	pipelines, err = store.GetPipelineList(&model.Repo{ID: 1}, nil, &model.PipelineFilter{
		Status: model.StatusSuccess,
	})
	assert.NoError(t, err)
	assert.Len(t, pipelines, 1)
	assert.Equal(t, pipeline2.ID, pipelines[0].ID)
	assert.Equal(t, model.StatusSuccess, pipelines[0].Status)
}

func TestPipelineIncrement(t *testing.T) {
	store, closer := newTestStore(t, new(model.Pipeline), new(model.Repo))
	defer closer()

	assert.NoError(t, store.CreateRepo(&model.Repo{ID: 1, Owner: "1", Name: "1", FullName: "1/1", ForgeRemoteID: "1"}))
	assert.NoError(t, store.CreateRepo(&model.Repo{ID: 2, Owner: "2", Name: "2", FullName: "2/2", ForgeRemoteID: "2"}))

	pipelineA := &model.Pipeline{RepoID: 1}
	require.NoError(t, store.CreatePipeline(pipelineA))
	assert.EqualValues(t, 1, pipelineA.Number)

	pipelineB := &model.Pipeline{RepoID: 1}
	assert.NoError(t, store.CreatePipeline(pipelineB))
	assert.EqualValues(t, 2, pipelineB.Number)

	pipelineC := &model.Pipeline{RepoID: 2}
	assert.NoError(t, store.CreatePipeline(pipelineC))
	assert.EqualValues(t, 1, pipelineC.Number)
}

// Duplicates must surface as ErrInsertDuplicateDetected so the retry sees them as retryable (#6067).
func TestCreatePipelineDuplicateIsRetryable(t *testing.T) {
	store, closer := newTestStore(t, new(model.Repo), new(model.Step), new(model.Pipeline))
	defer closer()

	require.NoError(t, store.CreateRepo(&model.Repo{ID: 1, Owner: "1", Name: "1", FullName: "1/1", ForgeRemoteID: "1"}))

	// Duplicate step: UNIQUE(pipeline_id, pid).
	err := store.CreatePipeline(
		&model.Pipeline{RepoID: 1},
		&model.Step{PID: 1, Name: "clone"},
		&model.Step{PID: 1, Name: "dup"},
	)
	assert.ErrorIs(t, err, types.ErrInsertDuplicateDetected)

	// Every attempt rolled back.
	count, err := store.GetPipelineCount()
	assert.NoError(t, err)
	assert.Zero(t, count)

	// Same for the pipeline insert. Forced through the PK: the number is MAX+1, it can't collide on demand.
	existing := &model.Pipeline{RepoID: 1}
	require.NoError(t, store.CreatePipeline(existing))
	assert.ErrorIs(t, store.CreatePipeline(&model.Pipeline{ID: existing.ID, RepoID: 1}), types.ErrInsertDuplicateDetected)
}

func TestDeletePipeline(t *testing.T) {
	store, closer := newTestStore(t, new(model.Pipeline), new(model.Repo), new(model.Workflow),
		new(model.Step), new(model.LogEntry), new(model.PipelineConfig), new(model.Config))
	defer closer()

	err := wrapInsert(store.engine.Insert(
		&model.Pipeline{
			ID:     2,
			Number: 2,
			RepoID: 7,
		},
		&model.Pipeline{
			ID:     5,
			Number: 3,
			RepoID: 7,
		},
		&model.Pipeline{
			ID:     8,
			Number: 4,
			RepoID: 7,
		},
		&model.Config{
			ID:     23,
			Hash:   "1234",
			Name:   "test",
			RepoID: 7,
		},
		&model.Config{
			ID:     25,
			Hash:   "6789",
			Name:   "test",
			RepoID: 7,
		},
		&model.PipelineConfig{
			PipelineID: 2,
			ConfigID:   23,
		},
		&model.PipelineConfig{
			PipelineID: 5,
			ConfigID:   23,
		},
		&model.PipelineConfig{
			PipelineID: 8,
			ConfigID:   25,
		},
	))
	assert.NoError(t, err)

	// delete non existing pipeline
	assert.ErrorIs(t, store.DeletePipeline(&model.Pipeline{ID: 1}), types.ErrRecordNotExist)

	// delete pipeline with shares config
	assert.NoError(t, store.DeletePipeline(&model.Pipeline{ID: 2}))
	count, err := store.engine.Count(new(model.Config))
	assert.NoError(t, err)
	assert.EqualValues(t, 2, count)

	// delete pipeline with unique config
	assert.NoError(t, store.DeletePipeline(&model.Pipeline{ID: 8}))
	count, err = store.engine.Count(new(model.Config))
	assert.NoError(t, err)
	assert.EqualValues(t, 1, count)
}

// TestGetRepoLatestPipelinesUsesNumber checks a repo's latest pipeline is
// picked by number rather than by id, in the case where the two sequences
// disagree: the newest pipeline of each repo is given the lowest id. TiDB can
// produce that state, as it allocates auto-increment values from per-node
// caches instead of in insertion order.
func TestGetRepoLatestPipelinesUsesNumber(t *testing.T) {
	store, closer := newTestStore(t, new(model.Pipeline))
	defer closer()

	assert.NoError(t, wrapInsert(store.engine.Insert([]*model.Pipeline{
		{ID: 900, RepoID: 1, Number: 1, Status: model.StatusFailure},
		{ID: 100, RepoID: 1, Number: 2, Status: model.StatusRunning},
		{ID: 800, RepoID: 2, Number: 1, Status: model.StatusFailure},
		{ID: 200, RepoID: 2, Number: 2, Status: model.StatusKilled},
	})))

	pipelines, err := store.GetRepoLatestPipelines([]int64{1, 2})
	assert.NoError(t, err)
	assert.Len(t, pipelines, 2)

	latest := make(map[int64]*model.Pipeline, len(pipelines))
	for _, pipeline := range pipelines {
		latest[pipeline.RepoID] = pipeline
	}

	assert.EqualValues(t, 2, latest[1].Number)
	assert.EqualValues(t, model.StatusRunning, latest[1].Status)
	assert.EqualValues(t, 2, latest[2].Number)
	assert.EqualValues(t, model.StatusKilled, latest[2].Status)
}

// TestGetPipelineLastBeforeUsesNumber checks the preceding pipeline is found
// by number, in the case where the two sequences disagree: the pipelines are
// created in number order while their ids run the other way. TiDB can produce
// that state, as it allocates auto-increment values from per-node caches
// instead of in insertion order.
func TestGetPipelineLastBeforeUsesNumber(t *testing.T) {
	store, closer := newTestStore(t, new(model.Repo), new(model.Pipeline))
	defer closer()

	repo := &model.Repo{ID: 1, Owner: "bradrydzewski", Name: "test", FullName: "bradrydzewski/test"}

	assert.NoError(t, wrapInsert(store.engine.Insert([]*model.Pipeline{
		{ID: 900, RepoID: repo.ID, Number: 1, Branch: "main", Status: model.StatusSuccess},
		{ID: 800, RepoID: repo.ID, Number: 2, Branch: "main", Status: model.StatusFailure},
		{ID: 700, RepoID: repo.ID, Number: 3, Branch: "main", Status: model.StatusRunning},
	})))

	previous, err := store.GetPipelineLastBefore(repo, "main", 3)
	assert.NoError(t, err)
	assert.EqualValues(t, 2, previous.Number)
	assert.EqualValues(t, model.StatusFailure, previous.Status)
}

// pipelineLockHook releases a competing transaction after the first failed
// attempt, so retries can succeed without timing-dependent sleeps.
type pipelineLockHook struct {
	releaseOn string
	release   func() error
	released  bool
	attempts  int
	commitErr error
}

func (h *pipelineLockHook) BeforeProcess(c *contexts.ContextHook) (context.Context, error) {
	if c.SQL == "BEGIN TRANSACTION" {
		h.attempts++
	}
	return c.Ctx, nil
}

func (h *pipelineLockHook) AfterProcess(c *contexts.ContextHook) error {
	if c.SQL != h.releaseOn || h.released {
		return nil
	}
	h.commitErr = c.Err
	h.released = true
	return h.release()
}

func TestCreatePipelineRetriesSQLiteLocks(t *testing.T) {
	for _, phase := range []string{"read", "commit"} {
		t.Run(phase, func(t *testing.T) {
			ctx := t.Context()
			// Rollback journaling lets a reader block COMMIT after INSERT succeeds.
			dsn := "file:" + filepath.Join(t.TempDir(), "pipeline.db") + "?_busy_timeout=0&_journal_mode=DELETE"
			engine, err := xorm.NewEngine("sqlite3", dsn)
			require.NoError(t, err)
			defer engine.Close()
			require.NoError(t, engine.Sync(new(model.Repo), new(model.Pipeline)))

			s := storage{engine: engine, readEngine: engine}
			repo := &model.Repo{Name: "test", Owner: "test", FullName: "test/test"}
			require.NoError(t, s.CreateRepo(repo))

			lockDSN := dsn
			releaseOn := "COMMIT"
			if phase == "read" {
				// An exclusive transaction blocks CreatePipeline's initial reads.
				lockDSN += "&_txlock=exclusive"
				releaseOn = "ROLLBACK"
			}
			other, err := sql.Open("sqlite3", lockDSN)
			require.NoError(t, err)
			defer other.Close()
			holder, err := other.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer holder.Rollback() //nolint:errcheck
			if phase == "commit" {
				// Keep a shared read lock while CreatePipeline writes and commits.
				var count int
				require.NoError(t, holder.QueryRowContext(ctx, "SELECT COUNT(*) FROM repos").Scan(&count))
			}

			hook := &pipelineLockHook{releaseOn: releaseOn, release: holder.Rollback}
			engine.AddHook(hook)
			pipeline := &model.Pipeline{RepoID: repo.ID, Status: model.StatusPending}
			err = s.CreatePipeline(pipeline)

			require.True(t, hook.released, "the first failed attempt must release the competing lock")
			if phase == "commit" {
				require.ErrorContains(t, hook.commitErr, "database is locked", "the lock must occur at COMMIT")
			}
			require.NoError(t, err, "pipeline creation must retry after a transient %s lock", phase)
			require.Greater(t, hook.attempts, 1, "retry must start a fresh transaction")

			count, err := s.GetPipelineCount()
			require.NoError(t, err)
			require.EqualValues(t, 1, count, "retry must create exactly one pipeline")
			stored, err := s.GetPipeline(pipeline.ID)
			require.NoError(t, err)
			require.Equal(t, repo.ID, stored.RepoID)
			require.EqualValues(t, 1, stored.Number)
		})
	}
}

func newPipelineBatchStore(t *testing.T, dsn string) *storage {
	t.Helper()
	if !SupportedDriver("sqlite3") {
		t.Skip("requires the sqlite driver")
	}
	s := openSQLiteTestStore(t, dsn, 1)
	require.NoError(t, s.engine.Sync(new(model.Pipeline), new(model.Config), new(model.PipelineConfig), new(model.Workflow), new(model.Step)))
	return s
}

func seedPipelineBatch(t *testing.T, s *storage, number int64, status model.StatusValue) (*model.Pipeline, []*model.Config, []*model.Workflow) {
	t.Helper()
	pipeline := &model.Pipeline{
		RepoID: 2, Number: number, Status: status, Created: 11, Updated: 12, Event: model.EventPush,
		Reviewer: "octocat", Reviewed: 10, AdditionalVariables: map[string]string{"TARGET": "test"},
	}
	_, err := s.engine.NoAutoTime().Insert(pipeline)
	require.NoError(t, err)
	configs := []*model.Config{{RepoID: 2, Name: "build.yaml", Data: []byte("build")}, {RepoID: 2, Name: "test.yaml", Data: []byte("test")}}
	for i, config := range configs {
		configs[i], err = s.ConfigPersist(config)
		require.NoError(t, err)
	}
	workflowState := model.StatusPending
	if status == model.StatusBlocked {
		workflowState = model.StatusBlocked
	}
	workflows := []*model.Workflow{
		{
			PipelineID: pipeline.ID, PID: 1, Name: "build", State: workflowState, AgentID: 15,
			Children: []*model.Step{{PipelineID: pipeline.ID, PID: 3, PPID: 1, Name: "compile", UUID: "compile", State: workflowState}},
		},
		{
			PipelineID: pipeline.ID, PID: 2, Name: "test", State: workflowState, DependsOn: []string{"build"},
			Children: []*model.Step{{PipelineID: pipeline.ID, PID: 4, PPID: 2, Name: "check", UUID: "check", State: workflowState}},
		},
	}
	return pipeline, configs, workflows
}

func TestPipelineWriteBatchesMatchIndividualWrites(t *testing.T) {
	for _, status := range []model.StatusValue{model.StatusCreated, model.StatusBlocked} {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			type state struct {
				pipeline  *model.Pipeline
				running   *model.Pipeline
				workflows []*model.Workflow
			}
			run := func(batched bool) state {
				s := newPipelineBatchStore(t, filepath.Join(t.TempDir(), "batch.db"))
				p, configs, workflows := seedPipelineBatch(t, s, 1, status)
				if status != model.StatusBlocked {
					p.Status = model.StatusPending
				}
				if batched {
					require.NoError(t, s.SavePipelineCreation(p, configs, workflows))
				} else {
					for _, c := range configs {
						require.NoError(t, s.PipelineConfigCreate(&model.PipelineConfig{ConfigID: c.ID, PipelineID: p.ID}))
					}
					require.NoError(t, s.WorkflowsCreate(workflows))
					if status != model.StatusBlocked {
						require.NoError(t, s.UpdatePipeline(p))
					}
				}
				linked, err := s.ConfigsForPipeline(p.ID)
				require.NoError(t, err)
				require.ElementsMatch(t, configs, linked)
				stored, err := s.GetPipeline(p.ID)
				require.NoError(t, err)
				require.Equal(t, p, stored)
				rows, err := s.WorkflowGetTree(p)
				require.NoError(t, err)
				require.Equal(t, workflows, rows)
				if status == model.StatusBlocked {
					require.EqualValues(t, 12, stored.Updated, "blocked pipeline must not get an UPDATE")
					return state{pipeline: stored, workflows: rows}
				}
				require.Greater(t, stored.Updated, int64(12))
				stored.Updated = 0 // Updates stamp wall-clock seconds; separate runs can straddle a tick.

				p.Status, p.Started = model.StatusRunning, 100
				wf := workflows[0]
				wf.State, wf.Started = model.StatusRunning, p.Started
				if batched {
					require.NoError(t, s.UpdatePipelineAndWorkflow(p, wf))
				} else {
					require.NoError(t, s.UpdatePipeline(p))
					require.NoError(t, s.WorkflowUpdate(wf))
				}
				running, err := s.GetPipeline(p.ID)
				require.NoError(t, err)
				require.Equal(t, p, running)
				running.Updated = 0
				rows, err = s.WorkflowGetTree(p)
				require.NoError(t, err)
				require.Equal(t, workflows, rows)
				return state{pipeline: stored, running: running, workflows: rows}
			}
			require.Equal(t, run(false), run(true))
		})
	}
}

func TestPipelineWriteBatchesRollBack(t *testing.T) {
	t.Parallel()
	s := newPipelineBatchStore(t, filepath.Join(t.TempDir(), "rollback.db"))
	p, configs, workflows := seedPipelineBatch(t, s, 1, model.StatusCreated)
	original := *p
	_, err := s.engine.Exec(`CREATE TRIGGER fail_pending BEFORE UPDATE ON pipelines
		WHEN NEW.status = 'pending' BEGIN SELECT RAISE(ABORT, 'reject pending'); END`)
	require.NoError(t, err)
	p.Status = model.StatusPending
	require.ErrorContains(t, s.SavePipelineCreation(p, configs, workflows), "reject pending")
	linked, err := s.ConfigsForPipeline(p.ID)
	require.NoError(t, err)
	require.Empty(t, linked)
	rows, err := s.WorkflowList(p)
	require.NoError(t, err)
	require.Empty(t, rows)
	steps, err := s.StepList(p.ID)
	require.NoError(t, err)
	require.Empty(t, steps)
	stored, err := s.GetPipeline(p.ID)
	require.NoError(t, err)
	require.Equal(t, &original, stored)
	for _, wf := range workflows {
		require.Zero(t, wf.ID, "a rolled back insert must not leave an assigned workflow ID")
		require.Zero(t, wf.Children[0].ID, "a rolled back insert must not leave an assigned step ID")
	}

	_, err = s.engine.Exec(`DROP TRIGGER fail_pending`)
	require.NoError(t, err)
	require.NoError(t, s.SavePipelineCreation(p, configs, workflows))
	beforePipeline, beforeWorkflow := *p, *workflows[0]
	beforeWorkflow.Children = nil
	_, err = s.engine.Exec(`CREATE TRIGGER fail_running BEFORE UPDATE ON workflows
		WHEN NEW.state = 'running' BEGIN SELECT RAISE(ABORT, 'reject running'); END`)
	require.NoError(t, err)
	p.Status, p.Started = model.StatusRunning, 100
	wf := workflows[0]
	wf.State, wf.Started = model.StatusRunning, 100
	require.ErrorContains(t, s.UpdatePipelineAndWorkflow(p, wf), "reject running")
	stored, err = s.GetPipeline(p.ID)
	require.NoError(t, err)
	require.Equal(t, &beforePipeline, stored)
	storedWorkflow, err := s.WorkflowLoad(wf.ID)
	require.NoError(t, err)
	require.Equal(t, &beforeWorkflow, storedWorkflow)
}

func TestSavePipelineCreationRetriesSQLiteCommit(t *testing.T) {
	t.Parallel()
	dsn := "file:" + filepath.Join(t.TempDir(), "retry.db") + "?_busy_timeout=0&_journal_mode=DELETE"
	s := newPipelineBatchStore(t, dsn)
	p, configs, workflows := seedPipelineBatch(t, s, 1, model.StatusCreated)
	other, err := sql.Open("sqlite3", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, other.Close()) })
	holder, err := other.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer holder.Rollback() //nolint:errcheck
	var count int
	require.NoError(t, holder.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM pipelines").Scan(&count))

	hook := &pipelineLockHook{releaseOn: "COMMIT", release: func() error {
		if err := holder.Rollback(); err != nil {
			return err
		}
		// Another writer can use the IDs assigned by the rolled-back attempt.
		_, workflowErr := other.ExecContext(t.Context(), "INSERT INTO workflows (pipeline_id, pid) VALUES (99, 1)")
		_, stepErr := other.ExecContext(t.Context(), "INSERT INTO steps (pipeline_id, pid) VALUES (99, 1)")
		return errors.Join(workflowErr, stepErr)
	}}
	s.engine.AddHook(hook)
	p.Status = model.StatusPending
	require.NoError(t, s.SavePipelineCreation(p, configs, workflows))
	require.ErrorContains(t, hook.commitErr, "database is locked")
	require.Equal(t, 2, hook.attempts)
	rows, err := s.WorkflowGetTree(p)
	require.NoError(t, err)
	require.Equal(t, workflows, rows)
	linked, err := s.ConfigsForPipeline(p.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, configs, linked)
}

func TestPipelineWriteBatchesConcurrent(t *testing.T) {
	t.Parallel()
	s := newPipelineBatchStore(t, filepath.Join(t.TempDir(), "concurrent.db"))
	const pipelines = 12
	errs := make(chan error, pipelines)
	var wg sync.WaitGroup
	for i := range pipelines {
		p, configs, workflows := seedPipelineBatch(t, s, int64(i+1), model.StatusCreated)
		wg.Go(func() {
			p.Status = model.StatusPending
			if err := s.SavePipelineCreation(p, configs, workflows); err != nil {
				errs <- err
				return
			}
			wf := workflows[0]
			p.Status, p.Started = model.StatusRunning, 100
			wf.State, wf.Started = model.StatusRunning, p.Started
			errs <- s.UpdatePipelineAndWorkflow(p, wf)
		})
	}
	wg.Wait()
	for range pipelines {
		require.NoError(t, <-errs)
	}
	for i := range pipelines {
		p, err := s.GetPipelineNumber(&model.Repo{ID: 2}, int64(i+1))
		require.NoError(t, err)
		require.Equal(t, model.StatusRunning, p.Status)
		rows, err := s.WorkflowGetTree(p)
		require.NoError(t, err)
		require.Len(t, rows, 2)
		require.Equal(t, model.StatusRunning, rows[0].State)
		require.Equal(t, p.Started, rows[0].Started)
		require.Equal(t, model.StatusPending, rows[1].State)
	}
}
