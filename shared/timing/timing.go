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

// Package timing records opt-in pipeline lifecycle observations.
package timing

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/envx"
)

const envKey = "CHEETAH_TRACE_PIPELINE_TIMING"

var (
	processStart  = time.Now()
	processID     = os.Getpid()
	logEnabled, _ = strconv.ParseBool(envx.Get(envKey))

	captureMu sync.Mutex
	captures  atomic.Pointer[[]*subscriber]
)

type subscriber struct{ receive func(Event) }

// Event is one timing observation. MonoNS values are comparable only within
// the same process, not across hosts or between an agent and a server process.
// Events may arrive out of timestamp order (including delayed webhook events).
type Event struct {
	PipelineID int64             `json:"pipeline_id"`
	MonoNS     int64             `json:"mono_ns"`
	Stage      string            `json:"stage"`
	PID        int               `json:"pid"`
	Details    map[string]string `json:"details,omitempty"`
}

// Capture enables timing in this process until the returned stop function is
// called. The receiver runs synchronously and may be called concurrently; it
// must not mutate the event or block. A receiver already in flight may finish
// after stop. Capturing alone does not enable JSON logging to stderr.
func Capture(receive func(Event)) (stop func()) {
	s := &subscriber{receive: receive}
	captureMu.Lock()
	next := append(make([]*subscriber, 0, len(subscribers())+1), subscribers()...)
	next = append(next, s)
	captures.Store(&next)
	captureMu.Unlock()

	return sync.OnceFunc(func() {
		captureMu.Lock()
		defer captureMu.Unlock()
		current := subscribers()
		if len(current) == 1 {
			captures.Store(nil)
			return
		}
		next := make([]*subscriber, 0, len(current)-1)
		for _, other := range current {
			if other != s {
				next = append(next, other)
			}
		}
		captures.Store(&next)
	})
}

func subscribers() []*subscriber {
	if s := captures.Load(); s != nil {
		return *s
	}
	return nil
}

// Enabled reports whether observations currently have an output.
func Enabled() bool { return logEnabled || captures.Load() != nil }

// Now returns elapsed monotonic nanoseconds on this process's timing clock.
func Now() int64 { return time.Since(processStart).Nanoseconds() + 1 }

// Mark reads the timing clock only when enabled. Zero means no observation.
func Mark() int64 {
	if Enabled() {
		return Now()
	}
	return 0
}

// Record emits a timing observation with optional alternating detail keys and values.
func Record(pipelineID int64, stage string, details ...string) {
	if pipelineID > 0 {
		RecordAt(Mark(), pipelineID, stage, details...)
	}
}

// RecordAt emits an observation previously timestamped with Mark, e.g. before
// the database assigned a pipeline ID. Zero timestamps or unset IDs are ignored.
func RecordAt(monoNS, pipelineID int64, stage string, details ...string) {
	if monoNS == 0 || pipelineID <= 0 {
		return
	}
	listeners := subscribers()
	if !logEnabled && len(listeners) == 0 {
		return
	}
	event := Event{PipelineID: pipelineID, MonoNS: monoNS, Stage: stage, PID: processID}
	if len(details) > 0 {
		event.Details = make(map[string]string, len(details)/2)
		for i := 0; i+1 < len(details); i += 2 {
			event.Details[details[i]] = details[i+1]
		}
	}
	if logEnabled {
		// Encode a complete line in one write, independently of the normal log level.
		if err := json.NewEncoder(os.Stderr).Encode(event); err != nil {
			log.Error().Err(err).Msg("could not write pipeline timing event")
		}
	}
	for _, listener := range listeners {
		listener.receive(event)
	}
}

// Outcome returns a trace-safe status without recording error text.
func Outcome(err error) string {
	if err != nil {
		return "error"
	}
	return "ok"
}

type (
	pipelineIDKey      struct{}
	webhookReceivedKey struct{}
)

// WithPipelineID attaches the server's database pipeline ID to an execution context.
func WithPipelineID(ctx context.Context, pipelineID int64) context.Context {
	if pipelineID > 0 && Enabled() {
		return context.WithValue(ctx, pipelineIDKey{}, pipelineID)
	}
	return ctx
}

// PipelineID returns the pipeline ID attached to the execution context, or zero.
func PipelineID(ctx context.Context) int64 {
	if Enabled() {
		id, _ := ctx.Value(pipelineIDKey{}).(int64)
		return id
	}
	return 0
}

// WithWebhookReceived associates a previously marked receipt time with pipeline creation.
func WithWebhookReceived(ctx context.Context, monoNS int64) context.Context {
	if monoNS != 0 {
		return context.WithValue(ctx, webhookReceivedKey{}, monoNS)
	}
	return ctx
}

// WebhookReceived emits the receipt observation once a pipeline ID is available.
func WebhookReceived(ctx context.Context, pipelineID int64) {
	if Enabled() {
		monoNS, _ := ctx.Value(webhookReceivedKey{}).(int64)
		RecordAt(monoNS, pipelineID, "webhook_received")
	}
}
