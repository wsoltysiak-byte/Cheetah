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

package rpc

import (
	"sync"

	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/pipeline"
)

// updateCache keeps the pipeline of each running workflow so a step update
// does not reload it. Only the pipeline is cached: workflow, step, agent and
// repo are always read fresh because permission and state checks depend on
// them. Entries are filled by Init, dropped by Done and on any error, and
// ignored once a pipeline got canceled since they were filled.
// A nil cache caches nothing.
type updateCache struct {
	mu      sync.Mutex
	entries map[int64]updateCacheEntry
}

type updateCacheEntry struct {
	pipeline model.Pipeline
	epoch    uint64
}

func newUpdateCache() *updateCache {
	return &updateCache{entries: make(map[int64]updateCacheEntry)}
}

// put stores a snapshot. The epoch must have been read before the pipeline was loaded.
func (c *updateCache) put(workflowID int64, p *model.Pipeline, epoch uint64) {
	if c == nil || epoch != pipeline.UpdateCacheEpoch() {
		return
	}
	snapshot := *p
	snapshot.Workflows = nil
	c.mu.Lock()
	c.entries[workflowID] = updateCacheEntry{pipeline: snapshot, epoch: epoch}
	c.mu.Unlock()
}

// get returns a private copy of the cached pipeline of the workflow.
func (c *updateCache) get(workflowID, pipelineID int64) (*model.Pipeline, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	entry, ok := c.entries[workflowID]
	if ok && (entry.epoch != pipeline.UpdateCacheEpoch() || entry.pipeline.ID != pipelineID) {
		delete(c.entries, workflowID)
		ok = false
	}
	c.mu.Unlock()
	if !ok {
		return nil, false
	}
	p := entry.pipeline
	return &p, true
}

func (c *updateCache) drop(workflowID int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	delete(c.entries, workflowID)
	c.mu.Unlock()
}
