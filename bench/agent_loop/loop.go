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

// Package agentloop measures the public API operations needed to diagnose a failure.
package agentloop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/wsoltysiak-byte/cheetah/v3/bench/pipelines"
	"github.com/wsoltysiak-byte/cheetah/v3/bench/rest"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
)

const logTimeout = 30 * time.Second

var errMarkerMissing = errors.New("log does not contain the deliberate failure marker")

type Result struct {
	PipelineID     int64   `json:"pipeline_id"`
	PipelineNumber int64   `json:"pipeline_number"`
	Step           string  `json:"failing_step"`
	Error          string  `json:"error"`
	ExitCode       int     `json:"exit_code"`
	Base64JSON     bool    `json:"base64_json"`
	LogFetches     int     `json:"log_fetches"`
	LogBytes       int     `json:"final_log_body_bytes"`
	FinishSource   string  `json:"finish_source"`
	FinishToReadMS float64 `json:"finish_to_read_ms"`
	TotalMS        float64 `json:"total_ms"`
	rest.Stats
}

// SinceFinish measures time since a local server's terminal persistence event on
// the same monotonic clock. A nil callback uses the API's Unix-second timestamp.
type SinceFinish func(pipelineID int64) (time.Duration, error)

func Run(ctx context.Context, client *rest.Client, repo int64, branch string, poll time.Duration, sinceFinish SinceFinish) (Result, error) {
	var result Result
	started := time.Now()
	triggered, err := client.Trigger(ctx, &result.Stats, repo, branch, map[string]string{"BENCH_FAIL": "1"})
	if err != nil {
		return result, err
	}
	p, err := client.Wait(ctx, &result.Stats, repo, triggered.Number, poll)
	if err != nil {
		return result, err
	}
	if p.Status != model.StatusFailure {
		return result, fmt.Errorf("pipeline C %d: wanted failure, got %q", p.Number, p.Status)
	}
	step := failingStep(p)
	if step == nil {
		return result, fmt.Errorf("pipeline C %d: no failing step", p.Number)
	}
	// Agents batch log uploads, so a finished run's log can still be incomplete;
	// a polling agent retries until the failure is readable.
	logCtx, cancel := context.WithTimeout(ctx, logTimeout)
	defer cancel()
	for {
		result.LogFetches++
		raw, err := client.Logs(logCtx, &result.Stats, repo, p.Number, step.ID)
		if err != nil {
			return result, err
		}
		result.Error, result.Base64JSON, err = extract(raw)
		if err == nil {
			result.LogBytes = len(raw)
			break
		}
		if !errors.Is(err, errMarkerMissing) {
			return result, fmt.Errorf("pipeline C %d, step %q: %w", p.Number, step.Name, err)
		}
		select {
		case <-logCtx.Done():
			return result, fmt.Errorf("pipeline C %d, step %q: %w after %d fetches", p.Number, step.Name, err, result.LogFetches)
		case <-time.After(poll):
		}
	}
	readable := time.Now()
	var age time.Duration
	if sinceFinish != nil {
		age, err = sinceFinish(p.ID)
		if err != nil {
			return result, err
		}
		result.FinishSource = "local monotonic run_finish"
	} else {
		if p.Finished <= 0 {
			return result, fmt.Errorf("pipeline C %d: API returned no finish timestamp", p.Number)
		}
		age = readable.Sub(time.Unix(p.Finished, 0))
		result.FinishSource = "API finished (Unix seconds; requires synchronized clocks)"
	}
	result.PipelineID, result.PipelineNumber = p.ID, p.Number
	result.Step, result.ExitCode = step.Name, step.ExitCode
	result.TotalMS = float64(readable.Sub(started)) / float64(time.Millisecond)
	result.FinishToReadMS = float64(age) / float64(time.Millisecond)
	return result, nil
}

func failingStep(p *model.Pipeline) *model.Step {
	for _, workflow := range p.Workflows {
		for _, step := range workflow.Children {
			if step.State == model.StatusFailure || step.State == model.StatusError {
				return step
			}
		}
	}
	return nil
}

func extract(raw []byte) (failure string, base64JSON bool, err error) {
	var entries []struct{ Data json.RawMessage }
	if err = json.Unmarshal(raw, &entries); err != nil {
		return "", false, fmt.Errorf("decode log response: %w", err)
	}
	base64JSON = true
	for _, entry := range entries {
		if len(entry.Data) == 0 || bytes.Equal(entry.Data, []byte("null")) {
			continue
		}
		base64JSON = base64JSON && entry.Data[0] == '"'
		var data []byte // JSON byte slices on the wire are base64 strings.
		if err := json.Unmarshal(entry.Data, &data); err != nil {
			return "", false, fmt.Errorf("decode log entry data: %w", err)
		}
		for line := range strings.SplitSeq(string(data), "\n") {
			if line = strings.TrimSpace(line); strings.HasPrefix(line, pipelines.FailureMarker) {
				failure = line
			}
		}
	}
	if failure == "" {
		return "", false, errMarkerMissing
	}
	return failure, base64JSON, nil
}
