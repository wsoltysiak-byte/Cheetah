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

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pipeline_errors "github.com/wsoltysiak-byte/cheetah/v3/pipeline/errors"
	"github.com/wsoltysiak-byte/cheetah/v3/server"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store"
	store_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/store/mocks"
)

func requestPipelineResult(ctx context.Context, _store store.Store, repo *model.Repo, query string) *httptest.ResponseRecorder {
	router := gin.New()
	router.GET("/api/repos/:repo_id/pipelines/:pipeline_number/result", func(c *gin.Context) {
		c.Set("repo", repo)
		store.ToContext(c, _store)
	}, GetPipelineResult)

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/repos/7/pipelines/3/result"+query, nil)
	router.ServeHTTP(w, req)
	return w
}

func TestGetPipelineResult(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rootPath := server.Config.Server.RootPath
	server.Config.Server.RootPath = "/ci"
	t.Cleanup(func() { server.Config.Server.RootPath = rootPath })

	repo := &model.Repo{ID: 7, FullName: "org/repo", CancelPreviousPipelineEvents: []model.WebhookEvent{model.EventPush, model.EventPull}}
	pl := &model.Pipeline{
		ID: 22, RepoID: 7, Number: 3, Event: model.EventPush, Status: model.StatusSuccess,
		Commit: "abcdef", Branch: "main", Ref: "refs/heads/main", Created: 100, Started: 101, Finished: 110,
		Errors: []*pipeline_errors.PipelineError{{Type: pipeline_errors.PipelineErrorTypeLinter, Message: "warning", IsWarning: true}},
	}
	workflows := []*model.Workflow{
		{
			ID: 231, PID: 5, Name: "build.yml", State: model.StatusSuccess,
			Children: []*model.Step{{
				ID: 552, PID: 6, PPID: 5, Name: "build", UUID: "internal-uuid", State: model.StatusSuccess,
				Started: 104, Finished: 110,
			}},
		},
		{ID: 232, PID: 7, Name: "deploy.yml", State: model.StatusSkipped},
	}
	_store := store_mocks.NewMockStore(t)
	_store.EXPECT().GetPipelineNumber(repo, pl.Number).Return(pl, nil).Once()
	_store.EXPECT().WorkflowGetTree(pl).Return(workflows, nil)

	w := requestPipelineResult(t.Context(), _store, repo, "")
	require.Equal(t, http.StatusOK, w.Code)
	const step = `{"id":552,"pid":6,"ppid":5,"workflow_id":231,"name":"build","state":"success","exit_code":0,"error":"",
		"started":104,"finished":110,"duration_ms":6000,"log_url":"/ci/api/repos/7/logs/3/552"}`
	assert.JSONEq(t, `{
		"repo_id":7,"repo_full_name":"org/repo","pipeline_id":22,"pipeline_number":3,"commit":"abcdef","branch":"main",
		"ref":"refs/heads/main","event":"push","status":"success","created":100,"started":101,"finished":110,"duration_ms":9000,
		"cancel_previous_pipeline_events":["push","pull_request"],
		"errors":[{"type":"linter","message":"warning","is_warning":true,"data":null}],"failing_steps":[],
		"workflows":[{"id":231,"pid":5,"name":"build.yml","state":"success","error":"","steps":[`+step+`]},
			{"id":232,"pid":7,"name":"deploy.yml","state":"skipped","error":"","steps":[]}],
		"steps":[`+step+`]
	}`, w.Body.String())
}

