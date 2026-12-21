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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wsoltysiak-byte/cheetah/v3/bench/pipelines"
	"github.com/wsoltysiak-byte/cheetah/v3/bench/rest"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

func testConfig() Config {
	return Config{
		Track: TrackLinuxEPYC, Commit: sha, Branch: "main", RegistryMirror: "none",
		Budget: Budget{CPUCores: 8, MemoryGB: 16, Concurrency: 2},
		Repos:  map[Arm]int64{ArmAlone: 1, ArmBuildKit: 2, ArmDagger: 3}, ColdRuns: 2, WarmRuns: 3,
	}
}

func TestParse(t *testing.T) {
	for _, track := range []string{"linux-epyc", "mac-native", "linux-on-mac"} {
		got, err := ParseTrack(track)
		require.NoError(t, err)
		assert.Equal(t, Track(track), got)
	}
	_, err := ParseTrack("mac")
	assert.ErrorContains(t, err, `unknown hardware track "mac"`)
	_, err = ParseArm("cheetah-earthly")
	assert.ErrorContains(t, err, "unknown arm")
}

func TestFixturesAreEmbedded(t *testing.T) {
	for _, arm := range Arms {
		name := strings.TrimSuffix(strings.TrimPrefix(arm.Fixture(), "bench/pipelines/"), ".yaml")
		data, err := pipelines.Load(name)
		require.NoError(t, err, arm)
		assert.Contains(t, string(data), "bench/pipelines/d", arm)
	}
}

func TestNewPlan(t *testing.T) {
	cfg := testConfig()
	cfg.Commit = strings.ToUpper(sha)
	cfg.Arms = []Arm{ArmDagger, ArmAlone}
	cfg.Repos = map[Arm]int64{ArmDagger: 9}
	plan, err := NewPlan(cfg)
	require.NoError(t, err)
	assert.Equal(t, sha, plan.Commit)
	assert.Equal(t, []ArmPlan{
		{Arm: ArmAlone, Fixture: "bench/pipelines/d_alone.yaml"},
		{Arm: ArmDagger, Fixture: "bench/pipelines/d_dagger.yaml", RepoID: 9},
	}, plan.Arms)
	var alone []PlanStep
	for _, step := range plan.Steps {
		if step.Arm == ArmAlone {
			alone = append(alone, step)
		}
	}
	assert.Equal(t, []PlanStep{
		{Arm: ArmAlone, Phase: PhaseCold, Runs: 1, ResetCache: true},
		{Arm: ArmAlone, Phase: PhaseCold, Runs: 1, ResetCache: true},
		{Arm: ArmAlone, Phase: PhaseWarm, Runs: 2},
		{Arm: ArmAlone, Phase: PhaseWarm, Runs: 1},
	}, alone)
	assert.ErrorContains(t, plan.requireRepos(), `arm "cheetah-alone" has no repo ID`)
}

