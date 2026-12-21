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
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newPipelineTestClient(t *testing.T, url string, httpClient *http.Client) PipelineClient {
	t.Helper()
	client, ok := NewClient(url, httpClient).(PipelineClient)
	require.True(t, ok, "the client must support pipeline results")
	return client
}

func TestPipelineResult(t *testing.T) {
	var gotURI, gotAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotURI, gotAuth = r.URL.RequestURI(), r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"repo_id":3,"pipeline_number":9,"status":"failure","failure_classification":"step_failed",` +
			`"failing_steps":["test"],"steps":[{"id":1,"name":"test","state":"failure","exit_code":2}]}`))
	}))
	defer ts.Close()
	client := newPipelineTestClient(t, ts.URL, &http.Client{Transport: bearerTransport{}})

	result, err := client.PipelineResult(3, 9, 0)
	require.NoError(t, err)
	assert.Equal(t, "/api/repos/3/pipelines/9/result", gotURI, "zero wait sends no query")
	assert.Equal(t, "Bearer tok", gotAuth)
	assert.Equal(t, "failure", result.Status)
	assert.Equal(t, "step_failed", result.FailureClassification)
	assert.Equal(t, []string{"test"}, result.FailingSteps)
	assert.Equal(t, 2, result.Steps[0].ExitCode)

	_, err = client.PipelineResult(3, 9, 45)
	require.NoError(t, err)
	assert.Equal(t, "/api/repos/3/pipelines/9/result?wait=45", gotURI)

	_, err = client.PipelineResult(3, 9, -1)
	assert.Error(t, err)
}

func TestPipelineResultContextCancel(t *testing.T) {
	release := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer ts.Close()
	defer close(release)
	client := newPipelineTestClient(t, ts.URL, http.DefaultClient)

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := client.PipelineResultContext(ctx, 1, 1, 30)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestPipelineResultHTTPError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	}))
	defer ts.Close()
	client := newPipelineTestClient(t, ts.URL, http.DefaultClient)

	_, err := client.PipelineResult(1, 1, 0)
	var clientErr *ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, http.StatusNotFound, clientErr.StatusCode)
}

func TestStepLogsQuery(t *testing.T) {
	var gotURI string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotURI = r.URL.RequestURI()
		w.Header().Set("X-Log-Total-Lines", "10")
		w.Header().Set("X-Log-Returned-Lines", "2")
		w.Header().Set("X-Log-Truncated", "true")
		if r.URL.Query().Get("format") == "text" {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("a\nb"))
			return
		}
		_, _ = w.Write([]byte(`[{"line":8,"data":"YQ=="},{"line":9,"data":"Yg=="}]`))
	}))
	defer ts.Close()
	client := newPipelineTestClient(t, ts.URL, http.DefaultClient)

	logs, err := client.StepLogsTail(1, 2, 3, 2)
	require.NoError(t, err)
	assert.Equal(t, "/api/repos/1/logs/2/3?tail=2", gotURI)
	require.Len(t, logs.Entries, 2)
	assert.Equal(t, "b", string(logs.Entries[1].Data))
	assert.Equal(t, StepLogMetadata{Present: true, TotalLines: 10, ReturnedLines: 2, Truncated: true}, logs.Metadata)

	zero := 0
	logs, err = client.StepLogsQuery(1, 2, 3, StepLogOptions{Offset: &zero, Limit: 5, Format: "text"})
	require.NoError(t, err)
	assert.Equal(t, "/api/repos/1/logs/2/3?format=text&limit=5&offset=0", gotURI, "offset 0 is still sent")
	assert.Equal(t, "a\nb", string(logs.Text))
	assert.Nil(t, logs.Entries)

	_, err = client.StepLogsQuery(1, 2, 3, StepLogOptions{})
	require.NoError(t, err)
	assert.Equal(t, "/api/repos/1/logs/2/3", gotURI, "zero options match the legacy request")
}

func TestStepLogsMetadataAbsent(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[]`))
	}))
	defer ts.Close()
	client := newPipelineTestClient(t, ts.URL, http.DefaultClient)

	logs, err := client.StepLogsQuery(1, 2, 3, StepLogOptions{})
	require.NoError(t, err)
	assert.False(t, logs.Metadata.Present)
}

func TestStepLogOptionsValidate(t *testing.T) {
	one, neg := 1, -1
	for name, opt := range map[string]StepLogOptions{
		"tail with offset": {Tail: 1, Offset: &one},
		"tail with limit":  {Tail: 1, Limit: 1},
		"negative tail":    {Tail: -1},
		"negative limit":   {Limit: -1},
		"negative offset":  {Offset: &neg},
		"unknown format":   {Format: "xml"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, opt.Validate())
			_, err := (&client{}).StepLogsQuery(1, 1, 1, opt)
			assert.Error(t, err, "rejected before any request")
		})
	}
	_, err := (&client{}).StepLogsTail(1, 1, 1, 0)
	assert.Error(t, err)
}

func TestPipelineTriggerIdempotencyKey(t *testing.T) {
	type seen struct{ method, uri, key, body string }
	var requests []seen
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 256)
		n, _ := r.Body.Read(buf)
		requests = append(requests, seen{r.Method, r.URL.RequestURI(), r.Header.Get("Idempotency-Key"), string(buf[:n])})
		_, _ = w.Write([]byte(`{"number":4}`))
	}))
	defer ts.Close()
	client := newPipelineTestClient(t, ts.URL, http.DefaultClient)

	_, err := client.PipelineCreateWith(1, &PipelineOptions{Branch: "main"}, "k-1")
	require.NoError(t, err)
	_, err = client.PipelineCreate(1, &PipelineOptions{Branch: "main"})
	require.NoError(t, err)
	p, err := client.PipelineStartWith(1, 4, PipelineStartOptions{Params: map[string]string{"A": "b"}}, "k-2")
	require.NoError(t, err)
	assert.EqualValues(t, 4, p.Number)
	_, err = client.PipelineStart(1, 4, PipelineStartOptions{})
	require.NoError(t, err)

	require.Len(t, requests, 4)
	assert.Equal(t, "k-1", requests[0].key)
	assert.Contains(t, requests[0].body, `"branch":"main"`)
	assert.Empty(t, requests[1].key, "legacy method sends no key")
	assert.Equal(t, seen{http.MethodPost, "/api/repos/1/pipelines/4?A=b", "k-2", ""}, requests[2])
	assert.Equal(t, seen{http.MethodPost, "/api/repos/1/pipelines/4", "", ""}, requests[3])
}

type bearerTransport struct{}

func (bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer tok")
	return http.DefaultTransport.RoundTrip(r)
}
