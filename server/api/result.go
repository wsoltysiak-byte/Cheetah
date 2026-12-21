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
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/errors"
	"github.com/wsoltysiak-byte/cheetah/v3/server"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/router/middleware/session"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store"
)

const (
	pipelineResultMaxWaitSeconds = 120
	pipelineResultPollInterval   = 250 * time.Millisecond
)

type pipelineResult struct {
	RepoID                       int64                    `json:"repo_id"`
	RepoFullName                 string                   `json:"repo_full_name"`
	PipelineID                   int64                    `json:"pipeline_id"`
	PipelineNumber               int64                    `json:"pipeline_number"`
	Commit                       string                   `json:"commit"`
	Branch                       string                   `json:"branch"`
	Ref                          string                   `json:"ref"`
	Event                        model.WebhookEvent       `json:"event"`
	Status                       model.StatusValue        `json:"status"`
	FailureClassification        string                   `enums:"config_error,clone_failed,step_failed,canceled,timeout,infra_error" json:"failure_classification,omitempty"`
	Created                      int64                    `json:"created"`
	Started                      int64                    `json:"started"`
	Finished                     int64                    `json:"finished"`
	DurationMS                   int64                    `json:"duration_ms"`
	SupersededBy                 int64                    `json:"superseded_by,omitempty"`
	CancelPreviousPipelineEvents []model.WebhookEvent     `json:"cancel_previous_pipeline_events"`
	Errors                       []*errors.PipelineError  `json:"errors"`
	FailingSteps                 []string                 `json:"failing_steps"`
	Workflows                    []pipelineResultWorkflow `json:"workflows"`
	Steps                        []pipelineResultStep     `json:"steps"`
} //	@name	PipelineResult

type pipelineResultWorkflow struct {
	ID    int64                `json:"id"`
	PID   int                  `json:"pid"`
	Name  string               `json:"name"`
	State model.StatusValue    `json:"state"`
	Error string               `json:"error"`
	Steps []pipelineResultStep `json:"steps"`
} //	@name	PipelineResultWorkflow

type pipelineResultStep struct {
	ID         int64             `json:"id"`
	PID        int               `json:"pid"`
	PPID       int               `json:"ppid"`
	WorkflowID int64             `json:"workflow_id"`
	Name       string            `json:"name"`
	State      model.StatusValue `json:"state"`
	ExitCode   int               `json:"exit_code"`
	Error      string            `json:"error"`
	Started    int64             `json:"started"`
	Finished   int64             `json:"finished"`
	DurationMS int64             `json:"duration_ms"`
	LogURL     string            `json:"log_url"`
} //	@name	PipelineResultStep

// GetPipelineResult
//
//	@Summary		Get a structured pipeline result
//	@Description	Returns the current result, optionally waiting for completion or for the pipeline to become blocked on approval.
//	@Router			/repos/{repo_id}/pipelines/{pipeline_number}/result [get]
//	@Produce		json
//	@Success		200	{object}	pipelineResult
//	@Tags			Pipelines
//	@Param			Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param			repo_id			path	int		true	"the repository id"
//	@Param			pipeline_number	path	int		true	"the number of the pipeline"
//	@Param			wait			query	int		false	"seconds to wait for a result, clamped to 120"	minimum(0)
//	@Failure		400				"invalid pipeline number or wait"
//	@Failure		404				"pipeline not found"
func GetPipelineResult(c *gin.Context) {
	number, err := strconv.ParseInt(c.Param("pipeline_number"), 10, 64)
	if err != nil {
		_ = c.AbortWithError(http.StatusBadRequest, err)
		return
	}

	var wait time.Duration
	if values, ok := c.GetQueryArray("wait"); ok {
		var valid bool
		if len(values) == 1 {
			wait, valid = parsePipelineResultWait(values[0])
		}
		if !valid {
			c.String(http.StatusBadRequest, "wait must be a nonnegative integer")
			return
		}
	}

	repo := session.Repo(c)
	_store := store.FromContext(c)
	pl, err := _store.GetPipelineNumber(repo, number)
	if err != nil {
		handleDBError(c, err)
		return
	}
	pl, err = waitForPipelineResult(c.Request.Context(), _store, repo, pl, wait)
	if err != nil {
		handleDBError(c, err)
		return
	}

	workflows, err := _store.WorkflowGetTree(pl)
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}
	c.JSON(http.StatusOK, buildPipelineResult(repo, pl, workflows))
}

