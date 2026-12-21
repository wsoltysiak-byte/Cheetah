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

// Command cheetah-bench runs the Phase 0 pipeline and agent-loop benchmarks.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/envx"
)

const minCRuns = 2

type config struct {
	server, token, out, name, commit, branch, traceLog string
	pipelines                                          map[string]bool
	repos                                              map[string]int64
	levels                                             []int
	local                                              bool
	logLevel                                           zerolog.Level
	runs, coldRuns, rounds, webhookRuns, agentRuns     int
	poll, agentPoll, timeout                           time.Duration
	fileDelay, dirDelay, statusDelay                   time.Duration
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "cheetah-bench:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	cfg, err := parse(args)
	if err != nil {
		return err
	}
	zerolog.SetGlobalLevel(cfg.logLevel)
	gin.SetMode(gin.ReleaseMode)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ctx, cancelTimeout := context.WithTimeout(ctx, cfg.timeout)
	defer cancelTimeout()
	if cfg.commit == "" {
		cfg.commit = gitCommit(ctx)
	}
	if cfg.name == "" {
		cfg.name = "bench-" + cfg.commit
	}
	report, err := execute(ctx, cfg)
	if err != nil {
		return err
	}
	jsonPath, csvPath, err := write(cfg.out, cfg.name, report)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "wrote %s and %s\n", jsonPath, csvPath)
	return err
}

func parse(args []string) (config, error) {
	const (
		defaultRuns        = 20
		defaultCRuns       = 5
		defaultRounds      = 3
		defaultWebhookRuns = 10
		defaultAgentRuns   = 5
		defaultPoll        = 20 * time.Millisecond
		defaultAgentPoll   = 250 * time.Millisecond
	)
	cfg := config{repos: make(map[string]int64)}
	fs := flag.NewFlagSet("cheetah-bench", flag.ContinueOnError)
	fs.StringVar(&cfg.server, "server", envx.Get("CHEETAH_BENCH_SERVER"), "external server URL (env CHEETAH_BENCH_SERVER); empty selects local mode")
	fs.BoolVar(&cfg.local, "local", false, "run an in-process server, SQLite datastore, fake forge and local agent")
	pipelines := fs.String("pipelines", "a,b,c", "comma-separated pipelines to run: a,b,c")
	levels := fs.String("concurrency", "1,8,32,64", "throughput concurrency levels for A and B; empty disables throughput mode")
	fs.IntVar(&cfg.runs, "runs", defaultRuns, "sequential latency samples for each of A and B")
	fs.IntVar(&cfg.coldRuns, "c-runs", defaultCRuns, "C runs: first is cold, second first-warm, remaining repeated-unchanged (minimum 2)")
	fs.IntVar(&cfg.rounds, "rounds", defaultRounds, "throughput batches per concurrency level")
	fs.IntVar(&cfg.webhookRuns, "webhook-runs", defaultWebhookRuns, "local mode: pipeline A runs triggered through the real webhook handler")
	fs.IntVar(&cfg.agentRuns, "agent-runs", defaultAgentRuns, "P0.3 failing pipeline C agent-loop samples; 0 disables")
	fs.StringVar(&cfg.out, "out", "bench/results", "output directory")
	fs.StringVar(&cfg.name, "name", "", "result file base name (default: bench-<commit>)")
	fs.StringVar(&cfg.commit, "commit", "", "commit label recorded in the report (default: git HEAD)")
	fs.StringVar(&cfg.branch, "branch", "main", "branch for manual pipeline triggers")
	fs.StringVar(&cfg.traceLog, "trace-log", "", "external mode: server/agent output containing CHEETAH_TRACE_PIPELINE_TIMING JSON lines, read after the runs")
	logLevel := fs.String("log-level", "warn", "log level of the in-process server and agent")
	fs.DurationVar(&cfg.poll, "poll", defaultPoll, "pipeline status poll interval")
	fs.DurationVar(&cfg.agentPoll, "agent-poll", defaultAgentPoll, "agent-loop status and log poll interval")
	fs.DurationVar(&cfg.timeout, "timeout", time.Hour, "overall benchmark timeout")
	fs.DurationVar(&cfg.fileDelay, "forge-file-delay", 0, "local fake forge latency for File")
	fs.DurationVar(&cfg.dirDelay, "forge-dir-delay", 0, "local fake forge latency for Dir")
	fs.DurationVar(&cfg.statusDelay, "forge-status-delay", 0, "local fake forge latency for Status")
	for _, name := range []string{"a", "b", "c", "c-fail"} {
		envName := "CHEETAH_BENCH_REPO_" + strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
		fs.Func("repo-"+name, fmt.Sprintf("external repo ID for pipeline %s (env %s)", name, envName), func(v string) error {
			return setRepo(cfg.repos, name, v)
		})
		if v := envx.Get(envName); v != "" {
			if err := setRepo(cfg.repos, name, v); err != nil {
				return cfg, fmt.Errorf("%s: %w", envName, err)
			}
		}
	}
	err := fs.Parse(args)
	if err != nil {
		return cfg, err
	}
	if fs.NArg() != 0 {
		return cfg, fmt.Errorf("unexpected arguments: %q", fs.Args())
	}
	if cfg.logLevel, err = zerolog.ParseLevel(*logLevel); err != nil {
		return cfg, err
	}
	cfg.token = envx.Get("CHEETAH_BENCH_TOKEN")
	if cfg.local && cfg.server != "" {
		return cfg, errors.New("-local and an external server are mutually exclusive")
	}
	cfg.local = cfg.server == ""
	if !cfg.local && cfg.token == "" {
		return cfg, errors.New("external mode requires CHEETAH_BENCH_TOKEN")
	}
	if cfg.local && cfg.traceLog != "" {
		return cfg, errors.New("-trace-log is for external mode; local mode captures traces in process")
	}
	cfg.pipelines = make(map[string]bool)
	for name := range strings.SplitSeq(*pipelines, ",") {
		if name = strings.TrimSpace(name); name != "a" && name != "b" && name != "c" {
			return cfg, fmt.Errorf("unknown pipeline %q", name)
		}
		cfg.pipelines[name] = true
	}
	if *levels != "" {
		for level := range strings.SplitSeq(*levels, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(level))
			if err != nil || n < 1 {
				return cfg, fmt.Errorf("invalid concurrency level %q", level)
			}
			cfg.levels = append(cfg.levels, n)
		}
	}
	if cfg.runs < 1 || cfg.coldRuns < minCRuns || cfg.rounds < 1 || cfg.webhookRuns < 0 || cfg.agentRuns < 0 || cfg.poll <= 0 || cfg.agentPoll <= 0 || cfg.timeout <= 0 {
		return cfg, errors.New("runs and rounds must be positive, c-runs at least 2, poll intervals and timeout positive")
	}
	if !cfg.local {
		for name := range cfg.pipelines {
			if cfg.repos[name] == 0 {
				return cfg, fmt.Errorf("external mode needs -repo-%s", name)
			}
		}
	}
	return cfg, nil
}

func setRepo(repos map[string]int64, name, value string) error {
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id < 1 {
		return fmt.Errorf("invalid repo ID %q", value)
	}
	repos[name] = id
	return nil
}
