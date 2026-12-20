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

// Package ab compares Pipeline D across the Phase 4 build arms: Cheetah alone,
// Cheetah with a persistent BuildKit builder, and Cheetah with a Dagger engine.
package ab

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Schema identifies the plan and report format.
const Schema = "cheetah-bench-ab/v1"

// Track is the hardware track. Results from different tracks are never compared.
type Track string

const (
	TrackLinuxEPYC  Track = "linux-epyc"
	TrackMacNative  Track = "mac-native"
	TrackLinuxOnMac Track = "linux-on-mac"
)

// Tracks lists every hardware track.
var Tracks = []Track{TrackLinuxEPYC, TrackMacNative, TrackLinuxOnMac}

func ParseTrack(s string) (Track, error) {
	if t := Track(s); slices.Contains(Tracks, t) {
		return t, nil
	}
	return "", fmt.Errorf("unknown hardware track %q (want %s)", s, joinValues(Tracks))
}

// Arm is one configuration under comparison.
type Arm string

const (
	ArmAlone    Arm = "cheetah-alone"
	ArmBuildKit Arm = "cheetah-buildkit"
	ArmDagger   Arm = "cheetah-dagger"
)

// Arms lists every arm in report order. ArmAlone is the speedup baseline.
var Arms = []Arm{ArmAlone, ArmBuildKit, ArmDagger}

var fixtures = map[Arm]string{
	ArmAlone:    "bench/pipelines/d_alone.yaml",
	ArmBuildKit: "bench/pipelines/d_buildkit.yaml",
	ArmDagger:   "bench/pipelines/d_dagger.yaml",
}

func ParseArm(s string) (Arm, error) {
	if a := Arm(s); slices.Contains(Arms, a) {
		return a, nil
	}
	return "", fmt.Errorf("unknown arm %q (want %s)", s, joinValues(Arms))
}

// Fixture returns the repository path of the arm's pipeline config.
func (a Arm) Fixture() string { return fixtures[a] }

// Phase separates first builds from builds with a populated cache.
type Phase string

const (
	PhaseCold Phase = "cold"
	PhaseWarm Phase = "warm"
)

// Budget is the declared resource budget. CPU, memory and the registry mirror
// are provisioned outside the harness; concurrency bounds warm batches.
type Budget struct {
	CPUCores    int `json:"cpu_cores"`
	MemoryGB    int `json:"memory_gb"`
	Concurrency int `json:"concurrency"`
}

func (b Budget) String() string {
	return fmt.Sprintf("%d CPU cores, %d GB memory, concurrency %d", b.CPUCores, b.MemoryGB, b.Concurrency)
}

type Config struct {
	Track          Track
	Commit         string
	Branch         string
	RegistryMirror string
	Budget         Budget
	// Arms selects arms to run; empty selects all of them.
	Arms     []Arm
	Repos    map[Arm]int64
	ColdRuns int
	WarmRuns int
}

// ArmPlan binds an arm to its pipeline config and the Cheetah repo that runs it.
type ArmPlan struct {
	Arm     Arm    `json:"arm"`
	Fixture string `json:"fixture"`
	RepoID  int64  `json:"repo_id,omitempty"`
}

// PlanStep is one serial step: a cold run after a cache reset, or a warm batch.
type PlanStep struct {
	Arm        Arm   `json:"arm"`
	Phase      Phase `json:"phase"`
	Runs       int   `json:"runs"`
	ResetCache bool  `json:"reset_cache"`
}

type Plan struct {
	Schema         string     `json:"schema"`
	Track          Track      `json:"track"`
	Commit         string     `json:"commit"`
	Branch         string     `json:"branch"`
	RegistryMirror string     `json:"registry_mirror"`
	Budget         Budget     `json:"budget"`
	ColdRuns       int        `json:"cold_runs"`
	WarmRuns       int        `json:"warm_runs"`
	Arms           []ArmPlan  `json:"arms"`
	Steps          []PlanStep `json:"steps"`
}

