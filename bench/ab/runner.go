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
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
)

// Request is one pipeline run of an arm.
type Request struct {
	ArmPlan
	Track          Track
	Commit         string
	Branch         string
	RegistryMirror string
	Budget         Budget
	Phase          Phase
	// Iteration counts from 1 within the arm and phase.
	Iteration int
}

// Sample is the outcome of one pipeline run.
type Sample struct {
	Duration       time.Duration
	PipelineNumber int64
	Commit         string
	Status         string
}

// Executor runs the pipeline for a request. Run is called concurrently within
// a warm batch.
type Executor interface {
	// Prepare empties the arm's build cache before a cold run.
	Prepare(ctx context.Context, req Request) error
	Run(ctx context.Context, req Request) (Sample, error)
}

const statusSuccess = "success"

// Run executes a plan from NewPlan. Each cold run follows a cache reset;
// warm runs reuse the last cold run's cache in concurrency-bounded batches.
// A failed run or a run of another commit aborts the comparison.
func Run(ctx context.Context, plan Plan, exec Executor) (Report, error) {
	if err := plan.validate(); err != nil {
		return Report{}, err
	}
	if exec == nil {
		return Report{}, errors.New("executor is required")
	}
	report := plan.newReport()
	arms := make(map[Arm]*ArmResult, len(report.Arms))
	for i := range report.Arms {
		arms[report.Arms[i].Arm] = &report.Arms[i]
	}
	report.StartedAt = time.Now().UTC()
	for _, step := range plan.Steps {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		arm := arms[step.Arm]
		phase := &arm.Cold
		if step.Phase == PhaseWarm {
			phase = &arm.Warm
		}
		done := len(phase.Samples)
		reqs := make([]Request, step.Runs)
		for i := range reqs {
			reqs[i] = Request{
				ArmPlan: arm.ArmPlan, Track: plan.Track, Commit: plan.Commit, Branch: plan.Branch,
				RegistryMirror: plan.RegistryMirror, Budget: plan.Budget, Phase: step.Phase, Iteration: done + i + 1,
			}
		}
		if step.ResetCache {
			if err := exec.Prepare(ctx, reqs[0]); err != nil {
				return Report{}, fmt.Errorf("%s %s run %d: reset cache: %w", step.Arm, step.Phase, reqs[0].Iteration, err)
			}
		}
		records, err := runBatch(ctx, exec, reqs)
		if err != nil {
			return Report{}, err
		}
		phase.Samples = append(phase.Samples, records...)
	}
	report.FinishedAt = time.Now().UTC()
	report.summarize()
	return report, nil
}

func (p Plan) validate() error {
	cfg := Config{
		Track: p.Track, Commit: p.Commit, Branch: p.Branch, RegistryMirror: p.RegistryMirror,
		Budget: p.Budget, ColdRuns: p.ColdRuns, WarmRuns: p.WarmRuns,
		Repos: make(map[Arm]int64, len(p.Arms)),
	}
	for _, arm := range p.Arms {
		cfg.Arms = append(cfg.Arms, arm.Arm)
		if arm.RepoID != 0 {
			cfg.Repos[arm.Arm] = arm.RepoID
		}
	}
	want, err := NewPlan(cfg)
	if err != nil {
		return err
	}
	if p.Schema != want.Schema || p.Commit != want.Commit ||
		!slices.Equal(p.Arms, want.Arms) || !slices.Equal(p.Steps, want.Steps) {
		return errors.New("invalid plan: arms or steps do not match the declared comparison")
	}
	return p.requireRepos()
}

func runBatch(ctx context.Context, exec Executor, reqs []Request) ([]SampleRecord, error) {
	records := make([]SampleRecord, len(reqs))
	errs := make([]error, len(reqs))
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var wg sync.WaitGroup
	for i, req := range reqs {
		wg.Go(func() {
			sample, err := exec.Run(ctx, req)
			if err == nil {
				err = checkSample(req, sample)
			}
			if err != nil {
				errs[i] = fmt.Errorf("%s %s run %d: %w", req.Arm, req.Phase, req.Iteration, err)
				cancel(nil)
				return
			}
			records[i] = SampleRecord{
				Iteration: req.Iteration, DurationMS: float64(sample.Duration) / float64(time.Millisecond),
				PipelineNumber: sample.PipelineNumber, Commit: sample.Commit, Status: sample.Status,
			}
		})
	}
	wg.Wait()
	// Prefer the failure that canceled the batch over the cancellations it caused.
	var first error
	for _, err := range errs {
		if err != nil && !errors.Is(err, context.Canceled) {
			return nil, err
		}
		if first == nil {
			first = err
		}
	}
	if first != nil {
		return nil, first
	}
	return records, nil
}

func checkSample(req Request, s Sample) error {
	switch {
	case s.Status != statusSuccess:
		return fmt.Errorf("pipeline %d finished with status %q", s.PipelineNumber, s.Status)
	case s.Commit != req.Commit:
		return fmt.Errorf("pipeline %d ran commit %q, want %q", s.PipelineNumber, s.Commit, req.Commit)
	case s.Duration <= 0:
		return fmt.Errorf("pipeline %d reported non-positive duration %s", s.PipelineNumber, s.Duration)
	}
	return nil
}
