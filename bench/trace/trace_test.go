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

package trace

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseAndAnalyzeSameProcessGapsOnly(t *testing.T) {
	logs := strings.Join([]string{
		`{"level":"info","message":"server started"}`,
		`{"pipeline_id":7,"mono_ns":2000000,"stage":"pipeline_inserted","pid":10}`,
		`{"pipeline_id":7,"mono_ns":1000000,"stage":"webhook_received","pid":10}`,
		`{"pipeline_id":7,"mono_ns":4000000,"stage":"enqueue_start","pid":10}`,
		`{"pipeline_id":7,"mono_ns":4500000,"stage":"server_next_return","pid":10}`,
		// A separate agent process has an unrelated clock and must not pair with server stages.
		`{"pipeline_id":7,"mono_ns":10,"stage":"next_return","pid":20}`,
		`{"pipeline_id":7,"mono_ns":30,"stage":"step_start","pid":20,"details":{"step":"build","step_id":"a"}}`,
		`{"pipeline_id":7,"mono_ns":1000030,"stage":"step_exit","pid":20,"details":{"step":"build","step_id":"a","exit_code":"0"}}`,
		`{"pipeline_id":7,"mono_ns":3000030,"stage":"done_return","pid":20}`,
		`{"pipeline_id":7,"mono_ns":9000000,"stage":"run_finish","pid":10,"details":{"status":"success"}}`,
		`{"pipeline_id":8,"mono_ns":1,"stage":"pipeline_inserted","pid":10}`,
	}, "\n")
	c := NewCollector()
	require.NoError(t, c.Parse(strings.NewReader(logs)))

	got := make(map[string]float64)
	for _, metric := range c.Analyze([]int64{7}).Metrics {
		got[metric.Name] = metric.P50MS
	}
	assert.Equal(t, map[string]float64{
		"webhook_to_pipeline_inserted":       1,
		"pipeline_inserted_to_enqueue_start": 2,
		"queue_to_start_server_next_return":  0.5,
		"last_step_exit_to_done_return":      2,
		"pipeline_inserted_to_run_finish":    7,
		"step:build":                         1,
	}, got)
	_, ok := c.Find(8, "pipeline_inserted")
	assert.True(t, ok)
}

func TestParseRejectsCorruptTimingLine(t *testing.T) {
	err := NewCollector().Parse(strings.NewReader(`{"pipeline_id":"x","mono_ns":1}`))
	assert.ErrorContains(t, err, "timing line 1")
}
