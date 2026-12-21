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
	"runtime"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegisterGoMetricsExposesGCPauseHistogram(t *testing.T) {
	registry := prometheus.NewPedanticRegistry()
	registry.MustRegister(collectors.NewGoCollector())
	registerGoMetrics(registry)
	runtime.GC()
	families, err := registry.Gather()
	require.NoError(t, err)

	var gcPauses uint64
	exported := make(map[string]bool, len(families))
	for _, family := range families {
		name := family.GetName()
		exported[name] = true
		if name == "go_sched_pauses_total_gc_seconds" {
			require.Len(t, family.GetMetric(), 1)
			histogram := family.GetMetric()[0].GetHistogram()
			require.NotEmpty(t, histogram.GetBucket())
			gcPauses = histogram.GetSampleCount()
		}
	}
	assert.Positive(t, gcPauses)
	assert.True(t, exported["go_gc_duration_seconds"])
	assert.True(t, exported["go_goroutines"])
	assert.True(t, exported["go_memstats_heap_inuse_bytes"])
}
