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
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wsoltysiak-byte/cheetah/v3/bench/agentloop"
	"github.com/wsoltysiak-byte/cheetah/v3/bench/local"
	"github.com/wsoltysiak-byte/cheetah/v3/bench/rest"
	"github.com/wsoltysiak-byte/cheetah/v3/bench/stats"
	"github.com/wsoltysiak-byte/cheetah/v3/bench/trace"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/timing"
)

type Report struct {
	Commit      string      `json:"commit"`
	Mode        string      `json:"mode"`
	StartedAt   time.Time   `json:"started_at"`
	DurationS   float64     `json:"duration_s"`
	Environment Environment `json:"environment"`
	Settings    Settings    `json:"settings"`
	Scenarios   []*Scenario `json:"scenarios"`
	AgentLoop   *AgentLoop  `json:"agent_loop,omitempty"`
	Notes       []string    `json:"notes"`
}

type Settings struct {
	Branch             string  `json:"branch"`
	PollMS             float64 `json:"poll_ms"`
	AgentPollMS        float64 `json:"agent_poll_ms"`
	ForgeFileDelayMS   float64 `json:"forge_file_delay_ms"`
	ForgeDirDelayMS    float64 `json:"forge_dir_delay_ms"`
	ForgeStatusDelayMS float64 `json:"forge_status_delay_ms"`
	Concurrency        []int   `json:"throughput_concurrency"`
	Rounds             int     `json:"throughput_rounds"`
}

type Scenario struct {
	Pipeline          string          `json:"pipeline"`
	Kind              string          `json:"kind"`
	Concurrency       int             `json:"concurrency"`
	Trigger           string          `json:"trigger"`
	Latency           stats.Summary   `json:"client_latency"`
	WallMS            float64         `json:"wall_ms"`
	CompletionsPerMin float64         `json:"completions_per_min"`
	Trace             *trace.Analysis `json:"trace,omitempty"`
	Runs              []Run           `json:"runs"`
}

type Run struct {
	PipelineID     int64             `json:"pipeline_id"`
	PipelineNumber int64             `json:"pipeline_number"`
	Status         model.StatusValue `json:"status"`
	LatencyMS      float64           `json:"latency_ms"`
	APICalls       int               `json:"api_calls"`
}

type AgentLoop struct {
	Runs           []agentloop.Result `json:"runs"`
	FinishToRead   stats.Summary      `json:"finish_to_read"`
	Total          stats.Summary      `json:"trigger_to_read"`
	APICalls       []int              `json:"api_calls"`
	LogFetches     []int              `json:"log_fetches"`
	FinalLogBytes  []int              `json:"final_log_body_bytes"`
	ResponseBytes  []int64            `json:"response_body_bytes"`
	Base64JSONLogs bool               `json:"base64_json_logs"`
}

type runner struct {
	cfg       config
	client    *rest.Client
	repos     map[string]int64
	collector *trace.Collector
	server    *local.Server
}

func execute(ctx context.Context, cfg config) (_ *Report, err error) {
	started := time.Now()
	report := &Report{Commit: cfg.commit, StartedAt: started.UTC(), Environment: environment(cfg.local), Settings: Settings{
		Branch: cfg.branch, PollMS: msf(cfg.poll), AgentPollMS: msf(cfg.agentPoll), ForgeFileDelayMS: msf(cfg.fileDelay), ForgeDirDelayMS: msf(cfg.dirDelay),
		ForgeStatusDelayMS: msf(cfg.statusDelay), Concurrency: cfg.levels, Rounds: cfg.rounds,
	}}
	r := &runner{cfg: cfg, collector: trace.NewCollector()}
	if cfg.local {
		report.Mode = "local"
		stop := timing.Capture(r.collector.Add)
		defer stop()
		r.server, err = local.Start(ctx, local.Options{
			FileDelay: cfg.fileDelay, DirDelay: cfg.dirDelay, StatusDelay: cfg.statusDelay, Concurrency: slices.Max(append([]int{1}, cfg.levels...)),
		})
		if err != nil {
			return nil, fmt.Errorf("start local benchmark server: %w", err)
		}
		defer func() { err = errors.Join(err, r.closeServer()) }()
		r.repos = r.server.RepoIDs
		r.client, err = rest.New(r.server.URL, r.server.Token)
	} else {
		report.Mode = "external"
		r.repos = cfg.repos
		r.client, err = rest.New(cfg.server, cfg.token)
	}
	if err != nil {
		return nil, err
	}

	if cfg.pipelines["a"] {
		if err := report.add(r.sequential(ctx, "a", "sequential", cfg.runs)); err != nil {
			return nil, err
		}
		if r.server != nil && cfg.webhookRuns > 0 {
			if err := report.add(r.sequential(ctx, "a", "webhook", cfg.webhookRuns)); err != nil {
				return nil, err
			}
		}
	}
	if cfg.pipelines["b"] {
		// Exclude a first-use run so B measures a warm image and build cache.
		if _, err := r.sequential(ctx, "b", "warmup", 1); err != nil {
			return nil, err
		}
		if err := report.add(r.sequential(ctx, "b", "sequential", cfg.runs)); err != nil {
			return nil, err
		}
	}
	if cfg.pipelines["c"] {
		for _, phase := range [...]struct {
			kind string
			runs int
		}{
			{"cold", 1},
			{"first-warm", 1},
			{"repeated-unchanged", cfg.coldRuns - minCRuns},
		} {
			if phase.runs > 0 {
				if err := report.add(r.sequential(ctx, "c", phase.kind, phase.runs)); err != nil {
					return nil, err
				}
			}
		}
	}
	for _, name := range []string{"a", "b"} {
		if !cfg.pipelines[name] {
			continue
		}
		for _, level := range cfg.levels {
			if err := report.add(r.throughput(ctx, name, level)); err != nil {
				return nil, err
			}
		}
	}
	if cfg.agentRuns > 0 {
		if report.AgentLoop, err = r.agentLoop(ctx); err != nil {
			return nil, err
		}
	}

	if err := r.closeServer(); err != nil {
		return nil, err
	}
	if cfg.traceLog != "" {
		if err := r.parseTraceLog(); err != nil {
			return nil, err
		}
	}
	for _, scenario := range report.Scenarios {
		ids := make([]int64, len(scenario.Runs))
		for i, run := range scenario.Runs {
			ids[i] = run.PipelineID
		}
		if analysis := r.collector.Analyze(ids); len(analysis.Metrics) > 0 || len(analysis.Counts) > 0 {
			scenario.Trace = &analysis
		}
	}
	report.Notes = notes(cfg)
	report.DurationS = time.Since(started).Seconds()
	return report, nil
}

