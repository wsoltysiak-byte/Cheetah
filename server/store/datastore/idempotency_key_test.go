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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store/types"
)

func TestCreatePipelineWithIdempotencyKey(t *testing.T) {
	store, closer := newTestStore(t, new(model.Repo), new(model.Step), new(model.Pipeline), new(model.IdempotencyKey),
		new(model.Workflow), new(model.LogEntry), new(model.PipelineConfig), new(model.Config))
	defer closer()
	ctx := t.Context()

	repo := &model.Repo{ID: 1, Owner: "1", Name: "1", FullName: "1/1", ForgeRemoteID: "1"}
	require.NoError(t, store.CreateRepo(repo))
	key := model.IdempotencyKey{RepoID: repo.ID, UserID: 3, Action: "create", Key: "retry-1"}

	_, err := store.GetPipelineForIdempotencyKey(ctx, key)
	assert.ErrorIs(t, err, types.ErrRecordNotExist)

	first := &model.Pipeline{RepoID: repo.ID, Branch: "main"}
	require.NoError(t, store.CreatePipelineWithIdempotencyKey(ctx, key, first))

	found, err := store.GetPipelineForIdempotencyKey(ctx, key)
	require.NoError(t, err)
	assert.Equal(t, first.ID, found.ID)
	assert.Equal(t, first.Number, found.Number)

	t.Run("same key replays the original pipeline", func(t *testing.T) {
		err := store.CreatePipelineWithIdempotencyKey(ctx, key, &model.Pipeline{RepoID: repo.ID})
		var replay *types.PipelineReplay
		require.ErrorAs(t, err, &replay)
		assert.Equal(t, first.Number, replay.Pipeline.Number)

		count, err := store.GetPipelineCount()
		require.NoError(t, err)
		assert.EqualValues(t, 1, count)
	})

	t.Run("key is scoped to repo, user and action", func(t *testing.T) {
		for _, other := range []model.IdempotencyKey{
			{RepoID: repo.ID, UserID: 4, Action: key.Action, Key: key.Key},
			{RepoID: repo.ID, UserID: key.UserID, Action: "restart:1", Key: key.Key},
			{RepoID: repo.ID, UserID: key.UserID, Action: key.Action, Key: "retry-2"},
		} {
			_, err := store.GetPipelineForIdempotencyKey(ctx, other)
			assert.ErrorIs(t, err, types.ErrRecordNotExist, "%+v", other)

			pipeline := &model.Pipeline{RepoID: repo.ID}
			require.NoError(t, store.CreatePipelineWithIdempotencyKey(ctx, other, pipeline), "%+v", other)
			assert.NotEqual(t, first.Number, pipeline.Number)
		}
	})

	t.Run("expired key starts a new pipeline", func(t *testing.T) {
		expiredAt := time.Now().Add(-model.IdempotencyKeyTTL - time.Minute).Unix()
		_, err := store.engine.Where("request_key = ? AND action = ? AND user_id = ?", key.Key, key.Action, key.UserID).
			Cols("created_at").Update(&model.IdempotencyKey{Created: expiredAt})
		require.NoError(t, err)

		_, err = store.GetPipelineForIdempotencyKey(ctx, key)
		assert.ErrorIs(t, err, types.ErrRecordNotExist)

		renewed := &model.Pipeline{RepoID: repo.ID}
		require.NoError(t, store.CreatePipelineWithIdempotencyKey(ctx, key, renewed))
		assert.NotEqual(t, first.Number, renewed.Number)

		found, err := store.GetPipelineForIdempotencyKey(ctx, key)
		require.NoError(t, err)
		assert.Equal(t, renewed.Number, found.Number)
	})

	t.Run("key of a deleted pipeline starts a new pipeline", func(t *testing.T) {
		// DeletePipeline takes no context; a context from the enclosing test would make
		// contextcheck demand one for it, so this subtest uses its own.
		ctx := t.Context()
		deletedKey := model.IdempotencyKey{RepoID: repo.ID, UserID: key.UserID, Action: key.Action, Key: "deleted"}
		deleted := &model.Pipeline{RepoID: repo.ID}
		require.NoError(t, store.CreatePipelineWithIdempotencyKey(ctx, deletedKey, deleted))
		require.NoError(t, store.DeletePipeline(deleted))

		_, err := store.GetPipelineForIdempotencyKey(ctx, deletedKey)
		assert.ErrorIs(t, err, types.ErrRecordNotExist)
		require.NoError(t, store.CreatePipelineWithIdempotencyKey(ctx, deletedKey, &model.Pipeline{RepoID: repo.ID}))
	})
}
