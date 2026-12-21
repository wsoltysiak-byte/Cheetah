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

// Package trace collects and summarizes CHEETAH_TRACE_PIPELINE_TIMING events.
package trace

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wsoltysiak-byte/cheetah/v3/bench/stats"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/timing"
)

type Collector struct {
	mu     sync.Mutex
	events map[int64][]timing.Event
}

func NewCollector() *Collector {
	return &Collector{events: make(map[int64][]timing.Event)}
}

// Add is safe as a timing.Capture receiver.
func (c *Collector) Add(event timing.Event) {
	c.mu.Lock()
	c.events[event.PipelineID] = append(c.events[event.PipelineID], event)
	c.mu.Unlock()
}

func (c *Collector) Events(pipelineID int64) []timing.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.events[pipelineID])
}

// Find returns the first stage observation for a pipeline.
func (c *Collector) Find(pipelineID int64, stage string) (timing.Event, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, event := range c.events[pipelineID] {
		if event.Stage == stage {
			return event, true
		}
	}
	return timing.Event{}, false
}

// Parse reads timing JSON lines from mixed server or agent output.
func (c *Collector) Parse(r io.Reader) error {
	const (
		initialLineBuffer = 64 << 10
		maxLineSize       = 1 << 20
	)
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, initialLineBuffer), maxLineSize)
	for line := 1; scanner.Scan(); line++ {
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 || raw[0] != '{' || !bytes.Contains(raw, []byte(`"mono_ns"`)) {
			continue
		}
		var event timing.Event
		if err := json.Unmarshal(raw, &event); err != nil {
			return fmt.Errorf("timing line %d: %w", line, err)
		}
		if event.PipelineID > 0 && event.MonoNS > 0 && event.Stage != "" {
			c.Add(event)
		}
	}
	return scanner.Err()
}

type pair struct {
	name, from, to   string
	fromLast, toLast bool
}

// Pairs are measured only when both events came from one process clock.
var pairs = []pair{
	{name: "webhook_to_pipeline_inserted", from: "webhook_received", to: "pipeline_inserted"},
	{name: "webhook_to_first_step_start", from: "webhook_received", to: "step_start"},
	{name: "pipeline_inserted_to_config_fetch_return", from: "pipeline_inserted", to: "config_fetch_return"},
	{name: "pipeline_inserted_to_enqueue_start", from: "pipeline_inserted", to: "enqueue_start"},
	{name: "enqueue_start_to_start_pipeline_return", from: "enqueue_start", to: "start_pipeline_return"},
	{name: "queue_to_start_server_next_return", from: "enqueue_start", to: "server_next_return"},
	{name: "queue_to_start_agent_next_return", from: "enqueue_start", to: "next_return"},
	{name: "next_return_to_setup_workflow_return", from: "next_return", to: "setup_workflow_return"},
	{name: "setup_workflow_return_to_first_step_start", from: "setup_workflow_return", to: "step_start"},
	{name: "pipeline_inserted_to_first_step_start", from: "pipeline_inserted", to: "step_start"},
	{name: "last_step_exit_to_done_return", from: "step_exit", to: "done_return", fromLast: true},
	{name: "last_step_exit_to_last_log_delivery", from: "step_exit", to: "log_delivery", fromLast: true, toLast: true},
	{name: "run_finish_to_server_done_return", from: "run_finish", to: "server_done_return"},
	{name: "run_finish_to_agent_done_return", from: "run_finish", to: "done_return"},
	{name: "pipeline_inserted_to_run_finish", from: "pipeline_inserted", to: "run_finish"},
}

type Metric struct {
	Name string `json:"name"`
	stats.Summary
}

type Analysis struct {
	Metrics []Metric       `json:"metrics"`
	Counts  map[string]int `json:"event_counts,omitempty"`
}

// Analyze summarizes stage gaps and per-step durations across the given pipelines.
func (c *Collector) Analyze(pipelineIDs []int64) Analysis {
	samples := make(map[string][]time.Duration)
	counts := make(map[string]int)
	for _, id := range pipelineIDs {
		events := c.Events(id)
		slices.SortStableFunc(events, func(a, b timing.Event) int {
			if a.PID != b.PID {
				return cmp.Compare(a.PID, b.PID)
			}
			return cmp.Compare(a.MonoNS, b.MonoNS)
		})
		for _, p := range pairs {
			if d, ok := gap(events, p); ok {
				samples[p.name] = append(samples[p.name], d)
			}
		}
		stepGaps(events, "step_start", "step_exit", "step:", samples)
		stepGaps(events, "image_prepare_start", "image_prepare_return", "image_prepare:", samples)
		stepGaps(events, "image_pull_start", "image_pull_return", "image_pull:", samples)
		for _, event := range events {
			counts[event.Stage]++
			if event.Stage == "image_cache" {
				counts["image_cache_"+event.Details["cache"]]++
			}
		}
	}
	names := make([]string, 0, len(samples))
	for name := range samples {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int {
		ai, bi := pairIndex(a), pairIndex(b)
		if ai != bi {
			return ai - bi
		}
		return strings.Compare(a, b)
	})
	analysis := Analysis{Metrics: make([]Metric, 0, len(names))}
	for _, name := range names {
		analysis.Metrics = append(analysis.Metrics, Metric{Name: name, Summary: stats.Summarize(samples[name])})
	}
	if len(counts) > 0 {
		analysis.Counts = counts
	}
	return analysis
}

func pairIndex(name string) int {
	for i, p := range pairs {
		if p.name == name {
			return i
		}
	}
	return len(pairs)
}

func gap(events []timing.Event, p pair) (time.Duration, bool) {
	for _, from := range pick(events, p.from, p.fromLast) {
		for _, to := range pick(events, p.to, p.toLast) {
			if from.PID == to.PID {
				return time.Duration(to.MonoNS - from.MonoNS), true
			}
		}
	}
	return 0, false
}

// pick returns per-process first or last observations of a stage.
func pick(events []timing.Event, stage string, last bool) []timing.Event {
	var picked []timing.Event
	for _, event := range events {
		if event.Stage != stage {
			continue
		}
		if n := len(picked); n > 0 && picked[n-1].PID == event.PID {
			if last {
				picked[n-1] = event
			}
			continue
		}
		picked = append(picked, event)
	}
	return picked
}

func stepGaps(events []timing.Event, startStage, endStage, prefix string, samples map[string][]time.Duration) {
	type key struct {
		pid  int
		step string
	}
	starts := make(map[key]timing.Event)
	for _, event := range events {
		k := key{event.PID, event.Details["step_id"]}
		if k.step == "" {
			continue
		}
		switch event.Stage {
		case startStage:
			starts[k] = event
		case endStage:
			if start, ok := starts[k]; ok {
				name := prefix + event.Details["step"]
				samples[name] = append(samples[name], time.Duration(event.MonoNS-start.MonoNS))
				delete(starts, k)
			}
		}
	}
}
