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

package agentloop

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wsoltysiak-byte/cheetah/v3/bench/rest"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
)

func TestRunFindsFailureThroughPublicAPI(t *testing.T) {
	var mu sync.Mutex
	var polls, logReads, logBytes int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		assert.Equal(t, "Bearer secret", r.Header.Get("Authorization"))
		pipeline := &model.Pipeline{ID: 41, Number: 3, Status: model.StatusRunning}
		switch r.Method + " " + r.URL.Path {
		case "POST /api/repos/9/pipelines":
			var opts model.PipelineOptions
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&opts))
			assert.Equal(t, model.PipelineOptions{Branch: "main", Variables: map[string]string{"BENCH_FAIL": "1"}}, opts)
		case "GET /api/repos/9/pipelines/3":
			if polls++; polls == 2 {
				pipeline.Status = model.StatusFailure
				pipeline.Workflows = []*model.Workflow{{Children: []*model.Step{
					{ID: 5, Name: "build", State: model.StatusSuccess},
					{ID: 6, Name: "test", State: model.StatusFailure, ExitCode: 1},
				}}}
			}
		case "GET /api/repos/9/logs/3/6":
			// The first read races the agent's batched log upload.
			entries := []model.LogEntry{{Data: []byte("ok\n")}}
			if logReads++; logReads == 2 {
				entries = append(entries, model.LogEntry{Data: []byte("BENCH_FAILURE: deliberate pipeline C failure\n")})
			}
			logs, err := json.Marshal(entries)
			assert.NoError(t, err)
			logBytes = len(logs)
			_, _ = w.Write(logs)
			return
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		assert.NoError(t, json.NewEncoder(w).Encode(pipeline))
	}))
	defer srv.Close()
	client, err := rest.New(srv.URL, "secret")
	require.NoError(t, err)

	got, err := Run(t.Context(), client, 9, "main", time.Millisecond, func(id int64) (time.Duration, error) {
		assert.Equal(t, int64(41), id)
		return 2 * time.Millisecond, nil
	})
	require.NoError(t, err)
	assert.Equal(t, "test", got.Step)
	assert.Equal(t, "BENCH_FAILURE: deliberate pipeline C failure", got.Error)
	assert.True(t, got.Base64JSON)
	assert.Equal(t, 2, got.LogFetches)
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, logBytes, got.LogBytes)
	assert.Equal(t, 5, got.Calls)
	assert.Equal(t, 2.0, got.FinishToReadMS)
	assert.Greater(t, got.Bytes, int64(logBytes))
}

func TestExtractRequiresMarker(t *testing.T) {
	_, _, err := extract([]byte(`[{"data":"b2sK"}]`))
	assert.ErrorIs(t, err, errMarkerMissing)
}
