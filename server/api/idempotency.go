// Copyright 2026 Cheetah Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/router/middleware/session"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store/types"
)

const idempotencyKeyHeader = "Idempotency-Key"

// idempotentStore records the trigger key together with the pipeline it creates.
type idempotentStore struct {
	store.Store
	ctx context.Context
	key model.IdempotencyKey
}

func (s idempotentStore) CreatePipeline(pipeline *model.Pipeline, steps ...*model.Step) error {
	return s.CreatePipelineWithIdempotencyKey(s.ctx, s.key, pipeline, steps...)
}

// pipelineTriggerStore returns the store a pipeline trigger runs with. Without an
// Idempotency-Key header that is the request store. With a key it already used, the
// original pipeline is written as response and ok is false.
func pipelineTriggerStore(c *gin.Context, repo *model.Repo, action string) (_ store.Store, ok bool) {
	_store := store.FromContext(c)
	requestKey := c.GetHeader(idempotencyKeyHeader)
	if requestKey == "" {
		return _store, true
	}
	if len(requestKey) > model.IdempotencyKeyMaxLength {
		c.String(http.StatusBadRequest, "%s must not exceed %d bytes", idempotencyKeyHeader, model.IdempotencyKeyMaxLength)
		return nil, false
	}

	key := model.IdempotencyKey{RepoID: repo.ID, Action: action, Key: requestKey}
	if user := session.User(c); user != nil {
		key.UserID = user.ID
	}

	// Database work can outlive the handler's use of the pooled Gin context.
	ctx := c.Request.Context()
	pl, err := _store.GetPipelineForIdempotencyKey(ctx, key)
	switch {
	case err == nil:
		writePipelineReplay(c, _store, pl)
		return nil, false
	case !errors.Is(err, types.ErrRecordNotExist):
		_ = c.AbortWithError(http.StatusInternalServerError, fmt.Errorf("lookup %s: %w", idempotencyKeyHeader, err))
		return nil, false
	}
	return idempotentStore{Store: _store, ctx: ctx, key: key}, true
}

// writePipelineReplay responds with the pipeline an earlier trigger with the same key started.
func writePipelineReplay(c *gin.Context, _store store.Store, pl *model.Pipeline) {
	var err error
	if pl.Workflows, err = _store.WorkflowGetTree(pl); err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}
	c.JSON(http.StatusOK, pl.ToAPIModel())
}