func (r *runner) closeServer() error {
	if r.server == nil {
		return nil
	}
	srv := r.server
	r.server = nil
	return srv.Close()
}

func (r *runner) parseTraceLog() error {
	f, err := os.Open(r.cfg.traceLog)
	if err != nil {
		return err
	}
	defer f.Close()
	return r.collector.Parse(f)
}

func (report *Report) add(scenario *Scenario, err error) error {
	if err != nil {
		return err
	}
	report.Scenarios = append(report.Scenarios, scenario)
	return nil
}

func (r *runner) sequential(ctx context.Context, pipeline, kind string, n int) (*Scenario, error) {
	s := &Scenario{Pipeline: pipeline, Kind: kind, Concurrency: 1, Trigger: "rest"}
	if kind == "webhook" {
		s.Trigger = "webhook"
	}
	start := time.Now()
	for range n {
		run, err := r.once(ctx, pipeline, s.Trigger)
		if err != nil {
			return nil, fmt.Errorf("pipeline %s %s: %w", pipeline, kind, err)
		}
		s.Runs = append(s.Runs, run)
	}
	s.finish(time.Since(start))
	return s, nil
}

func (r *runner) throughput(ctx context.Context, pipeline string, concurrency int) (*Scenario, error) {
	s := &Scenario{Pipeline: pipeline, Kind: "throughput", Concurrency: concurrency, Trigger: "rest"}
	start := time.Now()
	for range r.cfg.rounds {
		ctx, cancel := context.WithCancelCause(ctx)
		runs := make([]Run, concurrency)
		errs := make([]error, concurrency)
		var wg sync.WaitGroup
		for i := range concurrency {
			wg.Go(func() {
				runs[i], errs[i] = r.once(ctx, pipeline, "rest")
				if errs[i] != nil {
					cancel(nil)
				}
			})
		}
		wg.Wait()
		cancel(nil)
		if err := errors.Join(errs...); err != nil {
			return nil, fmt.Errorf("pipeline %s throughput %d: %w", pipeline, concurrency, err)
		}
		s.Runs = append(s.Runs, runs...)
	}
	s.finish(time.Since(start))
	return s, nil
}

func (s *Scenario) finish(wall time.Duration) {
	samples := make([]time.Duration, len(s.Runs))
	for i, run := range s.Runs {
		samples[i] = time.Duration(run.LatencyMS * float64(time.Millisecond))
	}
	s.Latency = stats.Summarize(samples)
	s.WallMS = msf(wall)
	s.CompletionsPerMin = float64(len(s.Runs)) / wall.Minutes()
}

func (r *runner) once(ctx context.Context, pipeline, trigger string) (Run, error) {
	repo := r.repos[pipeline]
	var st rest.Stats
	start := time.Now()
	var number int64
	if trigger == "webhook" {
		var err error
		if number, err = r.server.Webhook(ctx); err != nil {
			return Run{}, err
		}
	} else {
		p, err := r.client.Trigger(ctx, &st, repo, r.cfg.branch, nil)
		if err != nil {
			return Run{}, err
		}
		number = p.Number
	}
	p, err := r.client.Wait(ctx, &st, repo, number, r.cfg.poll)
	if err != nil {
		return Run{}, err
	}
	run := Run{PipelineID: p.ID, PipelineNumber: p.Number, Status: p.Status, LatencyMS: msf(time.Since(start)), APICalls: st.Calls}
	if p.Status != model.StatusSuccess {
		return run, fmt.Errorf("pipeline %d finished %q", p.Number, p.Status)
	}
	return run, nil
}

