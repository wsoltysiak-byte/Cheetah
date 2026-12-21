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

// Command cheetah-bench-ab runs the Phase 4 Pipeline D A/B comparison against
// an external Cheetah server, or merges reports of separate runs.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/wsoltysiak-byte/cheetah/v3/bench/ab"
	"github.com/wsoltysiak-byte/cheetah/v3/bench/rest"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/envx"
)

const defaultArms = "cheetah-alone,cheetah-buildkit,cheetah-dagger"

type options struct {
	plan             ab.Plan
	server, token    string
	reset, out, name string
	outJSON, outMD   string
	merge            []string
	dryRun           bool
	poll, timeout    time.Duration
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, "cheetah-bench-ab:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer) error {
	opts, err := parse(args)
	if err != nil {
		return err
	}
	switch {
	case len(opts.merge) > 0:
		return mergeReports(opts, stdout)
	case opts.dryRun:
		if opts.outJSON == "" && opts.outMD == "" {
			opts.outJSON = "-"
		}
		return writeOutputs(stdout, opts, opts.plan, opts.plan.WriteMarkdown)
	}
	return execute(ctx, opts, stdout)
}

func parse(args []string) (options, error) {
	const (
		defaultWarmRuns = 20
		defaultPoll     = 250 * time.Millisecond
	)
	var opts options
	var cfg ab.Config
	fs := flag.NewFlagSet("cheetah-bench-ab", flag.ContinueOnError)
	track := fs.String("track", "", "hardware track: "+trackNames()+" (required)")
	fs.StringVar(&cfg.Commit, "commit", "", "full commit SHA every arm must run (required)")
	fs.StringVar(&cfg.Branch, "branch", "main", "branch for manual pipeline triggers")
	fs.IntVar(&cfg.Budget.CPUCores, "cpu", 0, "declared CPU core budget, provisioned externally (required)")
	fs.IntVar(&cfg.Budget.MemoryGB, "memory-gb", 0, "declared memory budget in GB, provisioned externally (required)")
	fs.IntVar(&cfg.Budget.Concurrency, "concurrency", 1, "maximum concurrent warm runs")
	fs.StringVar(&cfg.RegistryMirror, "registry-mirror", "none", `registry mirror provisioned externally, or "none"`)
	fs.IntVar(&cfg.ColdRuns, "cold-runs", 1, "cold runs per arm, each after a cache reset")
	fs.IntVar(&cfg.WarmRuns, "warm-runs", defaultWarmRuns, "warm runs per arm")
	arms := fs.String("arms", defaultArms, "comma-separated arms to run")
	repoAlone := fs.Int64("repo-alone", 0, "repo ID for cheetah-alone")
	repoBuildKit := fs.Int64("repo-buildkit", 0, "repo ID for cheetah-buildkit")
	repoDagger := fs.Int64("repo-dagger", 0, "repo ID for cheetah-dagger")
	fs.StringVar(&opts.server, "server", envx.Get("CHEETAH_BENCH_SERVER"), "server URL (env CHEETAH_BENCH_SERVER)")
	fs.StringVar(&opts.token, "token", "", "personal access token (prefer env CHEETAH_BENCH_TOKEN)")
	fs.DurationVar(&opts.poll, "poll", defaultPoll, "pipeline status poll interval")
	fs.DurationVar(&opts.timeout, "timeout", time.Hour, "overall run timeout")
	fs.StringVar(&opts.out, "out", "bench/results", "output directory")
	fs.StringVar(&opts.name, "name", "", "result file base name (default: phase4-ab-<track>-<commit[:12]>)")
	fs.StringVar(&opts.outJSON, "out-json", "", "write JSON to this path, or - for stdout")
	fs.StringVar(&opts.outMD, "out-md", "", "write Markdown to this path, or - for stdout")
	fs.BoolVar(&opts.dryRun, "dry-run", false, "render the validated plan (JSON on stdout by default), without contacting a server")
	fs.StringVar(&opts.reset, "reset", "", "executable run without a shell before each cold run with the arm as its only argument (required to execute)")
	merge := fs.String("merge", "", "comma-separated report JSON files to merge instead of running")
	if err := fs.Parse(args); err != nil {
		return opts, err
	}
	if fs.NArg() != 0 {
		return opts, fmt.Errorf("unexpected arguments: %q", fs.Args())
	}
	set := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if !set["token"] {
		opts.token = envx.Get("CHEETAH_BENCH_TOKEN")
	}
	if opts.outJSON != "" && opts.outMD != "" && filepath.Clean(opts.outJSON) == filepath.Clean(opts.outMD) {
		return opts, errors.New("-out-json and -out-md must have different destinations")
	}

	if set["merge"] {
		if opts.dryRun {
			return opts, errors.New("-merge and -dry-run are mutually exclusive")
		}
		for name := range set {
			if name != "merge" && name != "out" && name != "name" && name != "out-json" && name != "out-md" {
				return opts, fmt.Errorf("-merge cannot be combined with -%s", name)
			}
		}
		for p := range strings.SplitSeq(*merge, ",") {
			if p = strings.TrimSpace(p); p != "" {
				opts.merge = append(opts.merge, p)
			}
		}
		if len(opts.merge) == 0 {
			return opts, errors.New("-merge needs at least one report file")
		}
		return opts, nil
	}

	if *track == "" {
		return opts, errors.New("-track is required")
	}
	t, err := ab.ParseTrack(*track)
	if err != nil {
		return opts, err
	}
	cfg.Track = t
	if cfg.Commit == "" {
		return opts, errors.New("-commit is required: pass the full commit SHA")
	}
	if cfg.Budget.CPUCores < 1 || cfg.Budget.MemoryGB < 1 {
		return opts, errors.New("-cpu and -memory-gb are required and must be positive")
	}
	for s := range strings.SplitSeq(*arms, ",") {
		arm, err := ab.ParseArm(strings.TrimSpace(s))
		if err != nil {
			return opts, err
		}
		cfg.Arms = append(cfg.Arms, arm)
	}
	for _, r := range []struct {
		arm ab.Arm
		id  int64
		cli string
	}{{ab.ArmAlone, *repoAlone, "repo-alone"}, {ab.ArmBuildKit, *repoBuildKit, "repo-buildkit"}, {ab.ArmDagger, *repoDagger, "repo-dagger"}} {
		if !set[r.cli] {
			continue
		}
		if r.id < 1 {
			return opts, fmt.Errorf("-%s must be a positive repo ID", r.cli)
		}
		if cfg.Repos == nil {
			cfg.Repos = make(map[ab.Arm]int64)
		}
		cfg.Repos[r.arm] = r.id
	}
	if opts.poll <= 0 || opts.timeout <= 0 {
		return opts, errors.New("-poll and -timeout must be positive")
	}
	opts.plan, err = ab.NewPlan(cfg)
	return opts, err
}

