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

package local

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wsoltysiak-byte/cheetah/v3/bench/rest"
	pipeline_errors "github.com/wsoltysiak-byte/cheetah/v3/pipeline/errors"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/selective"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
)

func TestE2ECICDLoop(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	t.Cleanup(cancel)
	srv, err := start(ctx, Options{Dir: t.TempDir()}, true, fixtureGoBuildCache(t))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, srv.Close()) })

	const triggerBody = `{"branch":"main"}`
	repoA := srv.RepoIDs["a"]
	pipelinesA := fmt.Sprintf("/api/repos/%d/pipelines", repoA)
	var successNumber int64
	var readToken string
	t.Run("ScopedAgentTokenAndIdempotency", func(t *testing.T) {
		admin := e2eAPI{t, ctx, srv.URL, srv.Token}
		mint := func(scopes string) string {
			body := fmt.Sprintf(`{"name":"e2e","repos":[%d],"scopes":%s,"expires_at":%d}`,
				repoA, scopes, time.Now().Add(time.Hour).Unix())
			credential := e2eJSON[struct{ Token string }](t, admin.expect(http.StatusCreated, http.MethodPost, "/api/user/agent-tokens", body))
			require.NotEmpty(t, credential.Token)
			return credential.Token
		}
		scoped := admin
		scoped.token = mint(`["trigger","read"]`)
		const key = "e2e-trigger-replay"
		code, _, body := scoped.request(http.MethodPost, pipelinesA, triggerBody, key)
		require.Contains(t, []int{http.StatusOK, http.StatusCreated}, code, "%s", body)
		first := e2eJSON[model.Pipeline](t, body)
		require.Positive(t, first.ID)
		require.Positive(t, first.Number)

		code, _, body = scoped.request(http.MethodPost, pipelinesA, triggerBody, key)
		require.Contains(t, []int{http.StatusOK, http.StatusCreated}, code, "%s", body)
		replay := e2eJSON[model.Pipeline](t, body)
		require.Equal(t, first.ID, replay.ID)
		require.Equal(t, first.Number, replay.Number)

		scoped.token = mint(`["read"]`)
		code, _, body = scoped.request(http.MethodPost, pipelinesA, triggerBody, "")
		require.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, code, "%s", body)
		list := e2eJSON[[]model.Pipeline](t, scoped.expect(http.StatusOK, http.MethodGet, pipelinesA, ""))
		require.Len(t, list, 1, "the replay and rejected trigger must not create pipelines")
		require.Equal(t, first.ID, list[0].ID)
		successNumber, readToken = first.Number, scoped.token
	})

	t.Run("FullExecutionImmediateLogsAndStructuredJSON", func(t *testing.T) {
		admin := e2eAPI{t, ctx, srv.URL, srv.Token}
		reader := admin
		number := successNumber
		if number == 0 { // Also allow this subtest to run by itself.
			p := e2eJSON[model.Pipeline](t, admin.expect(http.StatusOK, http.MethodPost, pipelinesA, triggerBody))
			number = p.Number
		} else {
			reader.token = readToken
		}
		require.Equal(t, model.StatusSuccess, reader.wait(repoA, number).Status)

		repoFail := srv.RepoIDs["c-fail"]
		path := fmt.Sprintf("/api/repos/%d/pipelines", repoFail)
		triggered := e2eJSON[model.Pipeline](t, admin.expect(http.StatusOK, http.MethodPost, path,
			`{"branch":"main","variables":{"BENCH_FAIL":"1"}}`))
		failed := admin.wait(repoFail, triggered.Number)
		require.Equal(t, model.StatusFailure, failed.Status)
		require.Len(t, failed.Workflows, 1)
		var failedStep *model.Step
		for _, step := range failed.Workflows[0].Children {
			if step.Name == "test" {
				failedStep = step
				break
			}
		}
		require.NotNil(t, failedStep, "terminal pipeline must include the test step")

		// The first request after observing terminal status must already have the
		// last log line, not just the command that would print it.
		logPath := fmt.Sprintf("/api/repos/%d/logs/%d/%d", repoFail, failed.Number, failedStep.ID)
		code, headers, logs := admin.request(http.MethodGet, logPath+"?tail=1&format=text", "", "")
		require.Equal(t, http.StatusOK, code, "%s", logs)
		require.Equal(t, "1", headers.Get("X-Log-Returned-Lines"))
		require.Equal(t, "true", headers.Get("X-Log-Truncated"))
		require.Equal(t, "BENCH_FAILURE: deliberate pipeline C failure", strings.TrimSpace(string(logs)))

		resultPath := fmt.Sprintf("%s/%d/result", path, failed.Number)
		result := e2eJSON[e2eResult](t, admin.expect(http.StatusOK, http.MethodGet, resultPath, ""))
		require.Equal(t, triggered.Number, result.Number)
		require.Equal(t, model.StatusFailure, result.Status)
		require.Equal(t, "step_failed", result.FailureClassification)
		require.Positive(t, result.Created)
		require.GreaterOrEqual(t, result.Started, result.Created)
		require.GreaterOrEqual(t, result.Finished, result.Started)
		require.Len(t, result.Workflows, 1)
		workflow := result.Workflows[0]
		require.Equal(t, failed.Workflows[0].ID, workflow.ID)
		require.Equal(t, model.StatusFailure, workflow.State)
		var step e2eResultStep
		for _, candidate := range result.Steps {
			if candidate.ID == failedStep.ID {
				step = candidate
				break
			}
		}
		require.Equal(t, "test", step.Name)
		require.Equal(t, workflow.ID, step.WorkflowID)
		require.Equal(t, model.StatusFailure, step.State)
		require.Equal(t, 1, step.ExitCode)
		require.GreaterOrEqual(t, step.Started, result.Started)
		require.GreaterOrEqual(t, step.Finished, step.Started)
		require.LessOrEqual(t, step.Finished, result.Finished)
		require.Equal(t, logPath, step.LogURL)
		require.Contains(t, workflow.Steps, step)

		// A script exit is represented by exit_code and logs, not a pipeline
		// error message. Exercise that JSON field with a real planning failure.
		badPath := fmt.Sprintf("/api/repos/%d/pipelines", srv.RepoIDs["c"])
		badTrigger := e2eJSON[model.Pipeline](t, admin.expect(http.StatusOK, http.MethodPost, badPath,
			`{"branch":"main","workflow":"missing.yml"}`))
		badResultPath := fmt.Sprintf("%s/%d/result", badPath, badTrigger.Number)
		bad := e2eJSON[e2eResult](t, admin.expect(http.StatusOK, http.MethodGet, badResultPath, ""))
		require.Equal(t, model.StatusError, bad.Status)
		require.Len(t, bad.Errors, 1)
		require.Equal(t, "selected workflow 'missing.yml' does not exist", bad.Errors[0].Message)
	})

	t.Run("CancelObsolete", func(t *testing.T) {
		admin := e2eAPI{t, ctx, srv.URL, srv.Token}
		repoPath := fmt.Sprintf("/api/repos/%d", repoA)
		admin.expect(http.StatusOK, http.MethodPatch, repoPath, `{"cancel_previous_pipeline_events":["manual"]}`)

		// Keep the older run pending in the real queue so the agent cannot
		// finish it between POSTs, independent of host speed.
		admin.expect(http.StatusNoContent, http.MethodPost, "/api/queue/pause", "")
		older := e2eJSON[model.Pipeline](t, admin.expect(http.StatusOK, http.MethodPost, pipelinesA, triggerBody))
		newer := e2eJSON[model.Pipeline](t, admin.expect(http.StatusOK, http.MethodPost, pipelinesA, triggerBody))
		admin.expect(http.StatusNoContent, http.MethodPost, "/api/queue/resume", "")
		require.Equal(t, model.StatusPending, older.Status)
		require.Greater(t, newer.Number, older.Number)

		obsolete := admin.wait(repoA, older.Number)
		require.Contains(t, []model.StatusValue{model.StatusCanceled, model.StatusKilled}, obsolete.Status)
		require.NotNil(t, obsolete.CancelInfo)
		require.Equal(t, newer.Number, obsolete.CancelInfo.SupersededBy)
		require.Equal(t, model.StatusSuccess, admin.wait(repoA, newer.Number).Status)
	})

	t.Run("SelectiveTestPlanning", testE2ESelectivePlanning)
}

