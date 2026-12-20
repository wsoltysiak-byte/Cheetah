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

package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/wsoltysiak-byte/cheetah/v3/bench/stats"
)

func gitCommit(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, "git", "rev-parse", "--short=9", "HEAD").Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

var csvHeader = []string{
	"section", "pipeline", "kind", "concurrency", "metric", "count",
	"min_ms", "p50_ms", "p95_ms", "p99_ms", "max_ms", "mean_ms", "wall_ms", "completions_per_min",
}

func write(dir, name string, report *Report) (jsonPath, csvPath string, err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", err
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return "", "", err
	}
	jsonPath = filepath.Join(dir, name+".json")
	if err := os.WriteFile(jsonPath, append(data, '\n'), 0o644); err != nil {
		return "", "", err
	}
	csvPath = filepath.Join(dir, name+".csv")
	f, err := os.Create(csvPath)
	if err != nil {
		return "", "", err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	w := csv.NewWriter(f)
	_ = w.Write(csvHeader)
	for _, s := range report.Scenarios {
		_ = w.Write(row("pipeline", s.Pipeline, s.Kind, s.Concurrency, "client_latency", s.Latency, s.WallMS, s.CompletionsPerMin))
		if s.Trace != nil {
			for _, metric := range s.Trace.Metrics {
				_ = w.Write(row("trace", s.Pipeline, s.Kind, s.Concurrency, metric.Name, metric.Summary, 0, 0))
			}
		}
	}
	if loop := report.AgentLoop; loop != nil {
		_ = w.Write(row("agent_loop", "c", "failing", 1, "finish_to_read", loop.FinishToRead, 0, 0))
		_ = w.Write(row("agent_loop", "c", "failing", 1, "trigger_to_read", loop.Total, 0, 0))
	}
	w.Flush()
	return jsonPath, csvPath, w.Error()
}

func row(section, pipeline, kind string, concurrency int, metric string, s stats.Summary, wallMS, perMin float64) []string {
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', 3, 64) }
	r := []string{
		section, pipeline, kind, strconv.Itoa(concurrency), metric, strconv.Itoa(s.Count),
		f(s.MinMS), f(s.P50MS), f(s.P95MS), f(s.P99MS), f(s.MaxMS), f(s.MeanMS), "", "",
	}
	if wallMS > 0 {
		r[12], r[13] = f(wallMS), f(perMin)
	}
	return r
}
