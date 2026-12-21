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

package ab

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/wsoltysiak-byte/cheetah/v3/bench/stats"
)

// Report is the result of one comparison on one hardware track.
type Report struct {
	Schema         string      `json:"schema"`
	Track          Track       `json:"track"`
	Commit         string      `json:"commit"`
	Branch         string      `json:"branch"`
	RegistryMirror string      `json:"registry_mirror"`
	Budget         Budget      `json:"budget"`
	ColdRuns       int         `json:"cold_runs"`
	WarmRuns       int         `json:"warm_runs"`
	StartedAt      time.Time   `json:"started_at,omitzero"`
	FinishedAt     time.Time   `json:"finished_at,omitzero"`
	Arms           []ArmResult `json:"arms"`
}

type ArmResult struct {
	ArmPlan
	Cold PhaseResult `json:"cold"`
	Warm PhaseResult `json:"warm"`
}

type PhaseResult struct {
	Summary stats.Summary `json:"summary"`
	// Speedup is nil when the report has no cheetah-alone baseline.
	Speedup *Speedup       `json:"speedup_vs_alone,omitempty"`
	Samples []SampleRecord `json:"samples"`
}

// Speedup is the cheetah-alone percentile divided by the arm's percentile;
// values above 1 mean the arm is faster.
type Speedup struct {
	P50 float64 `json:"p50"`
	P95 float64 `json:"p95"`
	P99 float64 `json:"p99"`
}

type SampleRecord struct {
	Iteration      int     `json:"iteration"`
	DurationMS     float64 `json:"duration_ms"`
	PipelineNumber int64   `json:"pipeline_number"`
	Commit         string  `json:"commit"`
	Status         string  `json:"status"`
}

// MarshalJSON omits metrics altogether for phases that have not run.
func (p PhaseResult) MarshalJSON() ([]byte, error) {
	payload := struct {
		Status  string         `json:"status"`
		Summary *stats.Summary `json:"summary,omitempty"`
		Speedup *Speedup       `json:"speedup_vs_alone,omitempty"`
		Samples []SampleRecord `json:"samples"`
	}{Status: "PENDING", Samples: p.Samples}
	if len(p.Samples) > 0 {
		payload.Status, payload.Summary, payload.Speedup = "COMPLETE", &p.Summary, p.Speedup
	}
	return json.Marshal(payload)
}

func (p Plan) newReport() Report {
	r := Report{
		Schema: p.Schema, Track: p.Track, Commit: p.Commit, Branch: p.Branch, RegistryMirror: p.RegistryMirror,
		Budget: p.Budget, ColdRuns: p.ColdRuns, WarmRuns: p.WarmRuns, Arms: make([]ArmResult, len(p.Arms)),
	}
	for i, arm := range p.Arms {
		r.Arms[i].ArmPlan = arm
	}
	return r
}

// WriteMarkdown renders the plan with unmeasured results marked PENDING.
func (p Plan) WriteMarkdown(w io.Writer) error {
	return p.newReport().WriteMarkdown(w)
}

// summarize recomputes summaries and speedups from the samples.
func (r *Report) summarize() {
	for i := range r.Arms {
		for _, phase := range []*PhaseResult{&r.Arms[i].Cold, &r.Arms[i].Warm} {
			durations := make([]time.Duration, len(phase.Samples))
			for j, s := range phase.Samples {
				durations[j] = time.Duration(math.Round(s.DurationMS * float64(time.Millisecond)))
			}
			phase.Summary = stats.Summarize(durations)
			phase.Speedup = nil
		}
	}
	i := slices.IndexFunc(r.Arms, func(a ArmResult) bool { return a.Arm == ArmAlone })
	if i < 0 {
		return
	}
	baseCold, baseWarm := r.Arms[i].Cold.Summary, r.Arms[i].Warm.Summary
	for i := range r.Arms {
		r.Arms[i].Cold.Speedup = speedup(baseCold, r.Arms[i].Cold.Summary)
		r.Arms[i].Warm.Speedup = speedup(baseWarm, r.Arms[i].Warm.Summary)
	}
}