func trackNames() string {
	names := make([]string, len(ab.Tracks))
	for i, t := range ab.Tracks {
		names[i] = string(t)
	}
	return strings.Join(names, ", ")
}

func execute(ctx context.Context, opts options, stdout io.Writer) error {
	for _, arm := range opts.plan.Arms {
		if arm.RepoID == 0 {
			return fmt.Errorf("arm %s needs a repo ID (-repo-alone, -repo-buildkit, or -repo-dagger)", arm.Arm)
		}
	}
	switch {
	case opts.server == "":
		return errors.New("execution requires -server or CHEETAH_BENCH_SERVER")
	case opts.token == "":
		return errors.New("execution requires -token or CHEETAH_BENCH_TOKEN")
	case opts.reset == "":
		return errors.New("execution requires -reset, an executable that empties the arm's build cache")
	}
	client, err := rest.New(opts.server, opts.token)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, opts.timeout)
	defer cancel()
	executor := ab.RESTExecutor{Client: client, Poll: opts.poll, Reset: resetCommand(opts.reset)}
	report, err := ab.Run(ctx, opts.plan, executor)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("timed out after %s: %w", opts.timeout, err)
		}
		return err
	}
	return writeReport(stdout, opts, report)
}

// resetCommand runs the executable directly, never through a shell.
func resetCommand(path string) func(context.Context, ab.Request) error {
	const maxErrorOutputBytes = 2048
	return func(ctx context.Context, req ab.Request) error {
		var out bytes.Buffer
		cmd := exec.CommandContext(ctx, path, string(req.Arm))
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Run(); err != nil {
			if msg := strings.TrimSpace(tail(out.String(), maxErrorOutputBytes)); msg != "" {
				return fmt.Errorf("%s %s: %w: %s", path, req.Arm, err, msg)
			}
			return fmt.Errorf("%s %s: %w", path, req.Arm, err)
		}
		return nil
	}
}

func tail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

func mergeReports(opts options, stdout io.Writer) error {
	reports := make([]ab.Report, len(opts.merge))
	for i, path := range opts.merge {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &reports[i]); err != nil {
			return fmt.Errorf("decode %s: %w", path, err)
		}
	}
	merged, err := ab.Merge(reports...)
	if err != nil {
		return err
	}
	return writeReport(stdout, opts, merged)
}

func writeReport(stdout io.Writer, opts options, report ab.Report) error {
	if opts.outJSON == "" && opts.outMD == "" {
		name := opts.name
		if name == "" {
			name = fmt.Sprintf("phase4-ab-%s-%s", report.Track, report.Commit[:12])
		}
		if name != filepath.Base(name) || name == "." || name == ".." {
			return fmt.Errorf("-name %q must be a plain file name", name)
		}
		opts.outJSON, opts.outMD = filepath.Join(opts.out, name+".json"), filepath.Join(opts.out, name+".md")
	}
	if err := writeOutputs(stdout, opts, report, report.WriteMarkdown); err != nil {
		return err
	}
	if opts.outJSON != "" && opts.outMD != "" && opts.outJSON != "-" && opts.outMD != "-" {
		_, err := fmt.Fprintf(stdout, "wrote %s and %s\n", opts.outJSON, opts.outMD)
		return err
	}
	return nil
}

func writeOutputs(stdout io.Writer, opts options, data any, markdown func(io.Writer) error) error {
	for _, output := range []struct {
		path   string
		render func(io.Writer) error
	}{
		{opts.outJSON, func(w io.Writer) error {
			enc := json.NewEncoder(w)
			enc.SetIndent("", "  ")
			return enc.Encode(data)
		}},
		{opts.outMD, markdown},
	} {
		if output.path == "" {
			continue
		}
		if output.path == "-" {
			if err := output.render(stdout); err != nil {
				return err
			}
			continue
		}
		var buf bytes.Buffer
		if err := output.render(&buf); err != nil {
			return err
		}
		dir := filepath.Dir(output.path)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		tmp, err := stage(dir, buf.Bytes())
		if err != nil {
			return err
		}
		if err := os.Rename(tmp, output.path); err != nil {
			os.Remove(tmp)
			return err
		}
	}
	return nil
}

func stage(dir string, data []byte) (string, error) {
	f, err := os.CreateTemp(dir, ".cheetah-bench-ab-*")
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(0o644)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