func TestNewPlanRejects(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*Config)
		want string
	}{
		"short commit":     {func(c *Config) { c.Commit = "0123456" }, "full 40- or 64-character hex SHA"},
		"non-hex commit":   {func(c *Config) { c.Commit = strings.Repeat("g", 40) }, "hex SHA"},
		"track":            {func(c *Config) { c.Track = "" }, "unknown hardware track"},
		"no branch":        {func(c *Config) { c.Branch = " " }, "branch is required"},
		"no mirror":        {func(c *Config) { c.RegistryMirror = "" }, `use "none"`},
		"no cpu":           {func(c *Config) { c.Budget.CPUCores = 0 }, "budget must be positive"},
		"no memory":        {func(c *Config) { c.Budget.MemoryGB = 0 }, "budget must be positive"},
		"no concurrency":   {func(c *Config) { c.Budget.Concurrency = 0 }, "budget must be positive"},
		"no cold runs":     {func(c *Config) { c.ColdRuns = 0 }, "at least 1"},
		"no warm runs":     {func(c *Config) { c.WarmRuns = 0 }, "at least 1"},
		"duplicate arm":    {func(c *Config) { c.Arms = []Arm{ArmAlone, ArmAlone} }, "selected twice"},
		"unknown arm":      {func(c *Config) { c.Arms = []Arm{"x"} }, "unknown arm"},
		"unselected repo":  {func(c *Config) { c.Arms = []Arm{ArmAlone} }, "unselected arm"},
		"negative repo ID": {func(c *Config) { c.Repos[ArmAlone] = -1 }, "invalid repo ID"},
		"shared repo ID":   {func(c *Config) { c.Repos[ArmDagger] = 2 }, "share repo ID 2"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := testConfig()
			tc.edit(&cfg)
			_, err := NewPlan(cfg)
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

// fakeExecutor builds in fixed times and records the order of calls.
type fakeExecutor struct {
	duration func(Request) time.Duration
	fail     func(Request) (Sample, error)

	mu       sync.Mutex
	events   []string
	inFlight int
	maxConc  int
	pipeline int64
}

func (f *fakeExecutor) Prepare(_ context.Context, req Request) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, fmt.Sprintf("reset %s %d", req.Arm, req.Iteration))
	return nil
}

func (f *fakeExecutor) Run(ctx context.Context, req Request) (Sample, error) {
	f.mu.Lock()
	f.inFlight++
	f.maxConc = max(f.maxConc, f.inFlight)
	f.pipeline++
	number := f.pipeline
	f.events = append(f.events, fmt.Sprintf("run %s %s %d", req.Arm, req.Phase, req.Iteration))
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.inFlight--
		f.mu.Unlock()
	}()
	time.Sleep(time.Millisecond)
	if f.fail != nil {
		return f.fail(req)
	}
	return Sample{Duration: f.duration(req), PipelineNumber: number, Commit: req.Commit, Status: "success"}, ctx.Err()
}

func armDurations(req Request) time.Duration {
	cold := map[Arm]time.Duration{ArmAlone: 60 * time.Second, ArmBuildKit: 30 * time.Second, ArmDagger: 40 * time.Second}
	warm := map[Arm]time.Duration{ArmAlone: 12 * time.Second, ArmBuildKit: 3 * time.Second, ArmDagger: 4 * time.Second}
	if req.Phase == PhaseCold {
		return cold[req.Arm] + time.Duration(req.Iteration)*time.Second
	}
	return warm[req.Arm] + time.Duration(req.Iteration)*100*time.Millisecond
}

func mustPlan(t *testing.T, cfg Config) Plan {
	t.Helper()
	plan, err := NewPlan(cfg)
	require.NoError(t, err)
	return plan
}

func TestRun(t *testing.T) {
	exec := &fakeExecutor{duration: armDurations}
	report, err := Run(t.Context(), mustPlan(t, testConfig()), exec)
	require.NoError(t, err)

	assert.LessOrEqual(t, exec.maxConc, 2)
	assert.Equal(t, []string{
		"reset cheetah-alone 1", "run cheetah-alone cold 1",
		"reset cheetah-alone 2", "run cheetah-alone cold 2",
	}, exec.events[:4])
	assert.Len(t, exec.events, 3*(2*2+3))
	for i, arm := range Arms {
		events := exec.events[i*7 : (i+1)*7]
		for _, e := range events[4:] {
			assert.True(t, strings.HasPrefix(e, "run "+string(arm)+" warm "), e)
		}
	}

	require.Len(t, report.Arms, 3)
	assert.Equal(t, Schema, report.Schema)
	assert.Equal(t, TrackLinuxEPYC, report.Track)
	alone, buildkit := report.Arms[0], report.Arms[1]
	assert.Equal(t, 2, alone.Cold.Summary.Count)
	assert.Equal(t, 3, alone.Warm.Summary.Count)
	assert.InDelta(t, 61000, alone.Cold.Summary.P50MS, 0.001)
	assert.InDelta(t, 62000, alone.Cold.Summary.P99MS, 0.001)
	assert.InDelta(t, 12200, alone.Warm.Summary.P50MS, 0.001)
	assert.Equal(t, &Speedup{P50: 1, P95: 1, P99: 1}, alone.Cold.Speedup)
	assert.Equal(t, &Speedup{P50: 1.968, P95: 1.938, P99: 1.938}, buildkit.Cold.Speedup)
	assert.Equal(t, &Speedup{P50: 3.813, P95: 3.727, P99: 3.727}, buildkit.Warm.Speedup)
	assert.Equal(t, []int{1, 2, 3}, []int{buildkit.Warm.Samples[0].Iteration, buildkit.Warm.Samples[1].Iteration, buildkit.Warm.Samples[2].Iteration})
}

