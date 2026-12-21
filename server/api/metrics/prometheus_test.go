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

package metrics

import (
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wsoltysiak-byte/cheetah/v3/server"
	"github.com/wsoltysiak-byte/cheetah/v3/server/metric"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
)

func scrape(token, header string) *httptest.ResponseRecorder {
	old := server.Config.Prometheus.AuthToken
	server.Config.Prometheus.AuthToken = token
	defer func() { server.Config.Prometheus.AuthToken = old }()
	r := gin.New()
	r.GET("/metrics", PromHandler())
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	if header != "" {
		req.Header.Set("Authorization", header)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestPromHandlerAuth(t *testing.T) {
	token := rand.Text()
	assert.Equal(t, http.StatusNotFound, scrape("", "").Code)
	assert.Equal(t, http.StatusUnauthorized, scrape(token, "").Code)
	assert.Equal(t, http.StatusForbidden, scrape(token, "Bearer "+rand.Text()).Code)
	assert.Equal(t, http.StatusOK, scrape(token, "Bearer "+token).Code)
}

func scrapedValue(t *testing.T, body, series string) float64 {
	t.Helper()
	for line := range strings.SplitSeq(body, "\n") {
		if value, ok := strings.CutPrefix(line, series+" "); ok {
			n, err := strconv.ParseFloat(value, 64)
			require.NoError(t, err)
			return n
		}
	}
	t.Fatalf("missing sample %s", series)
	return 0
}

func TestPromHandlerExportsPipelineMetrics(t *testing.T) {
	token := rand.Text()
	rec := scrape(token, "Bearer "+token)
	require.Equal(t, http.StatusOK, rec.Code)

	// Outcome series are exposed without waiting for a pipeline to finish.
	body := rec.Body.String()
	for _, s := range []string{"success", "failure", "error", "killed", "canceled"} {
		assert.Contains(t, body, `cheetah_pipelines_completed_total{status="`+s+`"}`)
		assert.Contains(t, body, `cheetah_pipeline_duration_seconds_count{status="`+s+`"}`)
		assert.Contains(t, body, `cheetah_pipeline_duration_seconds_bucket{status="`+s+`",le="3600"}`)
	}
	assert.Contains(t, body, `cheetah_pipeline_queue_wait_seconds_bucket{le="0.5"}`)
	assert.Contains(t, body, `cheetah_pipeline_queue_wait_seconds_bucket{le="600"}`)

	// Authenticated scrape reflects recorded values.
	metric.RecordPipelineCompletion(model.StatusKilled, 100, 112)
	metric.RecordPipelineQueueWait(100, 103)
	rec = scrape(token, "Bearer "+token)
	require.Equal(t, http.StatusOK, rec.Code)
	for series, delta := range map[string]float64{
		`cheetah_pipelines_completed_total{status="killed"}`:                1,
		`cheetah_pipeline_duration_seconds_bucket{status="killed",le="15"}`: 1,
		`cheetah_pipeline_duration_seconds_sum{status="killed"}`:            12,
		`cheetah_pipeline_queue_wait_seconds_bucket{le="5"}`:                1,
		`cheetah_pipeline_queue_wait_seconds_sum`:                           3,
	} {
		assert.Equal(t, scrapedValue(t, body, series)+delta, scrapedValue(t, rec.Body.String(), series), series)
	}
}