func speedup(base, arm stats.Summary) *Speedup {
	if base.Count == 0 || arm.Count == 0 || arm.P50MS <= 0 || arm.P95MS <= 0 || arm.P99MS <= 0 {
		return nil
	}
	const roundScale = 1000
	ratio := func(b, a float64) float64 { return math.Round(b/a*roundScale) / roundScale }
	return &Speedup{P50: ratio(base.P50MS, arm.P50MS), P95: ratio(base.P95MS, arm.P95MS), P99: ratio(base.P99MS, arm.P99MS)}
}

// Merge combines reports of different arms, for example arms run in separate
// sessions. All reports must share the hardware track, commit, branch,
// registry mirror, budget and run counts, and each arm may appear only once.
func Merge(reports ...Report) (Report, error) {
	if len(reports) == 0 {
		return Report{}, errors.New("no reports to merge")
	}
	first := reports[0]
	merged := first
	merged.Arms = nil
	for n, r := range reports {
		if err := r.validate(); err != nil {
			return Report{}, fmt.Errorf("report %d: %w", n+1, err)
		}
		switch {
		case r.Track != first.Track:
			return Report{}, fmt.Errorf("report %d: cannot compare hardware tracks %q and %q in one report", n+1, first.Track, r.Track)
		case r.Commit != first.Commit:
			return Report{}, fmt.Errorf("report %d: commit %s differs from %s", n+1, r.Commit, first.Commit)
		case r.Branch != first.Branch:
			return Report{}, fmt.Errorf("report %d: branch %q differs from %q", n+1, r.Branch, first.Branch)
		case r.RegistryMirror != first.RegistryMirror:
			return Report{}, fmt.Errorf("report %d: registry mirror %q differs from %q", n+1, r.RegistryMirror, first.RegistryMirror)
		case r.Budget != first.Budget:
			return Report{}, fmt.Errorf("report %d: budget %s differs from %s", n+1, r.Budget, first.Budget)
		case r.ColdRuns != first.ColdRuns || r.WarmRuns != first.WarmRuns:
			return Report{}, fmt.Errorf("report %d: %d cold/%d warm runs differ from %d/%d", n+1, r.ColdRuns, r.WarmRuns, first.ColdRuns, first.WarmRuns)
		}
		for _, arm := range r.Arms {
			if slices.ContainsFunc(merged.Arms, func(a ArmResult) bool { return a.Arm == arm.Arm }) {
				return Report{}, fmt.Errorf("report %d: arm %q appears in more than one report", n+1, arm.Arm)
			}
			merged.Arms = append(merged.Arms, arm)
		}
		if r.StartedAt.Before(merged.StartedAt) {
			merged.StartedAt = r.StartedAt
		}
		if r.FinishedAt.After(merged.FinishedAt) {
			merged.FinishedAt = r.FinishedAt
		}
	}
	slices.SortFunc(merged.Arms, func(a, b ArmResult) int { return slices.Index(Arms, a.Arm) - slices.Index(Arms, b.Arm) })
	merged.summarize()
	return merged, nil
}

func (r Report) validate() error {
	if r.Schema != Schema {
		return fmt.Errorf("schema %q, want %q", r.Schema, Schema)
	}
	if _, err := ParseTrack(string(r.Track)); err != nil {
		return err
	}
	if _, err := parseCommit(r.Commit); err != nil {
		return err
	}
	if r.Budget.CPUCores < 1 || r.Budget.MemoryGB < 1 || r.Budget.Concurrency < 1 ||
		r.ColdRuns < 1 || r.WarmRuns < 1 {
		return errors.New("invalid budget or run counts")
	}
	if len(r.Arms) == 0 {
		return errors.New("no arms")
	}
	for _, arm := range r.Arms {
		if _, err := ParseArm(string(arm.Arm)); err != nil {
			return err
		}
		if len(arm.Cold.Samples) != r.ColdRuns || len(arm.Warm.Samples) != r.WarmRuns {
			return fmt.Errorf("arm %q has %d cold and %d warm samples, want %d and %d",
				arm.Arm, len(arm.Cold.Samples), len(arm.Warm.Samples), r.ColdRuns, r.WarmRuns)
		}
		if arm.Fixture != arm.Arm.Fixture() {
			return fmt.Errorf("arm %q has unexpected fixture %q", arm.Arm, arm.Fixture)
		}
		for _, phase := range []PhaseResult{arm.Cold, arm.Warm} {
			for i, sample := range phase.Samples {
				if sample.Commit != r.Commit || sample.Status != statusSuccess || sample.Iteration != i+1 ||
					!(sample.DurationMS > 0) || sample.DurationMS >= float64(math.MaxInt64)/float64(time.Millisecond) {
					return fmt.Errorf("arm %q has invalid sample at iteration %d", arm.Arm, i+1)
				}
			}
		}
	}
	return nil
}

