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

package datastore

import (
	"context"
	"time"

	"xorm.io/builder"
	"xorm.io/xorm"

	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
)

func (s storage) GetPipelineForIdempotencyKey(ctx context.Context, key model.IdempotencyKey) (*model.Pipeline, error) {
	return s.getPipelineForKey(ctx, key, time.Now().Unix())
}

func (s storage) CreatePipelineWithIdempotencyKey(ctx context.Context, key model.IdempotencyKey, pipeline *model.Pipeline, stepList ...*model.Step) error {
	return s.createPipeline(ctx, &key, pipeline, stepList)
}

func idempotencyKeyScope(key model.IdempotencyKey) builder.Eq {
	return builder.Eq{
		"idempotency_keys.repo_id":     key.RepoID,
		"idempotency_keys.user_id":     key.UserID,
		"idempotency_keys.action":      key.Action,
		"idempotency_keys.request_key": key.Key,
	}
}

func idempotencyKeyExpiredBefore(now int64) int64 {
	return now - int64(model.IdempotencyKeyTTL/time.Second)
}

// getPipelineForKey returns the pipeline of a key that has not expired at now.
func (s storage) getPipelineForKey(ctx context.Context, key model.IdempotencyKey, now int64) (*model.Pipeline, error) {
	pipeline := new(model.Pipeline)
	return pipeline, wrapGet(s.readEngine.Context(ctx).
		Table("pipelines").
		Join("INNER", "idempotency_keys", "idempotency_keys.pipeline_id = pipelines.id").
		Where(idempotencyKeyScope(key)).
		And(builder.Gte{"idempotency_keys.created_at": idempotencyKeyExpiredBefore(now)}).
		Get(pipeline))
}

// recordPipelineKey stores the key in the transaction that creates the pipeline.
// A unique key that a concurrent request committed first fails the insert, so
// the transaction is retried and then replays that request's pipeline.
func recordPipelineKey(sess *xorm.Session, key model.IdempotencyKey, pipelineID, now int64) error {
	expired := builder.Lt{"created_at": idempotencyKeyExpiredBefore(now)}
	// Drop every expired key, and a key of this scope whose pipeline was deleted.
	stale := builder.And(
		builder.Eq{"repo_id": key.RepoID, "user_id": key.UserID, "action": key.Action, "request_key": key.Key},
		builder.NotIn("pipeline_id", builder.Select("id").From("pipelines")),
	)
	if _, err := sess.Where(builder.Or(expired, stale)).Delete(new(model.IdempotencyKey)); err != nil {
		return wrapUpdate(0, err)
	}

	key.ID = 0
	key.PipelineID = pipelineID
	key.Created = now
	return wrapInsert(sess.Insert(&key))
}
