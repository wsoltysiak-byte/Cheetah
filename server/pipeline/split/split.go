// Copyright 2026 Woodpecker Authors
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

// Package split plans cross-node execution of compiled server workflows.
package split

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode"

	backend_types "github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/frontend/builder"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/frontend/yaml/constraint"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
)

// AgentLabel identifies Docker agents whose daemons have the shared filesystem.
const AgentLabel = "split-workspace"

type Config struct {
	Enabled         bool
	SharedWorkspace string
}

func (c Config) Validate() error {
	if c.Enabled && (!path.IsAbs(c.SharedWorkspace) || path.Clean(c.SharedWorkspace) == "/" ||
		strings.ContainsRune(c.SharedWorkspace, ':') || strings.IndexFunc(c.SharedWorkspace, unicode.IsControl) >= 0) {
		return fmt.Errorf("split-workflow-shared-workspace must be an absolute directory other than /, without colons or control characters")
	}
	return nil
}

type graph struct {
	steps       []*backend_types.Step // in compiled order, excluding clone steps
	cloneStages int
	cloneUnit   bool // multiple DAG roots need a separate clone unit
}

func plan(item *builder.Item) (graph, error) {
	var g graph
	explicit := false
	for i, stage := range item.Config.Stages {
		for _, step := range stage.Steps {
			// These features need the original workflow's lifetime, network or failure state.
			if step.Detached || step.Type == backend_types.StepTypeService || step.OnFailure || !step.OnSuccess || step.Failure == model.FailureCancel {
				return graph{}, nil
			}
			if step.Type == backend_types.StepTypeClone {
				g.cloneStages = i + 1
				continue
			}
			explicit = explicit || len(step.DependsOn) != 0
		}
	}
	if !explicit {
		return graph{}, nil
	}

	byName := make(map[string]int)
	for _, stage := range item.Config.Stages[g.cloneStages:] {
		for _, step := range stage.Steps {
			if _, exists := byName[step.Name]; exists {
				return graph{}, fmt.Errorf("duplicate step %q", step.Name)
			}
			byName[step.Name] = len(g.steps)
			g.steps = append(g.steps, step)
		}
	}

	indegree := make([]int, len(g.steps))
	dependents := make([][]int, len(g.steps))
	var ready []int
	for i, step := range g.steps {
		indegree[i] = len(step.DependsOn)
		if indegree[i] == 0 {
			ready = append(ready, i)
		}
		for _, name := range step.DependsOn {
			dep, ok := byName[name]
			if !ok {
				return graph{}, fmt.Errorf("step %q depends on missing step %q", step.Name, name)
			}
			dependents[dep] = append(dependents[dep], i)
		}
	}

	g.cloneUnit = g.cloneStages > 0 && len(ready) > 1
	visited, parallel := 0, false
	for len(ready) > 0 {
		parallel = parallel || len(ready) > 1
		visited++
		i := ready[0]
		ready = ready[1:]
		for _, next := range dependents[i] {
			indegree[next]--
			if indegree[next] == 0 {
				ready = append(ready, next)
			}
		}
	}
	if visited != len(g.steps) {
		return graph{}, fmt.Errorf("step dependency cycle")
	}
	if !parallel {
		return graph{}, nil
	}
	return g, nil
}