func TestGetPipelineResultClassification(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &model.Repo{ID: 7}
	failedWorkflow := func(runtimeError string, steps ...*model.Step) []*model.Workflow {
		return []*model.Workflow{{State: model.StatusFailure, Error: runtimeError, Children: steps}}
	}
	for _, tc := range []struct {
		name         string
		status       model.StatusValue
		errors       []*pipeline_errors.PipelineError
		cancelInfo   *model.CancelInfo
		workflows    []*model.Workflow
		class        string
		failingSteps []string
	}{
		{
			name: "invalid configuration", status: model.StatusError, class: "config_error",
			errors: []*pipeline_errors.PipelineError{{Type: pipeline_errors.PipelineErrorTypeCompiler, Message: "duplicate step name"}},
		},
		{
			name: "invalid syntax", status: model.StatusError, class: "config_error",
			errors: []*pipeline_errors.PipelineError{{Type: pipeline_errors.PipelineErrorTypeLinter, Message: "invalid field"}},
		},
		{
			name: "clone type despite renamed step", status: model.StatusFailure, class: "clone_failed",
			workflows:    failedWorkflow("", &model.Step{Name: "checkout", State: model.StatusFailure, Type: model.StepTypeClone, ExitCode: 1}),
			failingSteps: []string{"checkout"},
		},
		{
			name: "ordinary step named clone and exit 124", status: model.StatusFailure, class: "step_failed",
			workflows: failedWorkflow("",
				&model.Step{Name: "clone", State: model.StatusFailure, Type: model.StepTypeCommands, ExitCode: 124},
				&model.Step{Name: "cleanup", State: model.StatusKilled},
			),
			failingSteps: []string{"clone"},
		},
		{
			name: "agent deadline", status: model.StatusFailure, class: "timeout",
			workflows: failedWorkflow(context.DeadlineExceeded.Error()),
		},
		{
			name: "backend error starting clone", status: model.StatusFailure, class: "infra_error",
			workflows:    failedWorkflow("could not start container", &model.Step{Name: "checkout", State: model.StatusFailure, Type: model.StepTypeClone}),
			failingSteps: []string{"checkout"},
		},
		{
			name: "generic error with config warning", status: model.StatusError, class: "infra_error",
			errors: []*pipeline_errors.PipelineError{
				{Type: pipeline_errors.PipelineErrorTypeLinter, IsWarning: true, Message: "lint warning"},
				{Type: pipeline_errors.PipelineErrorTypeGeneric, Message: "could not load configuration"},
			},
		},
		{
			name: "superseded", status: model.StatusCanceled, class: "canceled",
			cancelInfo: &model.CancelInfo{SupersededBy: 4},
		},
		{
			name: "manually stopped", status: model.StatusKilled, class: "canceled",
			cancelInfo: &model.CancelInfo{CanceledByUser: "octocat"},
		},
		{
			name: "killed at the workflow timeout", status: model.StatusKilled, class: "timeout",
			workflows: []*model.Workflow{{State: model.StatusKilled, Started: 1000, Finished: 1000 + 60*60}},
		},
		{
			name: "manually stopped at the workflow timeout", status: model.StatusKilled, class: "canceled",
			cancelInfo: &model.CancelInfo{CanceledByUser: "octocat"},
			workflows:  []*model.Workflow{{State: model.StatusKilled, Started: 1000, Finished: 1000 + 60*60}},
		},
		{
			name: "killed before the workflow timeout", status: model.StatusKilled, class: "canceled",
			workflows: []*model.Workflow{{State: model.StatusKilled, Started: 1000, Finished: 1000 + 60*60 - 1}},
		},
		{name: "awaiting approval", status: model.StatusBlocked},
		{name: "declined", status: model.StatusDeclined},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pl := &model.Pipeline{ID: 22, Number: 3, Status: tc.status, Errors: tc.errors, CancelInfo: tc.cancelInfo}
			_store := store_mocks.NewMockStore(t)
			_store.EXPECT().GetPipelineNumber(repo, pl.Number).Return(pl, nil).Once()
			_store.EXPECT().WorkflowGetTree(pl).Return(tc.workflows, nil)

			// All these statuses should return immediately even with a wait.
			w := requestPipelineResult(t.Context(), _store, repo, "?wait=120")
			require.Equal(t, http.StatusOK, w.Code)
			var body map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			if tc.class == "" {
				assert.NotContains(t, body, "failure_classification")
			} else {
				assert.JSONEq(t, `"`+tc.class+`"`, string(body["failure_classification"]))
			}
			if tc.cancelInfo != nil && tc.cancelInfo.SupersededBy != 0 {
				assert.JSONEq(t, "4", string(body["superseded_by"]))
			} else {
				assert.NotContains(t, body, "superseded_by")
			}
			if tc.failingSteps == nil {
				assert.JSONEq(t, `[]`, string(body["failing_steps"]))
			} else {
				var failingSteps []string
				require.NoError(t, json.Unmarshal(body["failing_steps"], &failingSteps))
				assert.Equal(t, tc.failingSteps, failingSteps)
			}
		})
	}
}

