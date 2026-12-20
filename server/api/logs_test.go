// Copyright 2026 Woodpecker Authors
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

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/wsoltysiak-byte/cheetah/v3/server"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	service_log "github.com/wsoltysiak-byte/cheetah/v3/server/services/log"
	log_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/services/log/mocks"
)

func requestStepLogs(t *testing.T, query string, step *model.Step, logStore service_log.Service, maxLines uint) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	originalLogStore := server.Config.Services.LogStore
	originalMaxLines := server.Config.WebUI.MaxPipelineLogLineCount
	server.Config.Services.LogStore = logStore
	server.Config.WebUI.MaxPipelineLogLineCount = maxLines
	t.Cleanup(func() {
		server.Config.Services.LogStore = originalLogStore
		server.Config.WebUI.MaxPipelineLogLineCount = originalMaxLines
	})

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/?"+query, nil)
	c.Set("step", step)
	GetStepLogs(c)
	return w
}

func TestGetStepLogsDefaultJSON(t *testing.T) {
	step := &model.Step{ID: 9}
	logStore := log_mocks.NewMockService(t)
	logStore.On("LogFind", mock.Anything, step).Return([]*model.LogEntry{
		{ID: 1, StepID: step.ID, Time: 100, Line: 4, Data: []byte("café"), Created: 42, Type: model.LogEntryStderr},
		{ID: 2, StepID: step.ID, Line: 6},
	}, nil).Once()

	w := requestStepLogs(t, "", step, logStore, 1)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/json; charset=utf-8", w.Header().Get("Content-Type"))
	assert.JSONEq(t, `[
		{"id":1,"step_id":9,"time":100,"line":4,"data":"Y2Fmw6k=","type":1},
		{"id":2,"step_id":9,"time":0,"line":6,"data":null,"type":0}
	]`, w.Body.String())
	assert.Equal(t, "2", w.Header().Get("X-Log-Total-Lines"))
	assert.Equal(t, "2", w.Header().Get("X-Log-Returned-Lines"))
	assert.Equal(t, "false", w.Header().Get("X-Log-Truncated"))
}

func TestGetStepLogsPages(t *testing.T) {
	step := &model.Step{ID: 9}
	// Legacy backends can return entries in append order. Pagination uses
	// chronological line order, irrespective of IDs or gaps in line numbers.
	entries := []*model.LogEntry{
		{ID: 10, Line: 20}, {ID: 30, Line: 1}, {ID: 8, Line: 40}, {ID: 20, Line: 7},
	}
	for _, tt := range []struct {
		name  string
		query string
		want  []int
	}{
		{name: "tail", query: "tail=2", want: []int{20, 40}},
		{name: "offset and limit", query: "offset=1&limit=2&format=json", want: []int{7, 20}},
		{name: "tail clamped", query: "tail=99", want: []int{20, 40}},
		{name: "limit clamped", query: "limit=99", want: []int{1, 7}},
		{name: "offset without a limit is bounded", query: "offset=1", want: []int{7, 20}},
		{name: "offset past end", query: "offset=99&limit=2", want: []int{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			logStore := log_mocks.NewMockService(t)
			logStore.On("LogFind", mock.Anything, step).Return(entries, nil).Once()

			w := requestStepLogs(t, tt.query, step, logStore, 2)
			require.Equal(t, http.StatusOK, w.Code)
			var got []*model.LogEntry
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
			require.NotNil(t, got, "an empty page is a JSON array")
			lines := make([]int, 0, len(got))
			for _, entry := range got {
				lines = append(lines, entry.Line)
			}
			assert.Equal(t, tt.want, lines)
			assert.Equal(t, "4", w.Header().Get("X-Log-Total-Lines"))
			assert.Equal(t, strconv.Itoa(len(tt.want)), w.Header().Get("X-Log-Returned-Lines"))
			assert.Equal(t, "true", w.Header().Get("X-Log-Truncated"))
		})
	}
}

func TestGetStepLogsPreservesNilJSON(t *testing.T) {
	step := &model.Step{ID: 9}
	logStore := log_mocks.NewMockService(t)
	logStore.On("LogFind", mock.Anything, step).Return(nil, nil).Once()

	w := requestStepLogs(t, "", step, logStore, 1)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "null", w.Body.String())
	assert.Equal(t, "0", w.Header().Get("X-Log-Total-Lines"))
	assert.Equal(t, "0", w.Header().Get("X-Log-Returned-Lines"))
	assert.Equal(t, "false", w.Header().Get("X-Log-Truncated"))
}

func TestGetStepLogsText(t *testing.T) {
	step := &model.Step{ID: 9}
	logStore := log_mocks.NewMockService(t)
	logStore.On("LogFind", mock.Anything, step).Return([]*model.LogEntry{
		{Line: 1, Data: []byte("skip this entry")},
		{Line: 2, Data: []byte("dGVzdA==")}, // Literal log output that happens to look like base64.
		{Line: 3, Data: []byte("café\xff")},
	}, nil).Once()

	w := requestStepLogs(t, "format=text&tail=2", step, logStore, 0)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "text/plain; charset=utf-8", w.Header().Get("Content-Type"))
	assert.Equal(t, "dGVzdA==\ncafé\uFFFD", w.Body.String())
	assert.Equal(t, "3", w.Header().Get("X-Log-Total-Lines"))
	assert.Equal(t, "2", w.Header().Get("X-Log-Returned-Lines"))
	assert.Equal(t, "true", w.Header().Get("X-Log-Truncated"))
}

func TestGetStepLogsBoundsRequestsWithUnsetConfig(t *testing.T) {
	step := &model.Step{ID: 9}
	entries := make([]*model.LogEntry, 5001)
	for i := range entries {
		entries[i] = &model.LogEntry{Line: i}
	}
	logStore := log_mocks.NewMockService(t)
	logStore.On("LogFind", mock.Anything, step).Return(entries, nil).Once()

	w := requestStepLogs(t, "tail=99999&format=text", step, logStore, 0)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "5001", w.Header().Get("X-Log-Total-Lines"))
	assert.Equal(t, "5000", w.Header().Get("X-Log-Returned-Lines"))
	assert.Equal(t, "true", w.Header().Get("X-Log-Truncated"))
}

func TestGetStepLogsRejectsInvalidParams(t *testing.T) {
	for _, query := range []string{
		"tail=0", "tail=-1", "tail=", "tail=1.5", "tail=1&tail=2",
		"offset=-1", "offset=", "offset=999999999999999999999999",
		"limit=0", "limit=bad", "limit=%xy", "tail=2&limit=1", "tail=2&offset=0",
		"format=xml", "format=", "format=json&format=text",
	} {
		t.Run(query, func(t *testing.T) {
			logStore := log_mocks.NewMockService(t)
			w := requestStepLogs(t, query, &model.Step{ID: 9}, logStore, 2)
			assert.Equal(t, http.StatusBadRequest, w.Code)
		})
	}
}
