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
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
)

type pipelineOutcomeMetrics struct {
	completed prometheus.Counter
	duration  prometheus.Observer
}

var (
	pipelineOutcomes  = newPipelineOutcomeMetrics(prometheus.DefaultRegisterer)
	pipelineQueueWait = promauto.NewHistogram(prometheus.HistogramOpts{
		Namespace: "cheetah",
		Name:      "pipeline_queue_wait_seconds",
		Help:      "Time in seconds from pipeline creation to start.",
		Buckets:   []float64{0.5, 1, 2, 5, 10, 30, 60, 120, 300, 600},
	})
)

func newPipelineOutcomeMetrics(registerer prometheus.Registerer) map[model.StatusValue]pipelineOutcomeMetrics {
	factory := promauto.With(registerer)
	completed := factory.NewCounterVec(prometheus.CounterOpts{
		Namespace: "cheetah",
		Name:      "pipelines_completed_total",
		Help:      "Total number of pipelines reaching a terminal status.",
	}, []string{"status"})
	duration := factory.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "cheetah",
		Name:      "pipeline_duration_seconds",
		Help:      "Time in seconds from pipeline start to finish.",
		Buckets:   []float64{5, 15, 30, 60, 120, 300, 600, 1200, 1800, 3600},
	}, []string{"status"})

	statuses := [...]model.StatusValue{model.StatusSuccess, model.StatusFailure, model.StatusError, model.StatusKilled, model.StatusCanceled}
	outcomes := make(map[model.StatusValue]pipelineOutcomeMetrics, len(statuses))
	for _, status := range statuses {
		outcomes[status] = pipelineOutcomeMetrics{
			completed: completed.WithLabelValues(string(status)),
			duration:  duration.WithLabelValues(string(status)),
		}
	}
	return outcomes
}

// RecordPipelineCompletion records a persisted terminal transition and observes
// its duration if both timestamps are valid.
func RecordPipelineCompletion(status model.StatusValue, started, finished int64) {
	outcome, ok := pipelineOutcomes[status]
	if !ok {
		return
	}

	outcome.completed.Inc()
	if started > 0 && finished >= started {
		outcome.duration.Observe(float64(finished - started))
	}
}

// RecordPipelineQueueWait observes the wait before a persisted running transition.
func RecordPipelineQueueWait(created, started int64) {
	if created > 0 && started >= created {
		pipelineQueueWait.Observe(float64(started - created))
	}
}