func parsePipelineResultWait(value string) (time.Duration, bool) {
	if value == "" {
		return 0, false
	}
	seconds := 0
	for i := range len(value) {
		digit := value[i]
		if digit < '0' || digit > '9' {
			return 0, false
		}
		// Saturate while validating the whole value, even if it exceeds an int.
		seconds = min(seconds*10+int(digit-'0'), pipelineResultMaxWaitSeconds)
	}
	return time.Duration(seconds) * time.Second, true
}

func pipelineResultReady(status model.StatusValue) bool {
	switch status {
	case model.StatusSuccess, model.StatusFailure, model.StatusKilled, model.StatusCanceled,
		model.StatusError, model.StatusBlocked, model.StatusDeclined, model.StatusSkipped:
		return true
	default:
		return false
	}
}

func waitForPipelineResult(ctx context.Context, _store store.Store, repo *model.Repo, pl *model.Pipeline, wait time.Duration) (*model.Pipeline, error) {
	if wait == 0 || pipelineResultReady(pl.Status) || ctx.Err() != nil {
		return pl, nil
	}

	deadline := time.Now().Add(wait)
	timer := time.NewTimer(min(wait, pipelineResultPollInterval))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return pl, nil
		case <-timer.C:
			if ctx.Err() != nil {
				return pl, nil
			}
		}

		current, err := _store.GetPipelineNumber(repo, pl.Number)
		if err != nil {
			return nil, err
		}
		pl = current
		remaining := time.Until(deadline)
		if remaining <= 0 || pipelineResultReady(pl.Status) {
			return pl, nil
		}
		timer.Reset(min(remaining, pipelineResultPollInterval))
	}
}

func buildPipelineResult(repo *model.Repo, pl *model.Pipeline, workflows []*model.Workflow) pipelineResult {
	stepCount := 0
	for _, workflow := range workflows {
		stepCount += len(workflow.Children)
	}
	result := pipelineResult{
		RepoID:                       repo.ID,
		RepoFullName:                 repo.FullName,
		PipelineID:                   pl.ID,
		PipelineNumber:               pl.Number,
		Commit:                       pl.Commit,
		Branch:                       pl.Branch,
		Ref:                          pl.Ref,
		Event:                        pl.Event,
		Status:                       pl.Status,
		FailureClassification:        classifyPipelineFailure(repo, pl, workflows),
		Created:                      pl.Created,
		Started:                      pl.Started,
		Finished:                     pl.Finished,
		DurationMS:                   resultDurationMS(pl.Started, pl.Finished),
		CancelPreviousPipelineEvents: repo.CancelPreviousPipelineEvents,
		Errors:                       pl.Errors,
		FailingSteps:                 []string{},
		Workflows:                    make([]pipelineResultWorkflow, 0, len(workflows)),
		Steps:                        make([]pipelineResultStep, 0, stepCount),
	}
	if pl.CancelInfo != nil {
		result.SupersededBy = pl.CancelInfo.SupersededBy
	}
	if result.Errors == nil {
		result.Errors = []*errors.PipelineError{}
	}
	if result.CancelPreviousPipelineEvents == nil {
		result.CancelPreviousPipelineEvents = []model.WebhookEvent{}
	}

	var logPrefix string
	if stepCount > 0 {
		logPrefix = fmt.Sprintf("%s/api/repos/%d/logs/%d/", server.Config.Server.RootPath, repo.ID, pl.Number)
	}
	for _, workflow := range workflows {
		firstStep := len(result.Steps)
		for _, step := range workflow.Children {
			result.Steps = append(result.Steps, pipelineResultStep{
				ID:         step.ID,
				PID:        step.PID,
				PPID:       step.PPID,
				WorkflowID: workflow.ID,
				Name:       step.Name,
				State:      step.State,
				ExitCode:   step.ExitCode,
				Error:      step.Error,
				Started:    step.Started,
				Finished:   step.Finished,
				DurationMS: resultDurationMS(step.Started, step.Finished),
				LogURL:     logPrefix + strconv.FormatInt(step.ID, 10),
			})
			if resultStepFailed(step) {
				result.FailingSteps = append(result.FailingSteps, step.Name)
			}
		}
		result.Workflows = append(result.Workflows, pipelineResultWorkflow{
			ID: workflow.ID, PID: workflow.PID, Name: workflow.Name, State: workflow.State, Error: workflow.Error,
			Steps: result.Steps[firstStep:len(result.Steps):len(result.Steps)],
		})
	}
	return result
}

