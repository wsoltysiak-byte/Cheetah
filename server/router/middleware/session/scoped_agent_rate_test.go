// Copyright 2026 Cheetah Authors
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

package session

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestTriggerRateWindow(t *testing.T) {
	now := time.Unix(1000, 0)
	rate := triggerRate{limit: 2}

	assert.Zero(t, rate.take(1, now))
	assert.Zero(t, rate.take(1, now.Add(10*time.Second)))
	assert.Equal(t, 30*time.Second, rate.take(1, now.Add(30*time.Second)))
	assert.Zero(t, rate.take(2, now.Add(30*time.Second)), "other token")

	// The budget renews when the window ends; ended windows are swept.
	assert.Zero(t, rate.take(1, now.Add(time.Minute)))
	assert.Len(t, rate.windows, 2)
	assert.Zero(t, rate.take(3, now.Add(3*time.Minute)))
	assert.Len(t, rate.windows, 1)

	unlimited := triggerRate{}
	for range 5 {
		assert.Zero(t, unlimited.take(1, now))
	}
}
