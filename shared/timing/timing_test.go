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

package timing

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDisabledRecordsNothing(t *testing.T) {
	require.False(t, Enabled())
	assert.Zero(t, Mark())
	assert.Zero(t, PipelineID(WithPipelineID(t.Context(), 7)))
	Record(7, "stage") // must not panic or emit
}

func TestCaptureRecordsEventsUntilStopped(t *testing.T) {
	var mu sync.Mutex
	var events []Event
	stop := Capture(func(e Event) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, e)
	})

	require.True(t, Enabled())
	Record(7, "first", "step", "build", "dangling")
	Record(0, "ignored")
	stop()
	stop()
	Record(7, "after_stop")

	require.False(t, Enabled())
	require.Len(t, events, 1)
	assert.Equal(t, int64(7), events[0].PipelineID)
	assert.Equal(t, "first", events[0].Stage)
	assert.Equal(t, map[string]string{"step": "build"}, events[0].Details)
	assert.Positive(t, events[0].MonoNS)
}

func TestOverlappingCapturesAreIndependent(t *testing.T) {
	var a, b int
	stopA := Capture(func(Event) { a++ })
	stopB := Capture(func(Event) { b++ })

	Record(1, "x")
	stopA()
	Record(1, "y")
	stopB()

	assert.Equal(t, 1, a)
	assert.Equal(t, 2, b)
}

func TestMonotonicOrderAndRecordAt(t *testing.T) {
	var got []Event
	stop := Capture(func(e Event) { got = append(got, e) })
	defer stop()

	before := Mark()
	RecordAt(before, 3, "early")
	Record(3, "late")
	RecordAt(0, 3, "unmarked")

	require.Len(t, got, 2)
	assert.Equal(t, before, got[0].MonoNS)
	assert.Less(t, got[0].MonoNS, got[1].MonoNS)
}

func TestContextPropagation(t *testing.T) {
	var got []Event
	stop := Capture(func(e Event) { got = append(got, e) })
	defer stop()

	received := Mark()
	ctx := WithWebhookReceived(WithPipelineID(context.Background(), 9), received)
	assert.Equal(t, int64(9), PipelineID(ctx))
	WebhookReceived(ctx, 9)

	require.Len(t, got, 1)
	assert.Equal(t, "webhook_received", got[0].Stage)
	assert.Equal(t, received, got[0].MonoNS)
}

func TestOutcome(t *testing.T) {
	assert.Equal(t, "ok", Outcome(nil))
	assert.Equal(t, "error", Outcome(errors.New("secret detail")))
}