func resultDurationMS(started, finished int64) int64 {
	if started <= 0 || finished <= started {
		return 0
	}
	return (finished - started) * int64(time.Second/time.Millisecond) // persisted timestamps are Unix seconds
}

func resultStepFailed(step *model.Step) bool {
	return step.State == model.StatusFailure || step.State == model.StatusError
}

// defaultWorkflowTimeoutMinutes is the timeout agents apply when a repo has none.
const defaultWorkflowTimeoutMinutes = 60

func classifyPipelineFailure(repo *model.Repo, pl *model.Pipeline, workflows []*model.Workflow) string {
	switch pl.Status {
	case model.StatusKilled, model.StatusCanceled:
		if killedAtWorkflowTimeout(repo, pl, workflows) {
			return "timeout"
		}
		return "canceled"
	case model.StatusError, model.StatusFailure:
	default:
		return ""
	}

	deadlineError := context.DeadlineExceeded.Error()
	for _, err := range pl.Errors {
		if err == nil || err.IsWarning {
			continue
		}
		switch err.Type {
		case errors.PipelineErrorTypeLinter, errors.PipelineErrorTypeCompiler:
			return "config_error"
		case errors.PipelineErrorTypeGeneric:
			if err.Message == deadlineError {
				return "timeout"
			}
		}
	}

	classification := "infra_error"
	for _, workflow := range workflows {
		if !workflow.Failing() || workflow.State == model.StatusKilled {
			continue
		}
		// The model has no dedicated timeout reason. Only a persisted deadline
		// error identifies one; some agent deadlines surface only as canceled.
		if workflow.Error == deadlineError {
			return "timeout"
		}
		for _, step := range workflow.Children {
			if !resultStepFailed(step) || step.Failure == model.FailureIgnore {
				continue
			}
			if step.Error == deadlineError {
				return "timeout"
			}
			// The agent reports step exit failures via step state, rather than
			// setting a workflow-level runtime error.
			if workflow.Error != "" || pl.Status == model.StatusError || step.State != model.StatusFailure {
				continue
			}
			if step.Type == model.StepTypeClone {
				classification = "clone_failed"
			} else if classification == "infra_error" {
				classification = "step_failed"
			}
		}
	}
	return classification
}

// killedAtWorkflowTimeout reports whether nobody canceled the pipeline and a
// killed workflow ran for the repo timeout: agents stop a workflow at its
// deadline the same way they stop a canceled one.
func killedAtWorkflowTimeout(repo *model.Repo, pl *model.Pipeline, workflows []*model.Workflow) bool {
	if pl.CancelInfo != nil && *pl.CancelInfo != (model.CancelInfo{}) {
		return false
	}
	timeout := repo.Timeout
	if timeout <= 0 {
		timeout = defaultWorkflowTimeoutMinutes
	}
	for _, workflow := range workflows {
		if workflow.State == model.StatusKilled && workflow.Started > 0 &&
			workflow.Finished-workflow.Started >= timeout*int64(time.Minute/time.Second) {
			return true
		}
	}
	return false
}
