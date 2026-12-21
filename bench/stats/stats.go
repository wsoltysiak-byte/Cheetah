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

// Package stats summarizes benchmark latencies.
package stats

import (
	"math"
	"slices"
	"time"
)

type Summary struct {
	Count  int     `json:"count"`
	MinMS  float64 `json:"min_ms"`
	P50MS  float64 `json:"p50_ms"`
	P95MS  float64 `json:"p95_ms"`
	P99MS  float64 `json:"p99_ms"`
	MaxMS  float64 `json:"max_ms"`
	MeanMS float64 `json:"mean_ms"`
}

// Summarize uses nearest-rank percentiles, so reported values are observed samples.
func Summarize(samples []time.Duration) Summary {
	const (
		p50          = 50
		p95          = 95
		p99          = 99
		percentScale = 100
	)
	if len(samples) == 0 {
		return Summary{}
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	var total time.Duration
	for _, sample := range sorted {
		total += sample
	}
	rank := func(percentile float64) float64 {
		i := int(math.Ceil(percentile/percentScale*float64(len(sorted)))) - 1
		return ms(sorted[max(i, 0)])
	}
	return Summary{
		Count: len(sorted), MinMS: ms(sorted[0]), P50MS: rank(p50), P95MS: rank(p95), P99MS: rank(p99),
		MaxMS: ms(sorted[len(sorted)-1]), MeanMS: ms(total / time.Duration(len(sorted))),
	}
}

func ms(d time.Duration) float64 {
	return math.Round(float64(d)/float64(time.Microsecond)) / float64(time.Millisecond/time.Microsecond)
}
