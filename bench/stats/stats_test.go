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

package stats

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestSummarizeNearestRank(t *testing.T) {
	var samples []time.Duration
	for i := 100; i >= 1; i-- {
		samples = append(samples, time.Duration(i)*time.Millisecond)
	}
	got := Summarize(samples)
	assert.Equal(t, Summary{Count: 100, MinMS: 1, P50MS: 50, P95MS: 95, P99MS: 99, MaxMS: 100, MeanMS: 50.5}, got)
	assert.Equal(t, time.Duration(100)*time.Millisecond, samples[0], "input order is preserved")
}

func TestSummarizeSmallSample(t *testing.T) {
	assert.Equal(t, Summary{}, Summarize(nil))
	got := Summarize([]time.Duration{time.Millisecond, 3 * time.Millisecond})
	assert.Equal(t, 1.0, got.P50MS)
	assert.Equal(t, 3.0, got.P99MS)
}
