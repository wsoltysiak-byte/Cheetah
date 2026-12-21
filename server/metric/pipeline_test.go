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

package metric

import (
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
)

type histogramSample struct {
	count   uint64
	sum     float64
	buckets []float64
}

type pipelineSamples struct {
	completed map[string]float64
	duration  map[string]histogramSample
	queueWait histogramSample
}

func gatherPipelineSamples(t *testing.T, gatherer prometheus.Gatherer) pipelineSamples {
	t.Helper()
	out := pipelineSamples{
		completed: make(map[string]float64),
		duration:  make(map[string]histogramSample),
	}
	families, err := gatherer.Gather()
	require.NoError(t, err)
	for _, f := range families {
		name := f.GetName()
		switch name {
		case "cheetah_pipelines_completed_total", "cheetah_pipeline_duration_seconds", "cheetah_pipeline_queue_wait_seconds":
		default:
			continue
		}
		for _, m := range f.GetMetric() {
			var status string
			for _, label := range m.GetLabel() {
				if label.GetName() == "status" {
					status = label.GetValue()
					break
				}
			}
			if name == "cheetah_pipelines_completed_total" {
				out.completed[status] = m.GetCounter().GetValue()
				continue
			}
			h := m.GetHistogram()
			sample := histogramSample{count: h.GetSampleCount(), sum: h.GetSampleSum()}
			for _, b := range h.GetBucket() {
				sample.buckets = append(sample.buckets, b.GetUpperBound())
			}
			if name == "cheetah_pipeline_duration_seconds" {
				out.duration[status] = sample
			} else {
				out.queueWait = sample
			}
		}
	}
	return out
}

func TestPipelineSeriesPreinitializedWithBoundedBuckets(t *testing.T) {
	registry := prometheus.NewPedanticRegistry()
	newPipelineOutcomeMetrics(registry)
	samples := gatherPipelineSamples(t, registry)
	statuses := []string{"success", "failure", "error", "killed", "canceled"}

	require.Len(t, samples.completed, len(statuses))
	require.Len(t, samples.duration, len(statuses))
	for _, s := range statuses {
		require.Contains(t, samples.completed, s)
		assert.Zero(t, samples.completed[s])
		assert.Equal(t, histogramSample{buckets: []float64{5, 15, 30, 60, 120, 300, 600, 1200, 1800, 3600}}, samples.duration[s])
	}
	queue := gatherPipelineSamples(t, prometheus.DefaultGatherer).queueWait
	assert.Equal(t, []float64{0.5, 1, 2, 5, 10, 30, 60, 120, 300, 600}, queue.buckets)
}

func TestRecordPipelineCompletion(t *testing.T) {
	tests := []struct {
		name         string
		status       model.StatusValue
		started      int64
		finished     int64
		wantCount    float64
		wantObserved uint64
		wantSum      float64
	}{
		{"valid", model.StatusSuccess, 100, 140, 1, 1, 40},
		{"zero duration", model.StatusFailure, 100, 100, 1, 1, 0},
		{"unset start", model.StatusError, 0, 100, 1, 0, 0},
		{"negative start", model.StatusKilled, -1, 100, 1, 0, 0},
		{"finish before start", model.StatusCanceled, 100, 99, 1, 0, 0},
		{"unbounded status", model.StatusValue("bogus"), 100, 200, 0, 0, 0},
		{"non terminal status", model.StatusRunning, 100, 200, 0, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := gatherPipelineSamples(t, prometheus.DefaultGatherer)
			RecordPipelineCompletion(tt.status, tt.started, tt.finished)
			after := gatherPipelineSamples(t, prometheus.DefaultGatherer)

			status := string(tt.status)
			if tt.wantCount == 0 {
				assert.Equal(t, before, after)
				return
			}
			assert.Equal(t, before.completed[status]+tt.wantCount, after.completed[status])
			assert.Equal(t, before.duration[status].count+tt.wantObserved, after.duration[status].count)
			assert.Equal(t, before.duration[status].sum+tt.wantSum, after.duration[status].sum)
		})
	}
}

func TestRecordPipelineQueueWait(t *testing.T) {
	tests := []struct {
		name             string
		created, started int64
		wantObserved     uint64
		wantSum          float64
	}{
		{"valid", 100, 107, 1, 7},
		{"zero wait", 100, 100, 1, 0},
		{"unset created", 0, 100, 0, 0},
		{"negative created", -5, 100, 0, 0},
		{"started before created", 100, 99, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := gatherPipelineSamples(t, prometheus.DefaultGatherer).queueWait
			RecordPipelineQueueWait(tt.created, tt.started)
			after := gatherPipelineSamples(t, prometheus.DefaultGatherer).queueWait

			assert.Equal(t, before.count+tt.wantObserved, after.count)
			assert.Equal(t, before.sum+tt.wantSum, after.sum)
		})
	}
}

func TestPipelineMetricsConcurrentRecording(t *testing.T) {
	const workers, perWorker = 16, 200

	before := gatherPipelineSamples(t, prometheus.DefaultGatherer)

	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range perWorker {
				RecordPipelineCompletion(model.StatusSuccess, 10, 20)
				RecordPipelineQueueWait(5, 10)
			}
		}()
	}
	wg.Wait()

	const total = workers * perWorker
	after := gatherPipelineSamples(t, prometheus.DefaultGatherer)
	assert.Equal(t, before.completed["success"]+total, after.completed["success"])
	assert.Equal(t, before.duration["success"].count+total, after.duration["success"].count)
	assert.Equal(t, before.queueWait.count+total, after.queueWait.count)
}
