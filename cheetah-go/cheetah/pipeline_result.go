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

package cheetah

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
)

const pathPipelineResult = "%s/api/repos/%d/pipelines/%d/result"

// Step log response formats.
const (
	StepLogFormatJSON = "json"
	StepLogFormatText = "text"
)

// PipelineResult is the structured result of a pipeline.
type PipelineResult struct {
	RepoID                       int64                `json:"repo_id"`
	RepoFullName                 string               `json:"repo_full_name"`
	PipelineID                   int64                `json:"pipeline_id"`
	PipelineNumber               int64                `json:"pipeline_number"`
	Commit                       string               `json:"commit"`
	Branch                       string               `json:"branch"`
	Ref                          string               `json:"ref"`
	Event                        string               `json:"event"`
	Status                       string               `json:"status"`
	FailureClassification        string               `json:"failure_classification,omitempty"`
	Created                      int64                `json:"created"`
	Started                      int64                `json:"started"`
	Finished                     int64                `json:"finished"`
	DurationMS                   int64                `json:"duration_ms"`
	SupersededBy                 int64                `json:"superseded_by,omitempty"`
	CancelPreviousPipelineEvents []string             `json:"cancel_previous_pipeline_events"`
	Errors                       []*PipelineError     `json:"errors"`
	FailingSteps                 []string             `json:"failing_steps"`
	Workflows                    []PipelineResultFlow `json:"workflows"`
	Steps                        []PipelineResultStep `json:"steps"`
}

// PipelineResultFlow is a workflow of a PipelineResult.
type PipelineResultFlow struct {
	ID    int64                `json:"id"`
	PID   int                  `json:"pid"`
	Name  string               `json:"name"`
	State string               `json:"state"`
	Error string               `json:"error"`
	Steps []PipelineResultStep `json:"steps"`
}

// PipelineResultStep is a step of a PipelineResult.
type PipelineResultStep struct {
	ID         int64  `json:"id"`
	PID        int    `json:"pid"`
	PPID       int    `json:"ppid"`
	WorkflowID int64  `json:"workflow_id"`
	Name       string `json:"name"`
	State      string `json:"state"`
	ExitCode   int    `json:"exit_code"`
	Error      string `json:"error"`
	Started    int64  `json:"started"`
	Finished   int64  `json:"finished"`
	DurationMS int64  `json:"duration_ms"`
	LogURL     string `json:"log_url"`
}

// StepLogOptions selects a window and format of step logs. The zero value
// requests the server default: every entry as JSON.
type StepLogOptions struct {
	Tail   int    // last N entries; cannot be combined with Offset or Limit
	Offset *int   // zero-based entry offset; nil leaves it unset
	Limit  int    // maximum entries; 0 leaves it unset
	Format string // "json", "text" or empty for the server default
}

// StepLogMetadata is read from the X-Log-* response headers. Present is false
// when the server did not send them.
type StepLogMetadata struct {
	Present       bool
	TotalLines    int64
	ReturnedLines int64
	Truncated     bool
}

// StepLogResponse is the result of StepLogsQuery. Entries is set for JSON
// responses and Text for the text format.
type StepLogResponse struct {
	Entries  []*LogEntry
	Text     []byte
	Metadata StepLogMetadata
}

// Validate checks the options without contacting the server.
func (o StepLogOptions) Validate() error {
	switch {
	case o.Tail < 0:
		return errors.New("tail must not be negative")
	case o.Limit < 0:
		return errors.New("limit must not be negative")
	case o.Offset != nil && *o.Offset < 0:
		return errors.New("offset must not be negative")
	case o.Tail > 0 && (o.Offset != nil || o.Limit > 0):
		return errors.New("tail cannot be combined with offset or limit")
	case o.Format != "" && o.Format != StepLogFormatJSON && o.Format != StepLogFormatText:
		return fmt.Errorf("format must be %s or %s", StepLogFormatJSON, StepLogFormatText)
	}
	return nil
}

// QueryEncode returns the URL query for the options.
func (o StepLogOptions) QueryEncode() string {
	query := url.Values{}
	if o.Tail > 0 {
		query.Set("tail", strconv.Itoa(o.Tail))
	}
	if o.Offset != nil {
		query.Set("offset", strconv.Itoa(*o.Offset))
	}
	if o.Limit > 0 {
		query.Set("limit", strconv.Itoa(o.Limit))
	}
	if o.Format != "" {
		query.Set("format", o.Format)
	}
	return query.Encode()
}

// PipelineResult returns the structured result of a pipeline. The server waits
// up to waitSeconds (clamped by the server) for completion; 0 returns at once.
func (c *client) PipelineResult(repoID, pipeline int64, waitSeconds int) (*PipelineResult, error) {
	return c.PipelineResultContext(context.Background(), repoID, pipeline, waitSeconds)
}

// PipelineResultContext is PipelineResult that stops when ctx is done.
func (c *client) PipelineResultContext(ctx context.Context, repoID, pipeline int64, waitSeconds int) (*PipelineResult, error) {
	if waitSeconds < 0 {
		return nil, errors.New("waitSeconds must not be negative")
	}
	uri := fmt.Sprintf(pathPipelineResult, c.addr, repoID, pipeline)
	if waitSeconds > 0 {
		uri += "?wait=" + strconv.Itoa(waitSeconds)
	}
	out := new(PipelineResult)
	if err := c.doRequest(ctx, uri, http.MethodGet, "", nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

// StepLogsTail returns up to the last tail entries of a step.
func (c *client) StepLogsTail(repoID, pipeline, stepID int64, tail int) (*StepLogResponse, error) {
	if tail < 1 {
		return nil, errors.New("tail must be positive")
	}
	return c.StepLogsQuery(repoID, pipeline, stepID, StepLogOptions{Tail: tail})
}

// StepLogsQuery returns step logs using the given window and format. With zero
// options the request is identical to StepLogEntries.
func (c *client) StepLogsQuery(repoID, pipeline, stepID int64, opt StepLogOptions) (*StepLogResponse, error) {
	if err := opt.Validate(); err != nil {
		return nil, err
	}
	uri := fmt.Sprintf(pathStepLogs, c.addr, repoID, pipeline, stepID)
	if query := opt.QueryEncode(); query != "" {
		uri += "?" + query
	}
	resp, err := c.request(context.Background(), uri, http.MethodGet, "", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	out := &StepLogResponse{Metadata: parseStepLogMetadata(resp.Header)}
	if opt.Format == StepLogFormatText {
		out.Text, err = io.ReadAll(resp.Body)
		return out, err
	}
	err = json.NewDecoder(resp.Body).Decode(&out.Entries)
	return out, err
}

func parseStepLogMetadata(h http.Header) StepLogMetadata {
	total, totalErr := strconv.ParseInt(h.Get("X-Log-Total-Lines"), 10, 64)
	returned, returnedErr := strconv.ParseInt(h.Get("X-Log-Returned-Lines"), 10, 64)
	truncated, truncatedErr := strconv.ParseBool(h.Get("X-Log-Truncated"))
	if totalErr != nil || returnedErr != nil || truncatedErr != nil {
		return StepLogMetadata{}
	}
	return StepLogMetadata{Present: true, TotalLines: total, ReturnedLines: returned, Truncated: truncated}
}