func TestRunWithoutBaseline(t *testing.T) {
	cfg := testConfig()
	cfg.Arms = []Arm{ArmBuildKit}
	cfg.Repos = map[Arm]int64{ArmBuildKit: 2}
	report, err := Run(t.Context(), mustPlan(t, cfg), &fakeExecutor{duration: armDurations})
	require.NoError(t, err)
	require.Len(t, report.Arms, 1)
	assert.Nil(t, report.Arms[0].Cold.Speedup)

	var md bytes.Buffer
	require.NoError(t, report.WriteMarkdown(&md))
	assert.Contains(t, md.String(), "| cheetah-buildkit | `bench/pipelines/d_buildkit.yaml` | 2 | 31000.0 | 32000.0 | 32000.0 | — | — | — |")
}

func TestRunRejects(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*Config)
		fail func(Request) (Sample, error)
		want string
	}{
		"missing repo": {edit: func(c *Config) { delete(c.Repos, ArmDagger) }, want: `arm "cheetah-dagger" has no repo ID`},
		"failed pipeline": {fail: func(r Request) (Sample, error) {
			return Sample{Duration: time.Second, PipelineNumber: 7, Commit: r.Commit, Status: "failure"}, nil
		}, want: `cheetah-alone cold run 1: pipeline 7 finished with status "failure"`},
		"other commit": {fail: func(r Request) (Sample, error) {
			return Sample{Duration: time.Second, PipelineNumber: 7, Commit: strings.Repeat("f", 40), Status: "success"}, nil
		}, want: "ran commit"},
		"executor error": {fail: func(r Request) (Sample, error) {
			if r.Phase == PhaseWarm && r.Iteration == 2 {
				return Sample{}, errors.New("HTTP 500")
			}
			if r.Phase == PhaseWarm {
				return Sample{}, context.Canceled
			}
			return Sample{Duration: time.Second, PipelineNumber: 7, Commit: r.Commit, Status: "success"}, nil
		}, want: "cheetah-alone warm run 2: HTTP 500"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := testConfig()
			if tc.edit != nil {
				tc.edit(&cfg)
			}
			_, err := Run(t.Context(), mustPlan(t, cfg), &fakeExecutor{duration: armDurations, fail: tc.fail})
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

type resetFails struct{ fakeExecutor }

func (*resetFails) Prepare(context.Context, Request) error { return errors.New("prune failed") }

func TestRunStopsWhenResetFails(t *testing.T) {
	exec := &resetFails{fakeExecutor{duration: armDurations}}
	_, err := Run(t.Context(), mustPlan(t, testConfig()), exec)
	assert.ErrorContains(t, err, "cheetah-alone cold run 1: reset cache: prune failed")
	assert.Empty(t, exec.events)
}

func runReport(t *testing.T, edit func(*Config)) Report {
	t.Helper()
	cfg := testConfig()
	edit(&cfg)
	report, err := Run(t.Context(), mustPlan(t, cfg), &fakeExecutor{duration: armDurations})
	require.NoError(t, err)
	return report
}

func TestMerge(t *testing.T) {
	buildkit := runReport(t, func(c *Config) { c.Arms, c.Repos = []Arm{ArmBuildKit}, map[Arm]int64{ArmBuildKit: 2} })
	alone := runReport(t, func(c *Config) { c.Arms, c.Repos = []Arm{ArmAlone}, map[Arm]int64{ArmAlone: 1} })

	// Round-trip through JSON, as the CLI does.
	data, err := json.Marshal(buildkit)
	require.NoError(t, err)
	var decoded Report
	require.NoError(t, json.Unmarshal(data, &decoded))

	merged, err := Merge(decoded, alone)
	require.NoError(t, err)
	require.Len(t, merged.Arms, 2)
	assert.Equal(t, ArmAlone, merged.Arms[0].Arm)
	assert.Equal(t, &Speedup{P50: 1.968, P95: 1.938, P99: 1.938}, merged.Arms[1].Cold.Speedup)
	assert.False(t, merged.StartedAt.After(alone.StartedAt))
	assert.False(t, merged.FinishedAt.Before(alone.FinishedAt))
}

func TestMergeRejects(t *testing.T) {
	base := runReport(t, func(c *Config) { c.Arms, c.Repos = []Arm{ArmAlone}, map[Arm]int64{ArmAlone: 1} })
	other := func(edit func(*Config)) Report {
		return runReport(t, func(c *Config) {
			c.Arms, c.Repos = []Arm{ArmDagger}, map[Arm]int64{ArmDagger: 3}
			edit(c)
		})
	}
	for name, tc := range map[string]struct {
		report Report
		want   string
	}{
		"linux-epyc vs mac-native": {other(func(c *Config) { c.Track = TrackMacNative }), `cannot compare hardware tracks "linux-epyc" and "mac-native"`},
		"commit":                   {other(func(c *Config) { c.Commit = strings.Repeat("a", 40) }), "commit"},
		"branch":                   {other(func(c *Config) { c.Branch = "dev" }), "branch"},
		"mirror":                   {other(func(c *Config) { c.RegistryMirror = "hub:5000" }), "registry mirror"},
		"budget":                   {other(func(c *Config) { c.Budget.MemoryGB = 32 }), "budget"},
		"runs":                     {other(func(c *Config) { c.WarmRuns = 4 }), "warm runs differ"},
		"duplicate arm":            {base, "appears in more than one report"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Merge(base, tc.report)
			assert.ErrorContains(t, err, tc.want)
		})
	}

	linuxOnMac := runReport(t, func(c *Config) {
		c.Track, c.Arms, c.Repos = TrackLinuxOnMac, []Arm{ArmAlone}, map[Arm]int64{ArmAlone: 1}
	})
	macNative := runReport(t, func(c *Config) {
		c.Track, c.Arms, c.Repos = TrackMacNative, []Arm{ArmDagger}, map[Arm]int64{ArmDagger: 3}
	})
	_, err := Merge(linuxOnMac, macNative)
	assert.ErrorContains(t, err, `cannot compare hardware tracks "linux-on-mac" and "mac-native"`)

	incomplete := base
	incomplete.Arms = []ArmResult{base.Arms[0]}
	incomplete.Arms[0].Warm.Samples = incomplete.Arms[0].Warm.Samples[:1]
	_, err = Merge(incomplete)
	assert.ErrorContains(t, err, "has 2 cold and 1 warm samples")

	unknown := base
	unknown.Track = "linux-vm"
	_, err = Merge(unknown)
	assert.ErrorContains(t, err, "unknown hardware track")

	_, err = Merge()
	assert.ErrorContains(t, err, "no reports")
}

func TestRunRejectsTamperedSchedule(t *testing.T) {
	plan := mustPlan(t, testConfig())
	plan.Steps[0].ResetCache = false
	exec := &fakeExecutor{duration: armDurations}
	_, err := Run(t.Context(), plan, exec)
	assert.ErrorContains(t, err, "invalid plan")
	assert.Empty(t, exec.events)
}

func TestPendingRendersWithoutMetrics(t *testing.T) {
	plan := mustPlan(t, testConfig())
	report := plan.newReport()
	// Even stale metrics must not leak into an unmeasured row.
	report.Arms[0].Cold.Summary.P50MS = 1234
	data, err := json.Marshal(report)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"status":"PENDING"`)
	assert.NotContains(t, string(data), `"summary"`)
	assert.NotContains(t, string(data), `"speedup_vs_alone"`)

	var md bytes.Buffer
	require.NoError(t, report.WriteMarkdown(&md))
	assert.Contains(t, md.String(), "| cheetah-alone | `bench/pipelines/d_alone.yaml` | PENDING | PENDING | PENDING | PENDING | PENDING | PENDING | PENDING |")
	assert.NotContains(t, md.String(), "1234.0")
	assert.NotContains(t, md.String(), "0001-01-01")
}

func TestWriteMarkdown(t *testing.T) {
	report := runReport(t, func(*Config) {})
	var md bytes.Buffer
	require.NoError(t, report.WriteMarkdown(&md))
	out := md.String()
	assert.Contains(t, out, "# Phase 4 A/B: Pipeline D on linux-epyc")
	assert.Contains(t, out, "| Budget | 8 CPU cores, 16 GB memory, concurrency 2 |")
	assert.Contains(t, out, "## Cold builds (empty cache)")
	assert.Contains(t, out, "## Warm builds (cache populated)")
	assert.Contains(t, out, "| cheetah-alone | `bench/pipelines/d_alone.yaml` | 2 | 61000.0 | 62000.0 | 62000.0 | 1.00× | 1.00× | 1.00× |")
	assert.Contains(t, out, "| cheetah-buildkit | `bench/pipelines/d_buildkit.yaml` | 3 | 3200.0 | 3300.0 | 3300.0 | 3.81× | 3.73× | 3.73× |")
}

func TestRESTExecutor(t *testing.T) {
	var (
		mu      sync.Mutex
		polls   int
		trigger struct {
			Branch    string            `json:"branch"`
			Variables map[string]string `json:"variables"`
		}
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		assert.Equal(t, "Bearer secret", r.Header.Get("Authorization"))
		switch r.Method + " " + r.URL.Path {
		case "POST /api/repos/2/pipelines":
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&trigger))
			fmt.Fprint(w, `{"id":10,"number":4,"status":"pending","commit":"`+sha+`"}`)
		case "GET /api/repos/2/pipelines/4":
			polls++
			status := "running"
			if polls > 1 {
				status = "success"
			}
			fmt.Fprintf(w, `{"id":10,"number":4,"status":%q,"commit":%q}`, status, sha)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	client, err := rest.New(srv.URL, "secret")
	require.NoError(t, err)

	var resets []Request
	exec := RESTExecutor{Client: client, Poll: time.Millisecond, Reset: func(_ context.Context, req Request) error {
		resets = append(resets, req)
		return nil
	}}
	req := Request{Arm: ArmBuildKit, RepoID: 2, Branch: "main", Commit: sha, Phase: PhaseWarm, Iteration: 1}
	require.NoError(t, exec.Prepare(t.Context(), req))
	assert.Equal(t, []Request{req}, resets)

	sample, err := exec.Run(t.Context(), req)
	require.NoError(t, err)
	assert.Equal(t, int64(4), sample.PipelineNumber)
	assert.Equal(t, "success", sample.Status)
	assert.Equal(t, sha, sample.Commit)
	assert.Positive(t, sample.Duration)
	mu.Lock()
	assert.Equal(t, 2, polls)
	assert.Equal(t, "main", trigger.Branch)
	assert.Equal(t, map[string]string{"CHEETAH_BENCH_AB_ARM": "cheetah-buildkit", "CHEETAH_BENCH_AB_PHASE": "warm"}, trigger.Variables)
	mu.Unlock()

	assert.ErrorContains(t, RESTExecutor{Client: client}.Prepare(t.Context(), req), "no cache reset configured")

	req.RepoID = 3
	_, err = exec.Run(t.Context(), req)
	assert.ErrorContains(t, err, "HTTP 404")
}
