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
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/wsoltysiak-byte/cheetah/v3/server/forge"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/envx"
)

const (
	// asyncForgeStatusEnv selects whether status updates on the path to the
	// queue are sent in the background (default true).
	asyncForgeStatusEnv = "CHEETAH_ASYNC_FORGE_STATUS"
	// asyncForgeStatusTimeout bounds one background status call. The call no
	// longer runs under the request context, so it needs its own deadline.
	asyncForgeStatusTimeout = 30 * time.Second
)

// statuses orders the commit status calls of each workflow: calls are sent one
// at a time, and a call superseded by a newer one before it got its turn is
// dropped. So a slow background "pending" cannot overwrite a final status.
var statuses = statusSequencer{workflows: make(map[int64]*workflowStatusOrder)}

// asyncStatuses tracks background status calls, so tests can wait for them.
var asyncStatuses sync.WaitGroup

type statusSequencer struct {
	mu        sync.Mutex
	workflows map[int64]*workflowStatusOrder
}

type workflowStatusOrder struct {
	send   sync.Mutex // held while a call for the workflow is sent
	latest uint64     // generation of the newest reserved call
	refs   int        // reserved calls not finished yet
}

// reserve takes the next generation for the workflow. It must be called in the
// order the states happen, before any call made later can reserve its own.
func (s *statusSequencer) reserve(workflowID int64) (*workflowStatusOrder, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	order := s.workflows[workflowID]
	if order == nil {
		order = &workflowStatusOrder{}
		s.workflows[workflowID] = order
	}
	order.latest++
	order.refs++
	return order, order.latest
}

// deliver runs send unless a newer call was reserved for the workflow.
func (s *statusSequencer) deliver(workflowID int64, order *workflowStatusOrder, generation uint64, send func()) {
	order.send.Lock()
	s.mu.Lock()
	current := order.latest == generation
	s.mu.Unlock()
	if current {
		send()
	}
	order.send.Unlock()
	s.release(workflowID, order)
}

func (s *statusSequencer) release(workflowID int64, order *workflowStatusOrder) {
	s.mu.Lock()
	order.refs--
	if order.refs == 0 {
		delete(s.workflows, workflowID)
	}
	s.mu.Unlock()
}

func asyncForgeStatus() bool {
	raw, ok := envx.Lookup(asyncForgeStatusEnv)
	if !ok {
		return true
	}
	enabled, err := strconv.ParseBool(raw)
	if err != nil {
		log.Warn().Err(err).Msgf("invalid %s, sending forge status in the background", asyncForgeStatusEnv)
		return true
	}
	return enabled
}

// updatePipelineStatusOnForge sends the status of every workflow of the
// pipeline and returns once the forge got them.
func updatePipelineStatusOnForge(ctx context.Context, forge forge.Forge, pipeline *model.Pipeline, repo *model.Repo, user *model.User) {
	for _, workflow := range pipeline.Workflows {
		ReportWorkflowStatus(ctx, forge, pipeline, repo, user, workflow, false)
	}
}

// preparePipelineStatus reserves ordering before making work available to an
// agent. Call the returned function once: true sends the statuses, false
// releases the reservations without sending (for example if enqueue failed).
func preparePipelineStatus(ctx context.Context, forge forge.Forge, p *model.Pipeline, repo *model.Repo, user *model.User) func(bool) {
	type reservation struct {
		order      *workflowStatusOrder
		generation uint64
	}
	reservations := make([]reservation, len(p.Workflows))
	for i, workflow := range p.Workflows {
		reservations[i].order, reservations[i].generation = statuses.reserve(workflow.ID)
	}
	return func(send bool) {
		if !send {
			for i, workflow := range p.Workflows {
				statuses.release(workflow.ID, reservations[i].order)
			}
			return
		}

		async := asyncForgeStatus()
		if async {
			// Callers may change their models after the background work starts.
			snapshot := *p
			snapshot.Workflows = make([]*model.Workflow, len(p.Workflows))
			for i, workflow := range p.Workflows {
				workflowCopy := *workflow
				snapshot.Workflows[i] = &workflowCopy
			}
			repoCopy, userCopy := *repo, *user
			p, repo, user = &snapshot, &repoCopy, &userCopy
		}

		for i, workflow := range p.Workflows {
			r := reservations[i]
			dispatchWorkflowStatus(ctx, forge, p, repo, user, workflow, r.order, r.generation, async)
		}
	}
}

// ReportWorkflowStatus sends the commit status of one workflow, ordered with
// every other status call for that workflow. With async set and
// CHEETAH_ASYNC_FORGE_STATUS enabled it returns before the forge is called.
func ReportWorkflowStatus(ctx context.Context, forge forge.Forge, pipeline *model.Pipeline, repo *model.Repo, user *model.User, workflow *model.Workflow, async bool) {
	order, generation := statuses.reserve(workflow.ID)
	async = async && asyncForgeStatus()
	if async {
		pipelineCopy, repoCopy, userCopy, workflowCopy := *pipeline, *repo, *user, *workflow
		pipeline, repo, user, workflow = &pipelineCopy, &repoCopy, &userCopy, &workflowCopy
	}
	dispatchWorkflowStatus(ctx, forge, pipeline, repo, user, workflow, order, generation, async)
}

// An async call must get values the caller does not change.
func dispatchWorkflowStatus(ctx context.Context, forge forge.Forge, pipeline *model.Pipeline, repo *model.Repo, user *model.User, workflow *model.Workflow, order *workflowStatusOrder, generation uint64, async bool) {
	send := func(ctx context.Context) {
		if err := forge.Status(ctx, user, repo, pipeline, workflow); err != nil {
			log.Error().Err(err).Msgf("error setting commit status for %s/%d workflow %s", repo.FullName, pipeline.Number, workflow.Name)
		}
	}
	if !async {
		statuses.deliver(workflow.ID, order, generation, func() { send(ctx) })
		return
	}

	asyncStatuses.Add(1)
	go func() {
		defer asyncStatuses.Done()
		statusCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), asyncForgeStatusTimeout)
		defer cancel()
		statuses.deliver(workflow.ID, order, generation, func() { send(statusCtx) })
	}()
}