// WriteMarkdown writes the comparison tables.
func (r Report) WriteMarkdown(w io.Writer) error {
	b := bufio.NewWriter(w)
	fmt.Fprintf(b, "# Phase 4 A/B: Pipeline D on %s\n\n", r.Track)
	fmt.Fprintln(b, "| | |\n|---|---|")
	fmt.Fprintf(b, "| Hardware track | `%s` |\n", r.Track)
	fmt.Fprintf(b, "| Commit | `%s` |\n", r.Commit)
	fmt.Fprintf(b, "| Branch | `%s` |\n", r.Branch)
	fmt.Fprintf(b, "| Registry mirror | `%s` |\n", r.RegistryMirror)
	fmt.Fprintf(b, "| Budget | %s |\n", r.Budget)
	fmt.Fprintf(b, "| Runs per arm | %d cold (cache reset before each), %d warm |\n", r.ColdRuns, r.WarmRuns)
	if r.StartedAt.IsZero() {
		fmt.Fprintln(b, "| Started / finished | PENDING (not yet run) |")
	} else {
		fmt.Fprintf(b, "| Started / finished | %s / %s |\n", r.StartedAt.Format(time.RFC3339), r.FinishedAt.Format(time.RFC3339))
	}
	fmt.Fprintln(b, "\n| Arm | Cheetah repo ID |\n|---|---:|")
	for _, arm := range r.Arms {
		if arm.RepoID == 0 {
			fmt.Fprintf(b, "| %s | Unbound |\n", arm.Arm)
		} else {
			fmt.Fprintf(b, "| %s | %d |\n", arm.Arm, arm.RepoID)
		}
	}
	for _, phase := range []struct {
		title string
		get   func(ArmResult) PhaseResult
	}{
		{"Cold builds (empty cache)", func(a ArmResult) PhaseResult { return a.Cold }},
		{"Warm builds (cache populated)", func(a ArmResult) PhaseResult { return a.Warm }},
	} {
		fmt.Fprintf(b, "\n## %s\n\n", phase.title)
		fmt.Fprintln(b, "| Arm | Fixture | n | p50 ms | p95 ms | p99 ms | p50 speedup | p95 speedup | p99 speedup |")
		fmt.Fprintln(b, "|---|---|---:|---:|---:|---:|---:|---:|---:|")
		for _, arm := range r.Arms {
			p := phase.get(arm)
			if len(p.Samples) == 0 {
				fmt.Fprintf(b, "| %s | `%s` | PENDING | PENDING | PENDING | PENDING | PENDING | PENDING | PENDING |\n", arm.Arm, arm.Fixture)
				continue
			}
			s := p.Summary
			fmt.Fprintf(b, "| %s | `%s` | %d | %s | %s | %s | %s | %s | %s |\n", arm.Arm, arm.Fixture, s.Count,
				num(s.P50MS), num(s.P95MS), num(s.P99MS), ratio(p.Speedup, func(s *Speedup) float64 { return s.P50 }),
				ratio(p.Speedup, func(s *Speedup) float64 { return s.P95 }), ratio(p.Speedup, func(s *Speedup) float64 { return s.P99 }))
		}
	}
	fmt.Fprintln(b, "\nLatency runs from the trigger request until polling sees the terminal state. Speedup is the `cheetah-alone` percentile divided by the arm's; above 1 is faster. `—` means no comparable baseline. `PENDING` means not yet run.")
	return b.Flush()
}

func num(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }

func ratio(s *Speedup, get func(*Speedup) float64) string {
	if s == nil {
		return "—"
	}
	return strconv.FormatFloat(get(s), 'f', 2, 64) + "×"
}
