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

package pipeline

import (
	"errors"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store/mocks"
)

// These tests are deliberately not parallel: they assert deltas on process-global
// series that parallel tests in this package also touch.

type pipelineSnapshot struct {
	completed map[string]float64
	durCount  map[string]uint64
	durSum    map[string]float64
	queueCnt  uint64
	queueSum  float64
}

func snapshot(t *testing.T) pipelineSnapshot {
	t.Helper()
	s := pipelineSnapshot{completed: map[string]float64{}, durCount: map[string]uint64{}, durSum: map[string]float64{}}
	families, err := prometheus.DefaultGatherer.Gather()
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
			switch name {
			case "cheetah_pipelines_completed_total":
				s.completed[status] = m.GetCounter().GetValue()
			case "cheetah_pipeline_duration_seconds":
				s.durCount[status] = m.GetHistogram().GetSampleCount()
				s.durSum[status] = m.GetHistogram().GetSampleSum()
			case "cheetah_pipeline_queue_wait_seconds":
				s.queueCnt, s.queueSum = m.GetHistogram().GetSampleCount(), m.GetHistogram().GetSampleSum()
			}
		}
	}
	return s
}

func failingStore(t *testing.T) *mocks.MockStore {
	s := mocks.NewMockStore(t)
	s.On("UpdatePipeline", mock.Anything).Return(errors.New("db"))
	return s
}

func TestTerminalTransitionsRecordMetricsAfterPersist(t *testing.T) {
	tests := []struct {
		name   string
		run    func() error
		status string
		cnt    uint64
		sum    float64
	}{
		{"done success", func() error {
			_, err := UpdateStatusToDone(mockStorePipeline(t), model.Pipeline{Started: 100}, model.StatusSuccess, 130)
			return err
		}, "success", 1, 30},
		{"done failure without start", func() error {
			_, err := UpdateStatusToDone(mockStorePipeline(t), model.Pipeline{}, model.StatusFailure, 130)
			return err
		}, "failure", 0, 0},
		{"done finish before start", func() error {
			_, err := UpdateStatusToDone(mockStorePipeline(t), model.Pipeline{Started: 200}, model.StatusFailure, 130)
			return err
		}, "failure", 0, 0},
		{"error", func() error {
			_, err := UpdateToStatusError(mockStorePipeline(t), model.Pipeline{}, errors.New("x"))
			return err
		}, "error", 1, 0},
		{"killed", func() error {
			_, err := UpdateToStatusKilled(mockStorePipeline(t), model.Pipeline{Started: 1}, nil, model.StatusKilled)
			return err
		}, "killed", 1, -1}, // sum depends on wall clock; only checked below
		{"canceled before start", func() error {
			_, err := UpdateToStatusKilled(mockStorePipeline(t), model.Pipeline{}, nil, model.StatusCanceled)
			return err
		}, "canceled", 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := snapshot(t)
			require.NoError(t, tt.run())
			after := snapshot(t)

			assert.Equal(t, before.completed[tt.status]+1, after.completed[tt.status])
			assert.Equal(t, before.durCount[tt.status]+tt.cnt, after.durCount[tt.status])
			if tt.sum >= 0 {
				assert.InDelta(t, before.durSum[tt.status]+tt.sum, after.durSum[tt.status], 1e-9)
			} else {
				assert.Greater(t, after.durSum[tt.status], before.durSum[tt.status])
			}
			for status, v := range before.completed {
				if status != tt.status {
					assert.Equal(t, v, after.completed[status], status)
				}
			}
		})
	}
}

func TestFailedPersistenceRecordsNoPipelineMetrics(t *testing.T) {
	before := snapshot(t)

	_, err := UpdateStatusToDone(failingStore(t), model.Pipeline{Started: 1}, model.StatusSuccess, 50)
	require.Error(t, err)
	_, err = UpdateToStatusError(failingStore(t), model.Pipeline{}, errors.New("x"))
	require.Error(t, err)
	_, err = UpdateToStatusKilled(failingStore(t), model.Pipeline{Started: 1}, nil, model.StatusKilled)
	require.Error(t, err)
	_, err = UpdateToStatusRunning(failingStore(t), model.Pipeline{Created: 10}, 20)
	require.Error(t, err)

	assert.Equal(t, before, snapshot(t))
}

func TestUnboundedStatusDoesNotCreateSeries(t *testing.T) {
	before := snapshot(t)

	// Transition semantics are preserved even though the status is no metric series.
	p, err := UpdateStatusToDone(mockStorePipeline(t), model.Pipeline{Started: 1}, "status", 9)
	require.NoError(t, err)
	assert.Equal(t, model.StatusValue("status"), p.Status)
	assert.EqualValues(t, 9, p.Finished)

	assert.Equal(t, before, snapshot(t))
}

func TestUpdateToStatusRunningRecordsQueueWait(t *testing.T) {
	tests := []struct {
		name             string
		created, started int64
		cnt              uint64
		sum              float64
	}{
		{"valid", 100, 108, 1, 8},
		{"unset created", 0, 108, 0, 0},
		{"started before created", 100, 90, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := snapshot(t)
			p, err := UpdateToStatusRunning(mockStorePipeline(t), model.Pipeline{Created: tt.created}, tt.started)
			require.NoError(t, err)
			assert.Equal(t, model.StatusRunning, p.Status)
			assert.Equal(t, tt.started, p.Started)

			after := snapshot(t)
			assert.Equal(t, before.queueCnt+tt.cnt, after.queueCnt)
			assert.InDelta(t, before.queueSum+tt.sum, after.queueSum, 1e-9)
			assert.Equal(t, before.completed, after.completed)
		})
	}
}