func (r *runner) agentLoop(ctx context.Context) (*AgentLoop, error) {
	repo := r.repos["c-fail"]
	if repo == 0 {
		repo = r.repos["c"]
	}
	if repo == 0 {
		return nil, errors.New("agent loop needs a pipeline C repository (-repo-c-fail or -repo-c)")
	}
	var sinceFinish agentloop.SinceFinish
	if r.server != nil {
		sinceFinish = func(id int64) (time.Duration, error) {
			now := timing.Now()
			event, ok := r.collector.Find(id, "run_finish")
			if !ok {
				return 0, fmt.Errorf("pipeline %d has no run_finish timing event", id)
			}
			return time.Duration(now - event.MonoNS), nil
		}
	}
	loop := &AgentLoop{Base64JSONLogs: true}
	var finish, total []time.Duration
	for range r.cfg.agentRuns {
		result, err := agentloop.Run(ctx, r.client, repo, r.cfg.branch, r.cfg.agentPoll, sinceFinish)
		if err != nil {
			return nil, fmt.Errorf("agent loop: %w", err)
		}
		loop.Runs = append(loop.Runs, result)
		loop.APICalls = append(loop.APICalls, result.Calls)
		loop.LogFetches = append(loop.LogFetches, result.LogFetches)
		loop.FinalLogBytes = append(loop.FinalLogBytes, result.LogBytes)
		loop.ResponseBytes = append(loop.ResponseBytes, result.Bytes)
		loop.Base64JSONLogs = loop.Base64JSONLogs && result.Base64JSON
		finish = append(finish, time.Duration(result.FinishToReadMS*float64(time.Millisecond)))
		total = append(total, time.Duration(result.TotalMS*float64(time.Millisecond)))
	}
	loop.FinishToRead, loop.Total = stats.Summarize(finish), stats.Summarize(total)
	return loop, nil
}

func notes(cfg config) []string {
	n := []string{
		"client_latency is trigger request start to the poll that observed a terminal state; it is quantized by the poll interval.",
		"trace metrics come from CHEETAH_TRACE_PIPELINE_TIMING events and pair stages only when both events share one process clock.",
		"completions_per_min is completed pipelines divided by the scenario's wall time; throughput rounds are separated by a barrier.",
		"pipeline B runs one excluded warm-up first; pipeline C kinds are cold (first run), first-warm (second) and repeated-unchanged.",
	}
	if cfg.local {
		n = append(n,
			"local mode runs the Cheetah HTTP API, SQLite datastore, FIFO queue, a fake forge and the local backend agent in one process; it does not use Docker or container images.",
			"Docker-backed B/C cold-image and container-start numbers require Docker on the target EPYC/Mac hardware (external mode).",
		)
	} else {
		n = append(n, "external mode cannot empty server-side caches; prepare cold-image/empty-cache state for C before running.")
	}
	return n
}

type Environment struct {
	GOOS              string `json:"goos"`
	GOARCH            string `json:"goarch"`
	GoVersion         string `json:"go_version"`
	Kernel            string `json:"kernel,omitempty"`
	CPUModel          string `json:"cpu_model,omitempty"`
	LogicalCPUs       int    `json:"logical_cpus"`
	MemoryTotal       string `json:"memory_total,omitempty"`
	CgroupMemoryLimit string `json:"cgroup_memory_limit,omitempty"`
	DockerCLI         bool   `json:"docker_cli_available"`
	Backend           string `json:"backend"`
}

func environment(localMode bool) Environment {
	env := Environment{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, GoVersion: runtime.Version(), LogicalCPUs: runtime.NumCPU(), Backend: "external server's configured agents"}
	if localMode {
		env.Backend = "local (in-process agent, host processes)"
	}
	_, err := exec.LookPath("docker")
	env.DockerCLI = err == nil
	env.Kernel = readTrim("/proc/sys/kernel/osrelease")
	env.CPUModel = procField("/proc/cpuinfo", "model name")
	env.MemoryTotal = procField("/proc/meminfo", "MemTotal")
	env.CgroupMemoryLimit = readTrim("/sys/fs/cgroup/memory.max")
	return env
}

func readTrim(path string) string {
	data, _ := os.ReadFile(path)
	return strings.TrimSpace(string(data))
}

func procField(path, key string) string {
	for line := range strings.Lines(readTrim(path)) {
		if name, value, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(name) == key {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func msf(d time.Duration) float64 {
	return float64(d) / float64(time.Millisecond)
}