// Expand splits eligible items before persistence. The first unit retains the original
// workflow identity. All units use real workflow rows, and existing step UUIDs and PIDs
// are kept so dispatch, logging, status updates, and cancellation use the normal paths.
func (c Config) Expand(items []*builder.Item, rows []*model.Workflow, eligible func(*builder.Item) bool) ([]*builder.Item, []*model.Workflow, error) {
	if !c.Enabled {
		return items, rows, nil
	}
	if err := c.Validate(); err != nil {
		return nil, nil, err
	}

	// A failure-only workflow tests the outcome of each entire prerequisite
	// workflow, not the outcome of each of its units. Keep those prerequisites intact.
	failurePrereqs := make(map[string]bool)
	for _, item := range items {
		if slices.Contains(item.RunsOn, string(model.StatusFailure)) && !slices.Contains(item.RunsOn, string(model.StatusSuccess)) {
			for _, dep := range item.DependsOn {
				failurePrereqs[dep.Name] = true
			}
		}
	}
	var plans []graph
	for i, item := range items {
		if item.ConcurrencyLimit > 0 || failurePrereqs[item.Workflow.Name] || !eligible(item) {
			continue
		}
		g, err := plan(item)
		if err != nil {
			return nil, nil, fmt.Errorf("workflow %q: %w", item.Workflow.Name, err)
		}
		if g.steps != nil {
			if plans == nil {
				plans = make([]graph, len(items))
			}
			plans[i] = g
		}
	}
	if plans == nil {
		return items, rows, nil
	}

	reserved := make(map[string]bool, len(items))
	nextPID := 0
	for _, row := range rows {
		reserved[row.Name] = true
		nextPID = max(nextPID, row.PID)
		for _, step := range row.Children {
			nextPID = max(nextPID, step.PID)
		}
	}

	outItems := make([]*builder.Item, 0, len(items))
	outRows := make([]*model.Workflow, 0, len(rows))
	extra := make(map[string][]constraint.Dependency)
	for i, g := range plans {
		item, workflow := items[i], rows[i]
		if g.steps == nil {
			outItems = append(outItems, item)
			outRows = append(outRows, workflow)
			continue
		}

		// The compiler's generated volume name is unique to this workflow and run,
		// including separate matrix axes and retries. Mount just that subdirectory.
		workspace := path.Join(c.SharedWorkspace, item.Config.Volume)
		children := workflow.Children
		first := true
		byStep := make(map[string]*builder.Workflow, len(g.steps))
		newUnit := func(name string, stages []*backend_types.Stage, stepCount int) *builder.Item {
			unit, row := *item, *workflow
			id := *item.Workflow
			conf := *item.Config
			if !first {
				nextPID++
				unitName := fmt.Sprintf("%.100s [%.100s:%d]", workflow.Name, name, nextPID)
				for reserved[unitName] {
					unitName += "_"
				}
				reserved[unitName] = true
				extra[workflow.Name] = append(extra[workflow.Name], constraint.Dependency{Name: unitName})
				id.ID, id.PID, id.Name = 0, nextPID, unitName
				row.ID, row.PID, row.Name = 0, nextPID, unitName
				conf.Network = fmt.Sprintf("%s_%d", conf.Network, nextPID)
				conf.Volume = fmt.Sprintf("%s_%d", conf.Volume, nextPID)
			}
			first = false
			conf.SharedWorkspace = workspace
			conf.Stages = workspaceStages(stages, item.Config, &conf)
			unit.Workflow, unit.Config = &id, &conf
			row.Children, children = children[:stepCount], children[stepCount:]
			for _, child := range row.Children {
				child.PPID = row.PID
			}
			outItems = append(outItems, &unit)
			outRows = append(outRows, &row)
			return &unit
		}

		clones := item.Config.Stages[:g.cloneStages]
		cloneSteps := 0
		for _, stage := range clones {
			cloneSteps += len(stage.Steps)
		}
		var prep *builder.Workflow
		if g.cloneUnit {
			prep = newUnit("clone", clones, cloneSteps).Workflow
			clones, cloneSteps = nil, 0
		}
		start := len(outItems)
		for _, step := range g.steps {
			stages := make([]*backend_types.Stage, 0, len(clones)+1)
			stages = append(stages, clones...)
			stages = append(stages, &backend_types.Stage{Steps: []*backend_types.Step{step}})
			byStep[step.Name] = newUnit(step.Name, stages, cloneSteps+1).Workflow
			clones, cloneSteps = nil, 0
		}
		for j, step := range g.steps {
			unit, row := outItems[start+j], outRows[start+j]
			if len(step.DependsOn) == 0 && prep == nil {
				continue // roots retain workflow-level dependencies and status conditions
			}
			unit.DependsOn, unit.RunsOn = nil, nil
			if len(step.DependsOn) == 0 {
				unit.QueueDependencies = []*builder.Workflow{prep}
			}
			for _, dep := range step.DependsOn {
				if parent := byStep[dep]; !slices.Contains(unit.QueueDependencies, parent) {
					unit.QueueDependencies = append(unit.QueueDependencies, parent)
				}
			}
			for _, parent := range unit.QueueDependencies {
				unit.DependsOn = append(unit.DependsOn, constraint.Dependency{Name: parent.Name})
			}
			row.DependsOn = unit.DependsOn.Names()
		}
	}

	// A dependency on a YAML workflow must still wait for every unit of every
	// matrix axis. Internal dependencies, on the other hand, are exact references.
	for i, item := range outItems {
		if item.QueueDependencies != nil {
			continue
		}
		deps := item.DependsOn
		for _, dep := range item.DependsOn {
			if units := extra[dep.Name]; len(units) != 0 {
				if len(deps) == len(item.DependsOn) {
					deps = slices.Clone(deps)
				}
				deps = append(deps, units...)
			}
		}
		if len(deps) != len(item.DependsOn) {
			item.DependsOn = deps
			outRows[i].DependsOn = deps.Names()
		}
	}
	return outItems, outRows, nil
}

func workspaceStages(stages []*backend_types.Stage, original, unit *backend_types.Config) []*backend_types.Stage {
	out := make([]*backend_types.Stage, len(stages))
	for i, stage := range stages {
		steps := make([]*backend_types.Step, len(stage.Steps))
		for j, step := range stage.Steps {
			copyStep := *step
			copyStep.Volumes = slices.Clone(step.Volumes)
			// The compiler always puts the workspace bind first. Leave other
			// mounts intact, including the plugin-specific mount destination.
			copyStep.Volumes[0] = unit.SharedWorkspace + ":" + step.WorkspaceBase
			if original.Network != unit.Network {
				copyStep.Networks = slices.Clone(step.Networks)
				for k := range copyStep.Networks {
					if copyStep.Networks[k].Name == original.Network {
						copyStep.Networks[k].Name = unit.Network
					}
				}
			}
			steps[j] = &copyStep
		}
		out[i] = &backend_types.Stage{Steps: steps}
	}
	return out
}
