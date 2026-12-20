// Copyright 2022 Woodpecker Authors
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

package pipeline

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/wsoltysiak-byte/cheetah/v3/pipeline"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/frontend/builder"
	"github.com/wsoltysiak-byte/cheetah/v3/rpc"
	"github.com/wsoltysiak-byte/cheetah/v3/server"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/pipeline/split"
)

// pipelineTasks builds the queue tasks for a pipeline's workflow items.
// Enqueuing happens via the scheduler (see scheduler.StartPipeline).
func pipelineTasks(repo *model.Repo, org *model.Org, activePipeline *model.Pipeline, pipelineItems []*builder.Item, routing server.TrustRoutingConfig) ([]*model.Task, error) {
	untrusted := routing.Enabled && routeToSandbox(repo, activePipeline, routing.SandboxRepos)
	var tasks []*model.Task
	for _, item := range pipelineItems {
		task := &model.Task{
			ID:         fmt.Sprint(item.Workflow.ID),
			PID:        item.Workflow.PID,
			Name:       item.Workflow.Name,
			Labels:     make(map[string]string),
			PipelineID: activePipeline.ID,
			RepoID:     repo.ID,
			Created:    activePipeline.Created,
		}
		// fall back to the current time if the pipeline has no creation
		// timestamp, so the queue always has a defined ordering key.
		if task.Created == 0 {
			task.Created = time.Now().Unix()
		}
		maps.Copy(task.Labels, item.Labels)
		applyTrustRoutingLabels(task, routing, untrusted)
		err := task.ApplyLabelsFromRepo(repo)
		if err != nil {
			return nil, err
		}
		task.ApplyLabelsFromOrg(org)
		if item.Config != nil && item.Config.SharedWorkspace != "" {
			task.Labels[pipeline.LabelFilterBackend] = "docker"
			task.Labels[split.AgentLabel] = "true"
		}
		if item.QueueDependencies == nil {
			task.Dependencies = getTaskDependencies(item.DependsOn.Names(), pipelineItems)
		} else {
			task.Dependencies = make([]string, 0, len(item.QueueDependencies))
			for _, dep := range item.QueueDependencies {
				task.Dependencies = append(task.Dependencies, fmt.Sprint(dep.ID))
			}
		}
		task.RunOn = item.RunsOn
		task.DepStatus = make(map[string]model.StatusValue)

		// Set up the concurrency limit if the workflow opted in.
		if item.ConcurrencyLimit > 0 {
			task.ConcurrencyLimit = item.ConcurrencyLimit

			// If no group assigned, each workflow is it's own unique group,
			// else we use defined group unique per repo.
			if item.ConcurrencyGroup == "" {
				task.ConcurrencyGroup = fmt.Sprintf("%d/%s/", repo.ID, item.Workflow.Name)
			} else {
				task.ConcurrencyGroup = fmt.Sprintf("%d//%s", repo.ID, item.ConcurrencyGroup)
			}
		}

		task.Data, err = json.Marshal(rpc.Workflow{
			ID:      fmt.Sprint(item.Workflow.ID),
			Config:  item.Config,
			Timeout: repo.Timeout,
		})
		if err != nil {
			return nil, err
		}

		tasks = append(tasks, task)
	}
	return tasks, nil
}

// planWorkflowTasks runs before workflows and their steps get persisted. Split
// units can then use the same numeric IDs and lifecycle as node-local workflows.
func planWorkflowTasks(repo *model.Repo, activePipeline *model.Pipeline, items []*builder.Item, rows []*model.Workflow, cfg split.Config, routing server.TrustRoutingConfig) ([]*builder.Item, []*model.Workflow, error) {
	if !cfg.Enabled || activePipeline.FromFork || !repo.Trusted.Volumes {
		return items, rows, nil
	}
	if routing.Enabled && (routeToSandbox(repo, activePipeline, routing.SandboxRepos) || routing.LabelKey == split.AgentLabel) {
		return items, rows, nil
	}
	return cfg.Expand(items, rows, func(item *builder.Item) bool {
		label := func(key string) string {
			if routing.Enabled && routing.LabelKey == key {
				return routing.TrustedValue
			}
			return item.Labels[key]
		}
		backend := label(pipeline.LabelFilterBackend)
		platform := label(pipeline.LabelFilterPlatform)
		workspace := label(split.AgentLabel)
		return (backend == "" || backend == "docker") &&
			(platform == "" || strings.HasPrefix(platform, "linux/")) &&
			(workspace == "" || workspace == "true")
	})
}

func routeToSandbox(repo *model.Repo, activePipeline *model.Pipeline, sandboxRepos []string) bool {
	if activePipeline.FromFork || !(repo.Trusted.Security && repo.Trusted.Volumes && repo.Trusted.Network) {
		return true
	}

	fullName := strings.TrimSpace(repo.FullName)
	for _, name := range sandboxRepos {
		if strings.EqualFold(fullName, strings.TrimSpace(name)) {
			return true
		}
	}
	return false
}

func applyTrustRoutingLabels(task *model.Task, routing server.TrustRoutingConfig, untrusted bool) {
	if !routing.Enabled {
		return
	}

	// Always replace the workflow's value: workflow YAML cannot select its trust tier.
	value := routing.TrustedValue
	if untrusted {
		value = routing.UntrustedValue
	}
	task.Labels[routing.LabelKey] = value
}

func getTaskDependencies(dependsOn []string, items []*builder.Item) (taskIDs []string) {
	for _, dep := range dependsOn {
		for _, pipelineItem := range items {
			if pipelineItem.Workflow.Name == dep {
				taskIDs = append(taskIDs, fmt.Sprint(pipelineItem.Workflow.ID))
			}
		}
	}
	return taskIDs
}
