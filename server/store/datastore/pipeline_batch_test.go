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

package datastore

import (
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
)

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
		{PipelineID: pipeline.ID, PID: 1, Name: "build", State: workflowState, AgentID: 15,
			Children: []*model.Step{{PipelineID: pipeline.ID, PID: 3, PPID: 1, Name: "compile", UUID: "compile", State: workflowState}}},
		{PipelineID: pipeline.ID, PID: 2, Name: "test", State: workflowState, DependsOn: []string{"build"},
			Children: []*model.Step{{PipelineID: pipeline.ID, PID: 4, PPID: 2, Name: "check", UUID: "check", State: workflowState}}},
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