// NewPlan validates cfg and lays out the run order. Repo IDs may be unbound,
// so a dry run can print a plan before the repos exist.
func NewPlan(cfg Config) (Plan, error) {
	track, err := ParseTrack(string(cfg.Track))
	if err != nil {
		return Plan{}, err
	}
	commit, err := parseCommit(cfg.Commit)
	if err != nil {
		return Plan{}, err
	}
	switch {
	case strings.TrimSpace(cfg.Branch) == "":
		return Plan{}, errors.New("branch is required")
	case strings.TrimSpace(cfg.RegistryMirror) == "":
		return Plan{}, errors.New(`registry mirror is required; use "none" when no mirror is configured`)
	case cfg.Budget.CPUCores < 1 || cfg.Budget.MemoryGB < 1 || cfg.Budget.Concurrency < 1:
		return Plan{}, fmt.Errorf("budget must be positive, got %s", cfg.Budget)
	case cfg.ColdRuns < 1 || cfg.WarmRuns < 1:
		return Plan{}, errors.New("cold and warm runs must be at least 1")
	}
	selected := Arms
	if len(cfg.Arms) > 0 {
		selected = nil
		for _, arm := range cfg.Arms {
			if _, err := ParseArm(string(arm)); err != nil {
				return Plan{}, err
			}
			if slices.Contains(selected, arm) {
				return Plan{}, fmt.Errorf("arm %q selected twice", arm)
			}
			selected = append(selected, arm)
		}
		slices.SortFunc(selected, func(a, b Arm) int { return slices.Index(Arms, a) - slices.Index(Arms, b) })
	}
	for arm, id := range cfg.Repos {
		if !slices.Contains(selected, arm) {
			return Plan{}, fmt.Errorf("repo ID given for unselected arm %q", arm)
		}
		if id < 1 {
			return Plan{}, fmt.Errorf("invalid repo ID %d for arm %q", id, arm)
		}
	}
	plan := Plan{
		Schema: Schema, Track: track, Commit: commit, Branch: cfg.Branch, RegistryMirror: cfg.RegistryMirror,
		Budget: cfg.Budget, ColdRuns: cfg.ColdRuns, WarmRuns: cfg.WarmRuns,
	}
	bound := make(map[int64]Arm, len(cfg.Repos))
	for _, arm := range selected {
		id := cfg.Repos[arm]
		if id != 0 {
			if other, ok := bound[id]; ok {
				return Plan{}, fmt.Errorf("arms %q and %q share repo ID %d", other, arm, id)
			}
			bound[id] = arm
		}
		plan.Arms = append(plan.Arms, ArmPlan{Arm: arm, Fixture: arm.Fixture(), RepoID: id})
		for range cfg.ColdRuns {
			plan.Steps = append(plan.Steps, PlanStep{Arm: arm, Phase: PhaseCold, Runs: 1, ResetCache: true})
		}
		for left := cfg.WarmRuns; left > 0; left -= cfg.Budget.Concurrency {
			plan.Steps = append(plan.Steps, PlanStep{Arm: arm, Phase: PhaseWarm, Runs: min(left, cfg.Budget.Concurrency)})
		}
	}
	return plan, nil
}

// requireRepos checks that every arm is bound to a repo before execution.
func (p Plan) requireRepos() error {
	for _, arm := range p.Arms {
		if arm.RepoID == 0 {
			return fmt.Errorf("arm %q has no repo ID", arm.Arm)
		}
	}
	return nil
}

// parseCommit requires a full SHA-1 or SHA-256 object name, so every arm can
// be checked against the same revision.
func parseCommit(s string) (string, error) {
	s = strings.ToLower(s)
	if len(s) != 40 && len(s) != 64 || strings.Trim(s, "0123456789abcdef") != "" {
		return "", fmt.Errorf("commit %q must be a full 40- or 64-character hex SHA", s)
	}
	return s, nil
}

func joinValues[T ~string](values []T) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = string(v)
	}
	return strings.Join(parts, ", ")
}