type e2eResult struct {
	Number                int64                           `json:"pipeline_number"`
	Status                model.StatusValue               `json:"status"`
	FailureClassification string                          `json:"failure_classification"`
	Created               int64                           `json:"created"`
	Started               int64                           `json:"started"`
	Finished              int64                           `json:"finished"`
	Errors                []pipeline_errors.PipelineError `json:"errors"`
	Steps                 []e2eResultStep                 `json:"steps"`
	Workflows             []struct {
		ID    int64             `json:"id"`
		State model.StatusValue `json:"state"`
		Steps []e2eResultStep   `json:"steps"`
	} `json:"workflows"`
}

type e2eResultStep struct {
	ID         int64             `json:"id"`
	WorkflowID int64             `json:"workflow_id"`
	Name       string            `json:"name"`
	State      model.StatusValue `json:"state"`
	ExitCode   int               `json:"exit_code"`
	Started    int64             `json:"started"`
	Finished   int64             `json:"finished"`
	LogURL     string            `json:"log_url"`
}

type e2eAPI struct {
	t           *testing.T
	ctx         context.Context
	base, token string
}

func (a e2eAPI) request(method, path, body, key string) (int, http.Header, []byte) {
	a.t.Helper()
	req, err := http.NewRequestWithContext(a.ctx, method, a.base+path, strings.NewReader(body))
	require.NoError(a.t, err)
	req.Header.Set("Authorization", "Bearer "+a.token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(a.t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	require.NoError(a.t, err)
	return resp.StatusCode, resp.Header, data
}

func (a e2eAPI) expect(want int, method, path, body string) []byte {
	a.t.Helper()
	code, _, data := a.request(method, path, body, "")
	require.Equal(a.t, want, code, "%s %s: %s", method, path, data)
	return data
}

func (a e2eAPI) wait(repo, number int64) *model.Pipeline {
	a.t.Helper()
	client, err := rest.New(a.base, a.token)
	require.NoError(a.t, err)
	p, err := client.Wait(a.ctx, &rest.Stats{}, repo, number, 20*time.Millisecond)
	require.NoError(a.t, err, "waiting for repo %d pipeline %d", repo, number)
	return p
}

func e2eJSON[T any](t *testing.T, body []byte) T {
	t.Helper()
	var result T
	require.NoError(t, json.Unmarshal(body, &result))
	return result
}

func testE2ESelectivePlanning(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
	write := func(path, body string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(root, path), []byte(body), 0o644))
	}
	const goMod = "module example.org/e2e\n\ngo 1.25.0\n"
	git("init", "--template=")
	write("go.mod", goMod)
	for _, pkg := range []string{"alpha", "beta"} {
		require.NoError(t, os.Mkdir(filepath.Join(root, pkg), 0o755))
		write(pkg+"/value.go", "package "+pkg+"\n\nfunc Value() int { return 1 }\n")
		write(pkg+"/value_test.go", "package "+pkg+`

import "testing"

func TestValue(t *testing.T) {
	if Value() < 1 {
		t.Fatal("Value must be positive")
	}
}
`)
	}
	git("add", "--", ".")
	git("-c", "user.name=Cheetah E2E", "-c", "user.email=e2e@example.org", "commit", "-m", "Add two Go packages")

	write("alpha/value.go", "package alpha\n\nfunc Value() int { return 2 }\n")
	opts := selective.Options{Enabled: true, RepoRoot: root, BaseRef: "HEAD", HeadRef: "WORKTREE"}
	plan := selective.Select(t.Context(), opts)
	require.False(t, plan.FullSuite, plan.FallbackReason)
	require.Equal(t, 2, plan.TotalPackages)
	require.Equal(t, []string{"./alpha"}, plan.Packages)

	write("go.mod", goMod+"\n// Module metadata changed.\n")
	plan = selective.Select(t.Context(), opts)
	require.True(t, plan.FullSuite)
	require.Equal(t, []string{"./..."}, plan.Packages)
	require.Contains(t, plan.FallbackReason, "go.mod")
}