func TestGetPipelineResultWait(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name        string
		query       string
		finishAfter time.Duration
		cancelAfter time.Duration
		wantTime    time.Duration
		wantStatus  model.StatusValue
	}{
		{
			name: "return as soon as the pipeline finishes", query: "?wait=2", finishAfter: 300 * time.Millisecond,
			wantTime: 500 * time.Millisecond, wantStatus: model.StatusSuccess,
		},
		{
			name: "return latest state when wait expires", query: "?wait=1", wantTime: time.Second, wantStatus: model.StatusRunning,
		},
		{
			name: "clamp a large wait", query: "?wait=999999999999999999999999999999", wantTime: 120 * time.Second, wantStatus: model.StatusRunning,
		},
		{
			name: "stop waiting when request is canceled", query: "?wait=120", cancelAfter: 125 * time.Millisecond,
			wantTime: 125 * time.Millisecond, wantStatus: model.StatusPending,
		},
		{
			name: "zero seconds does not wait", query: "?wait=0", wantStatus: model.StatusPending,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				begin := time.Now()
				ctx := t.Context()
				if tc.cancelAfter > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, tc.cancelAfter)
					defer cancel()
				}

				repo := &model.Repo{ID: 7}
				pending := &model.Pipeline{ID: 22, Number: 3, Status: model.StatusPending}
				running := &model.Pipeline{ID: 22, Number: 3, Status: model.StatusRunning, Started: 100}
				success := &model.Pipeline{ID: 22, Number: 3, Status: model.StatusSuccess, Started: 100, Finished: 102}
				_store := store_mocks.NewMockStore(t)
				_store.EXPECT().GetPipelineNumber(repo, pending.Number).RunAndReturn(func(_ *model.Repo, _ int64) (*model.Pipeline, error) {
					elapsed := time.Since(begin)
					switch {
					case tc.finishAfter > 0 && elapsed >= tc.finishAfter:
						return success, nil
					case elapsed >= 150*time.Millisecond:
						return running, nil
					default:
						return pending, nil
					}
				})
				_store.EXPECT().WorkflowGetTree(pending).Return(nil, nil).Maybe()
				_store.EXPECT().WorkflowGetTree(running).Return(nil, nil).Maybe()
				_store.EXPECT().WorkflowGetTree(success).Return(nil, nil).Maybe()

				w := requestPipelineResult(ctx, _store, repo, tc.query)
				require.Equal(t, http.StatusOK, w.Code)
				var result pipelineResult
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
				assert.Equal(t, tc.wantStatus, result.Status)
				assert.Equal(t, tc.wantTime, time.Since(begin))
				if tc.wantStatus == model.StatusRunning {
					assert.EqualValues(t, 100, result.Started)
					assert.Zero(t, result.Finished)
					assert.Zero(t, result.DurationMS)
					assert.NotContains(t, w.Body.String(), `"failure_classification"`)
				}
			})
		})
	}
}

func TestGetPipelineResultInvalidWait(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, query := range []string{"?wait=", "?wait=-1", "?wait=1.5", "?wait=2&wait=3", "?wait=9999999999999999999999s"} {
		t.Run(query, func(t *testing.T) {
			w := requestPipelineResult(t.Context(), nil, &model.Repo{ID: 7}, query)
			assert.Equal(t, http.StatusBadRequest, w.Code)
		})
	}
}
